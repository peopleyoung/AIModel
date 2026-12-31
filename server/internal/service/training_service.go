package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

var (
	ErrTrainingInvalid           = errors.New("invalid training input")
	ErrTrainingConflict          = errors.New("training version or state changed")
	ErrTrainingForbidden         = errors.New("training action forbidden")
	ErrTrainingDatasetIneligible = errors.New("dataset is not eligible for training")
	ErrTrainingLeaseLost         = errors.New("lease_lost")
	ErrTrainingUnauthorized      = errors.New("invalid training credentials")
)

const trainingLeaseDuration = 60 * time.Second
const trainingExecutionDuration = 15 * time.Minute
const trainingOfflineAfter = 45 * time.Second
const trainingLeaseReclaimInterval = 15 * time.Second

type TrainingService struct {
	Queries                          *db.Queries
	TxStarter                        TxStarter
	Store                            *assetstore.Store
	Transfers                        *AssetTransferService
	Bus                              *events.Bus
	Now                              func() time.Time
	Onboarding                       TrainingOnboardingConfig
	onboardingMu                     sync.Mutex
	onboardingReconcileMu            sync.Mutex
	onboardingStops                  map[string]context.CancelFunc
	onboardingDone                   map[string]chan struct{}
	onboardingAfterRegister          func(TrainingWorkerCredential)
	onboardingAfterCancelCommit      func()
	onboardingAfterCleanupStatusRead func(db.TrainingWorkerOnboarding)
	onboardingRevokeAttempt          func(context.Context, pgtype.UUID, pgtype.UUID) error
	onboardingRevokeFlightsMu        sync.Mutex
	onboardingRevokeFlights          map[string]*trainingOnboardingRevokeFlight
	onboardingRemoteRuns             map[string]*trainingOnboardingRemoteRun
	onboardingRevokePolicy           trainingOnboardingRevokePolicy
}

func (s *TrainingService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
func trainingTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
func trainingDigestValid(d string) bool {
	if len(d) != 64 || strings.ToLower(d) != d {
		return false
	}
	_, e := hex.DecodeString(d)
	return e == nil
}
func trainingToken() (string, error) {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	return hex.EncodeToString(b[:]), nil
}
func trainingOperationUUID(parts ...string) pgtype.UUID {
	var b []byte
	for i, p := range parts {
		if i > 0 {
			b = append(b, 0)
		}
		b = append(b, p...)
	}
	h := sha256.Sum256(b)
	var id [16]byte
	copy(id[:], h[:16])
	id[6] = id[6]&0x0f | 0x50
	id[8] = id[8]&0x3f | 0x80
	return pgtype.UUID{Bytes: id, Valid: true}
}
func saveTrainingJob(ctx context.Context, q *db.Queries, j db.TrainingJob) (db.TrainingJob, error) {
	return q.SaveTrainingJob(ctx, db.SaveTrainingJobParams{WorkspaceID: j.WorkspaceID, ID: j.ID, Version: j.Version, AttemptCount: j.AttemptCount, Status: j.Status, ConfirmedBy: j.ConfirmedBy, ConfirmedAt: j.ConfirmedAt, WorkerID: j.WorkerID, ClaimToken: j.ClaimToken, LeaseUntil: j.LeaseUntil, ExecutionTokenHash: j.ExecutionTokenHash, ExecutionTokenExpiresAt: j.ExecutionTokenExpiresAt, AllocatedGpuIndices: j.AllocatedGpuIndices, AllocatedGpuUuids: j.AllocatedGpuUuids, ProgressCurrent: j.ProgressCurrent, ProgressTotal: j.ProgressTotal, ProgressStage: j.ProgressStage, CurrentEpoch: j.CurrentEpoch, TotalEpochs: j.TotalEpochs, Recipe: j.Recipe, RecipeDigest: j.RecipeDigest, LastMetricSeq: j.LastMetricSeq, LastLogSeq: j.LastLogSeq, Result: j.Result, ErrorCode: j.ErrorCode, ErrorMessage: j.ErrorMessage, CancelReason: j.CancelReason, CancelRequestedAt: j.CancelRequestedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt, OutputAssetID: j.OutputAssetID, OutputVersionID: j.OutputVersionID})
}
func saveTrainingWorker(ctx context.Context, q *db.Queries, w db.TrainingWorker) (db.TrainingWorker, error) {
	return q.SaveTrainingWorker(ctx, db.SaveTrainingWorkerParams{WorkspaceID: w.WorkspaceID, ID: w.ID, State: w.State, Hostname: w.Hostname, TokenHash: w.TokenHash, TokenPrefix: w.TokenPrefix, TokenGeneration: w.TokenGeneration, WorkerVersion: w.WorkerVersion, Labels: w.Labels, Hardware: w.Hardware, GpuCount: w.GpuCount, MaxParallelJobs: w.MaxParallelJobs, LastHeartbeatAt: w.LastHeartbeatAt, LastClaimAt: w.LastClaimAt, RevokedAt: w.RevokedAt})
}

// Every mutation takes the workspace lock before worker/job locks. This also
// fences workspace deletion and its durable object cleanup intents.
func (s *TrainingService) transaction(ctx context.Context, ws pgtype.UUID, fn func(*db.Queries) error) error {
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	if _, e = q.LockWorkspaceForChatSessionCreate(ctx, ws); e != nil {
		return e
	}
	if e = fn(q); e != nil {
		return e
	}
	return tx.Commit(ctx)
}

type TrainingJobView struct {
	ID                        pgtype.UUID                `json:"id"`
	WorkspaceID               pgtype.UUID                `json:"workspace_id"`
	ProjectID                 pgtype.UUID                `json:"project_id"`
	Version                   int64                      `json:"version"`
	Status                    string                     `json:"status"`
	Title                     string                     `json:"title"`
	Recipe                    json.RawMessage            `json:"recipe"`
	RecipeDigest              string                     `json:"recipe_digest"`
	DatasetAssetID            pgtype.UUID                `json:"dataset_asset_id"`
	DatasetVersionID          pgtype.UUID                `json:"dataset_version_id"`
	DatasetName               string                     `json:"dataset_name"`
	DatasetVersionLabel       string                     `json:"dataset_version_label"`
	DatasetPublicationStatus  string                     `json:"dataset_publication_status"`
	DatasetVerificationStatus string                     `json:"dataset_verification_status"`
	DatasetReviewStatus       string                     `json:"dataset_review_status"`
	DatasetTaskType           string                     `json:"dataset_task_type"`
	DatasetClasses            []string                   `json:"dataset_classes"`
	DatasetManifestDigest     string                     `json:"dataset_manifest_digest"`
	CreatedBy                 pgtype.UUID                `json:"created_by"`
	CreatedByType             string                     `json:"created_by_type"`
	ChatSessionID             pgtype.UUID                `json:"chat_session_id"`
	IssueID                   pgtype.UUID                `json:"issue_id"`
	ConfirmedBy               pgtype.UUID                `json:"confirmed_by"`
	ConfirmedAt               pgtype.Timestamptz         `json:"confirmed_at"`
	WorkerID                  pgtype.UUID                `json:"worker_id"`
	OutputAssetID             pgtype.UUID                `json:"output_asset_id"`
	OutputVersionID           pgtype.UUID                `json:"output_version_id"`
	ProgressCurrent           int32                      `json:"progress_current"`
	ProgressTotal             int32                      `json:"progress_total"`
	ProgressStage             string                     `json:"progress_stage"`
	CurrentEpoch              int32                      `json:"current_epoch"`
	TotalEpochs               int32                      `json:"total_epochs"`
	LastMetricSeq             int64                      `json:"last_metric_seq"`
	LastLogSeq                int64                      `json:"last_log_seq"`
	ErrorCode                 string                     `json:"error_code"`
	ErrorMessage              string                     `json:"error_message"`
	Warnings                  []string                   `json:"warnings"`
	Result                    json.RawMessage            `json:"result"`
	PendingCancelProposal     *db.TrainingCancelProposal `json:"pending_cancel_proposal"`
	CreatedAt                 pgtype.Timestamptz         `json:"created_at"`
	UpdatedAt                 pgtype.Timestamptz         `json:"updated_at"`
	FinishedAt                pgtype.Timestamptz         `json:"finished_at"`
}

func (s *TrainingService) JobView(ctx context.Context, j db.TrainingJob) (TrainingJobView, error) {
	var result struct {
		Warnings []string `json:"warnings"`
	}
	_ = json.Unmarshal(j.Result, &result)
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	publicResult := publicTrainingResult(j.Result)
	v := TrainingJobView{ID: j.ID, WorkspaceID: j.WorkspaceID, ProjectID: j.ProjectID, Version: j.Version, Status: j.Status, Title: j.Title, Recipe: json.RawMessage(j.Recipe), RecipeDigest: j.RecipeDigest, DatasetAssetID: j.DatasetAssetID, DatasetVersionID: j.DatasetVersionID, DatasetManifestDigest: j.DatasetManifestDigest, CreatedBy: j.CreatedBy, CreatedByType: j.CreatedByType, ChatSessionID: j.ChatSessionID, IssueID: j.IssueID, ConfirmedBy: j.ConfirmedBy, ConfirmedAt: j.ConfirmedAt, WorkerID: j.WorkerID, OutputAssetID: j.OutputAssetID, OutputVersionID: j.OutputVersionID, ProgressCurrent: j.ProgressCurrent, ProgressTotal: j.ProgressTotal, ProgressStage: j.ProgressStage, CurrentEpoch: j.CurrentEpoch, TotalEpochs: j.TotalEpochs, LastMetricSeq: j.LastMetricSeq, LastLogSeq: j.LastLogSeq, ErrorCode: j.ErrorCode, ErrorMessage: j.ErrorMessage, Warnings: result.Warnings, Result: publicResult, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, FinishedAt: j.FinishedAt}
	if j.DatasetAssetID.Valid && j.DatasetVersionID.Valid {
		asset, assetErr := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: j.WorkspaceID, ID: j.DatasetAssetID})
		version, versionErr := s.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: j.WorkspaceID, AssetID: j.DatasetAssetID, ID: j.DatasetVersionID})
		if assetErr == nil && versionErr == nil {
			var metadata AssetMetadata
			_ = json.Unmarshal(version.Metadata, &metadata)
			v.DatasetName = asset.Name
			v.DatasetVersionLabel = version.Label
			v.DatasetPublicationStatus = version.PublicationStatus
			v.DatasetVerificationStatus = version.VerificationStatus
			v.DatasetReviewStatus = version.ReviewStatus
			v.DatasetTaskType = normalizedTrainingDatasetTaskType(metadata.TaskType)
			v.DatasetClasses = metadata.Classes
		}
	}
	p, e := s.Queries.PendingTrainingCancelProposal(ctx, db.PendingTrainingCancelProposalParams{WorkspaceID: j.WorkspaceID, JobID: j.ID})
	if e == nil {
		v.PendingCancelProposal = &p
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return v, e
	}
	return v, nil
}

type trainingPublicResult struct {
	Warnings            []string                `json:"warnings"`
	SplitManifestDigest string                  `json:"split_manifest_digest"`
	Metrics             map[string]float64      `json:"metrics"`
	Outputs             []TrainingReportOutput  `json:"outputs"`
	Report              *TrainingArtifactReport `json:"report"`
	ArtifactsComplete   bool                    `json:"artifacts_complete"`
	EvaluationContext   string                  `json:"evaluation_context"`
}

func publicTrainingResult(raw []byte) json.RawMessage {
	var result trainingPublicResult
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &result)
	}
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	if result.Metrics == nil {
		result.Metrics = map[string]float64{}
	}
	if result.Outputs == nil {
		result.Outputs = []TrainingReportOutput{}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}

func (s *TrainingService) publish(j db.TrainingJob, statusChanged bool) {
	if s.Bus == nil {
		return
	}
	payload := map[string]any{
		"job_id":           j.ID,
		"status":           j.Status,
		"status_changed":   statusChanged,
		"version":          j.Version,
		"progress_current": j.ProgressCurrent,
		"progress_total":   j.ProgressTotal,
		"progress_stage":   j.ProgressStage,
		"current_epoch":    j.CurrentEpoch,
		"total_epochs":     j.TotalEpochs,
		"last_metric_seq":  j.LastMetricSeq,
		"last_log_seq":     j.LastLogSeq,
		"updated_at":       j.UpdatedAt,
	}
	if j.IssueID.Valid {
		payload["issue_id"] = j.IssueID
	}
	s.Bus.Publish(events.Event{
		Type:          protocol.EventTrainingJobUpdated,
		WorkspaceID:   j.WorkspaceID.String(),
		ActorType:     "system",
		ChatSessionID: j.ChatSessionID.String(),
		Payload:       payload,
	})
}

type TrainingProposalInput struct {
	Recipe        json.RawMessage `json:"recipe"`
	Title         string          `json:"title"`
	IssueID       string          `json:"issue_id,omitempty"`
	ChatSessionID string          `json:"chat_session_id,omitempty"`
	OperationID   string          `json:"operation_id"`
	AutoQueue     bool            `json:"auto_queue,omitempty"`
}

func (s *TrainingService) ProposeJob(ctx context.Context, ws, actor, project pgtype.UUID, actorType string, in TrainingProposalInput) (db.TrainingJob, error) {
	var out db.TrainingJob
	if !ws.Valid || !actor.Valid || (actorType != "member" && actorType != "agent") || (in.AutoQueue && actorType != "member") {
		return out, ErrTrainingForbidden
	}
	if len(in.Title) > 200 || len(in.OperationID) > 128 {
		return out, ErrTrainingInvalid
	}
	issue, e := optionalTrainingUUID(in.IssueID)
	if e != nil {
		return out, e
	}
	chat, e := optionalTrainingUUID(in.ChatSessionID)
	if e != nil {
		return out, e
	}
	created := false
	err := s.transaction(ctx, ws, func(q *db.Queries) error {
		preview, e := s.preflight(ctx, q, ws, project, in.Recipe)
		if e != nil {
			return e
		}
		op := in.OperationID
		if op == "" {
			op = trainingrecipe.Digest(trainingJSON([]string{actor.String(), preview.RecipeDigest, in.IssueID, in.ChatSessionID}))
		}
		out, e = q.GetTrainingJobByOperation(ctx, db.GetTrainingJobByOperationParams{WorkspaceID: ws, OperationID: op})
		if e == nil {
			if out.RecipeDigest != preview.RecipeDigest || out.CreatedBy != actor || out.ProjectID != project {
				return ErrTrainingConflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		// Context anchors must resolve inside the same workspace and project.
		if issue.Valid {
			v, e := q.GetIssue(ctx, issue)
			if e != nil {
				return e
			}
			if v.WorkspaceID != ws || (project.Valid && v.ProjectID != project) {
				return ErrTrainingForbidden
			}
		}
		if chat.Valid {
			v, e := q.GetChatSession(ctx, chat)
			if e != nil {
				return e
			}
			if v.WorkspaceID != ws {
				return ErrTrainingForbidden
			}
		}
		var confirmed pgtype.UUID
		var at pgtype.Timestamptz
		status := "proposed"
		if in.AutoQueue {
			status = "queued"
			confirmed = actor
			at = trainingTime(s.now())
		}
		var base, baseAsset pgtype.UUID
		if preview.NormalizedRecipe.BaseModelVersionID != nil {
			base, _ = util.ParseUUID(*preview.NormalizedRecipe.BaseModelVersionID)
			baseAsset, e = q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: base})
			if e != nil {
				return e
			}
		}
		out, e = q.CreateTrainingJob(ctx, db.CreateTrainingJobParams{ID: dbid.NewV7(), WorkspaceID: ws, ProjectID: project, OperationID: op, Status: status, AutoQueue: in.AutoQueue, Title: RedactTrainingText(in.Title), Recipe: trainingJSON(preview.NormalizedRecipe), RecipeDigest: preview.RecipeDigest, DatasetAssetID: preview.Manifest.AssetID, DatasetVersionID: preview.Manifest.VersionID, DatasetManifestDigest: preview.DatasetManifestDigest, BaseModelAssetID: baseAsset, BaseModelVersionID: base, CreatedBy: actor, CreatedByType: actorType, ChatSessionID: chat, IssueID: issue, ConfirmedBy: confirmed, ConfirmedAt: at, TotalEpochs: preview.NormalizedRecipe.Hyperparameters.Epochs, Result: trainingJSON(map[string]any{"warnings": preview.Warnings, "split_manifest_digest": preview.SplitManifestDigest})})
		if e == nil {
			created = true
		}
		return e
	})
	if err == nil {
		s.publish(out, created)
	}
	return out, err
}

func optionalTrainingUUID(v string) (pgtype.UUID, error) {
	if v == "" {
		return pgtype.UUID{}, nil
	}
	id, e := util.ParseUUID(v)
	if e != nil || !id.Valid || id == (pgtype.UUID{Valid: true}) {
		return pgtype.UUID{}, ErrTrainingInvalid
	}
	return id, nil
}

type TrainingConfirmOptions struct {
	Recipe       json.RawMessage
	RecipeDigest *string
}

func (s *TrainingService) ConfirmJob(ctx context.Context, ws, id, actor pgtype.UUID, version int64, options ...TrainingConfirmOptions) (db.TrainingJob, error) {
	var recipeRaw json.RawMessage
	var expectedDigest *string
	if len(options) > 0 {
		recipeRaw = options[0].Recipe
		expectedDigest = options[0].RecipeDigest
	}
	return s.mutateJob(ctx, ws, id, func(q *db.Queries, j *db.TrainingJob) error {
		if j.Version != version || j.Status != "proposed" || (expectedDigest != nil && j.RecipeDigest != *expectedDigest) {
			return ErrTrainingConflict
		}
		candidate := j.Recipe
		recipeRaw = bytes.TrimSpace(recipeRaw)
		hasRecipe := len(recipeRaw) > 0 && !bytes.Equal(recipeRaw, []byte("null"))
		if hasRecipe {
			candidate = recipeRaw
		}
		preview, e := s.preflight(ctx, q, ws, j.ProjectID, candidate)
		if e != nil {
			return e
		}
		canonical, e := json.Marshal(preview.NormalizedRecipe)
		if e != nil {
			return ErrTrainingInvalid
		}
		if hasRecipe && !trainingRecipeAdjustmentAllowed(j.Recipe, canonical) {
			return ErrTrainingInvalid
		}
		j.Recipe = canonical
		j.RecipeDigest = preview.RecipeDigest
		j.TotalEpochs = preview.NormalizedRecipe.Hyperparameters.Epochs
		var result map[string]json.RawMessage
		if len(j.Result) > 0 && json.Unmarshal(j.Result, &result) != nil {
			return ErrTrainingInvalid
		}
		if result == nil {
			result = map[string]json.RawMessage{}
		}
		warnings, _ := json.Marshal(preview.Warnings)
		splitDigest, _ := json.Marshal(preview.SplitManifestDigest)
		result["warnings"] = warnings
		result["split_manifest_digest"] = splitDigest
		updatedResult, e := json.Marshal(result)
		if e != nil {
			return e
		}
		j.Result = updatedResult
		j.Status = "queued"
		j.ConfirmedBy = actor
		j.ConfirmedAt = trainingTime(s.now())
		return nil
	})
}

// Only resource and training hyperparameters may be adjusted at confirmation.
// Dataset, task, model, pretrained weights and split remain pinned to the proposal.
func trainingRecipeAdjustmentAllowed(original, adjusted []byte) bool {
	var before, after trainingrecipe.Recipe
	if json.Unmarshal(original, &before) != nil || json.Unmarshal(adjusted, &after) != nil {
		return false
	}
	beforeSplit, _ := json.Marshal(before.Split)
	afterSplit, _ := json.Marshal(after.Split)
	beforeSelector, _ := json.Marshal(before.Resources.NodeSelector)
	afterSelector, _ := json.Marshal(after.Resources.NodeSelector)
	return before.Framework == after.Framework && before.TaskType == after.TaskType && before.ModelSpec == after.ModelSpec && before.Pretrained == after.Pretrained && before.PretrainedDigest == after.PretrainedDigest && before.DatasetVersionID == after.DatasetVersionID && equalOptionalString(before.BaseModelVersionID, after.BaseModelVersionID) && string(beforeSplit) == string(afterSplit) && string(beforeSelector) == string(afterSelector)
}

func equalOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func (s *TrainingService) DismissJob(ctx context.Context, ws, id pgtype.UUID, version int64) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, id, func(_ *db.Queries, j *db.TrainingJob) error {
		if j.Version != version || j.Status != "proposed" {
			return ErrTrainingConflict
		}
		j.Status = "cancelled"
		releaseTrainingJob(j, s.now())
		return nil
	})
}
func (s *TrainingService) CancelJob(ctx context.Context, ws, id, actor pgtype.UUID, canManage bool, version int64, reason string) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, id, func(_ *db.Queries, j *db.TrainingJob) error {
		if j.CreatedBy != actor && !canManage {
			return ErrTrainingForbidden
		}
		if j.Version != version {
			return ErrTrainingConflict
		}
		return requestTrainingCancel(j, reason, s.now())
	})
}
func requestTrainingCancel(j *db.TrainingJob, reason string, now time.Time) error {
	switch j.Status {
	case "queued":
		j.Status = "cancelled"
		releaseTrainingJob(j, now)
	case "claimed", "preparing", "running", "uploading":
		j.Status = "cancelling"
	case "cancelling":
		return nil
	default:
		return ErrTrainingConflict
	}
	j.CancelReason = RedactTrainingText(reason)
	j.CancelRequestedAt = trainingTime(now)
	return nil
}
func releaseTrainingJob(j *db.TrainingJob, now time.Time) {
	if j.Status == "succeeded" {
		j.ProgressStage = j.Status
		if j.TotalEpochs > 0 {
			// Preserve early stopping when the worker reported an actual epoch.
			if j.CurrentEpoch == 0 {
				j.CurrentEpoch = j.TotalEpochs
			}
			j.ProgressCurrent = j.CurrentEpoch
			j.ProgressTotal = j.TotalEpochs
		}
	}
	j.AllocatedGpuIndices = []int32{}
	j.AllocatedGpuUuids = []string{}
	j.ExecutionTokenHash = ""
	j.ExecutionTokenExpiresAt = pgtype.Timestamptz{}
	j.LeaseUntil = pgtype.Timestamptz{}
	j.FinishedAt = trainingTime(now)
}
func (s *TrainingService) mutateJob(ctx context.Context, ws, id pgtype.UUID, fn func(*db.Queries, *db.TrainingJob) error) (db.TrainingJob, error) {
	var out db.TrainingJob
	var prevStatus string
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		j, e := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		prevStatus = j.Status
		if e = fn(q, &j); e != nil {
			return e
		}
		j.Version++
		out, e = saveTrainingJob(ctx, q, j)
		return e
	})
	if e == nil {
		s.publish(out, out.Status != prevStatus)
	}
	return out, e
}

func (s *TrainingService) ProposeCancel(ctx context.Context, ws, id, actor pgtype.UUID, reason, operation string) (db.TrainingCancelProposal, error) {
	var out db.TrainingCancelProposal
	var changed db.TrainingJob
	jobChanged := false
	reason = RedactTrainingText(reason)
	if len(reason) == 0 || len(reason) > 2000 || len(operation) > 128 {
		return out, ErrTrainingInvalid
	}
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		j, e := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		if j.Status != "queued" && !trainingActive(j.Status) {
			return ErrTrainingConflict
		}
		pid := dbid.NewV7()
		if operation != "" {
			pid = trainingOperationUUID(ws.String(), id.String(), operation)
			prior, queryErr := q.GetTrainingCancelProposalByID(ctx, db.GetTrainingCancelProposalByIDParams{WorkspaceID: ws, ID: pid})
			if queryErr == nil {
				if prior.JobID != id || prior.ProposedBy != actor || prior.Reason != reason {
					return ErrTrainingConflict
				}
				out = prior
				return nil
			}
			if !errors.Is(queryErr, pgx.ErrNoRows) {
				return queryErr
			}
		}
		p, e := q.PendingTrainingCancelProposal(ctx, db.PendingTrainingCancelProposalParams{WorkspaceID: ws, JobID: id})
		if e == nil {
			out = p
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		out, e = q.CreateTrainingCancelProposal(ctx, db.CreateTrainingCancelProposalParams{ID: pid, WorkspaceID: ws, JobID: id, Reason: reason, ProposedBy: actor})
		if e != nil {
			return e
		}
		j.Version++
		changed, e = saveTrainingJob(ctx, q, j)
		jobChanged = e == nil
		return e
	})
	if e == nil && jobChanged {
		s.publish(changed, false)
	}
	return out, e
}

func (s *TrainingService) DecideCancelProposal(ctx context.Context, ws, id, pid, actor pgtype.UUID, canManage bool, version int64, confirm bool) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, id, func(q *db.Queries, j *db.TrainingJob) error {
		if j.CreatedBy != actor && !canManage {
			return ErrTrainingForbidden
		}
		p, e := q.LockTrainingCancelProposal(ctx, db.LockTrainingCancelProposalParams{WorkspaceID: ws, ID: pid})
		if e != nil {
			return e
		}
		if p.JobID != id || p.Status != "proposed" || p.Version != version {
			return ErrTrainingConflict
		}
		p.Version++
		if confirm {
			if e = requestTrainingCancel(j, p.Reason, s.now()); e != nil {
				return e
			}
			p.Status = "confirmed"
			p.ConfirmedBy = actor
			p.ConfirmedAt = trainingTime(s.now())
		} else {
			p.Status = "rejected"
			p.RejectedBy = actor
			p.RejectedAt = trainingTime(s.now())
		}
		_, e = q.SaveTrainingCancelProposal(ctx, db.SaveTrainingCancelProposalParams{WorkspaceID: ws, ID: pid, Version: p.Version, Status: p.Status, ConfirmedBy: p.ConfirmedBy, ConfirmedAt: p.ConfirmedAt, RejectedBy: p.RejectedBy, RejectedAt: p.RejectedAt})
		return e
	})
}

type TrainingClaim struct {
	WorkerID   pgtype.UUID
	JobID      pgtype.UUID
	ClaimToken pgtype.UUID
}

func trainingActive(status string) bool {
	return status == "claimed" || status == "preparing" || status == "running" || status == "uploading" || status == "cancelling"
}
func (s *TrainingService) validateClaim(j db.TrainingJob, c TrainingClaim) error {
	if j.ID != c.JobID || j.WorkerID != c.WorkerID || !c.ClaimToken.Valid || j.ClaimToken != c.ClaimToken || !j.LeaseUntil.Valid || !j.LeaseUntil.Time.After(s.now()) || !trainingActive(j.Status) {
		return ErrTrainingLeaseLost
	}
	return nil
}

type TrainingProgress struct {
	Status  string `json:"status"`
	Current int32  `json:"progress_current"`
	Total   int32  `json:"progress_total"`
	Stage   string `json:"progress_stage"`
	Epoch   int32  `json:"current_epoch"`
}

func (s *TrainingService) AppendProgress(ctx context.Context, ws pgtype.UUID, c TrainingClaim, in TrainingProgress) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, c.JobID, func(_ *db.Queries, j *db.TrainingJob) error {
		if e := s.validateClaim(*j, c); e != nil {
			return e
		}
		if in.Current < 0 || in.Total < in.Current || in.Epoch < 0 || in.Epoch > j.TotalEpochs || len(in.Stage) > 120 {
			return ErrTrainingInvalid
		}
		if j.Status == "cancelling" {
			return nil
		}
		if in.Status != "" && in.Status != j.Status {
			if !((j.Status == "claimed" && in.Status == "preparing") || (j.Status == "preparing" && in.Status == "running") || (j.Status == "running" && in.Status == "uploading")) {
				return ErrTrainingConflict
			}
			j.Status = in.Status
		}
		if j.Status == "running" && !j.StartedAt.Valid {
			j.StartedAt = trainingTime(s.now())
		}
		j.ProgressCurrent = in.Current
		j.ProgressTotal = in.Total
		j.ProgressStage = RedactTrainingText(in.Stage)
		j.CurrentEpoch = in.Epoch
		return nil
	})
}

type TrainingMetricInput struct {
	Sequence int64   `json:"sequence"`
	Epoch    int32   `json:"epoch"`
	Step     int32   `json:"step"`
	Split    string  `json:"split"`
	Name     string  `json:"metric_name"`
	Value    float64 `json:"metric_value"`
	Unit     string  `json:"unit"`
}
type TrainingLogInput struct {
	Sequence int64  `json:"sequence"`
	Level    string `json:"level"`
	Stage    string `json:"stage"`
	Message  string `json:"message"`
}

func (s *TrainingService) AppendMetrics(ctx context.Context, ws pgtype.UUID, c TrainingClaim, items []TrainingMetricInput) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, c.JobID, func(q *db.Queries, j *db.TrainingJob) error {
		if e := s.validateClaim(*j, c); e != nil {
			return e
		}
		if len(items) == 0 || len(items) > 1000 {
			return ErrTrainingInvalid
		}
		for _, m := range items {
			if m.Sequence < 1 || m.Epoch < 0 || m.Step < 0 || len(m.Name) == 0 || len(m.Name) > 120 || len(m.Unit) > 32 || math.IsNaN(m.Value) || math.IsInf(m.Value, 0) || !trainingMetricName.MatchString(m.Name) || !strings.Contains("|train|val|test|system|", "|"+m.Split+"|") {
				return ErrTrainingInvalid
			}
			_, e := q.AppendTrainingMetric(ctx, db.AppendTrainingMetricParams{ID: dbid.NewV7(), WorkspaceID: ws, JobID: j.ID, Sequence: m.Sequence, Epoch: m.Epoch, Step: m.Step, Split: m.Split, MetricName: m.Name, MetricValue: m.Value, Unit: m.Unit, Payload: []byte(`{}`)})
			if e != nil {
				return e
			}
			j.LastMetricSeq = max(j.LastMetricSeq, m.Sequence)
		}
		return nil
	})
}

var trainingMetricName = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

func (s *TrainingService) AppendLogs(ctx context.Context, ws pgtype.UUID, c TrainingClaim, items []TrainingLogInput) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, c.JobID, func(q *db.Queries, j *db.TrainingJob) error {
		if e := s.validateClaim(*j, c); e != nil {
			return e
		}
		if len(items) == 0 || len(items) > 1000 {
			return ErrTrainingInvalid
		}
		for _, l := range items {
			if l.Level == "" {
				l.Level = "info"
			}
			if l.Sequence < 1 || len(l.Message) == 0 || len(l.Message) > 32768 || len(l.Stage) > 120 || !strings.Contains("|debug|info|warn|error|", "|"+l.Level+"|") {
				return ErrTrainingInvalid
			}
			_, e := q.AppendTrainingLog(ctx, db.AppendTrainingLogParams{ID: dbid.NewV7(), WorkspaceID: ws, JobID: j.ID, Sequence: l.Sequence, Level: l.Level, Stage: RedactTrainingText(l.Stage), Message: RedactTrainingText(l.Message), Metadata: []byte(`{}`)})
			if e != nil {
				return e
			}
			j.LastLogSeq = max(j.LastLogSeq, l.Sequence)
		}
		return nil
	})
}

var trainingSensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(authorization|proxy-authorization)\s*:\s*(?:(?:bearer|basic)\s+)?[^\s,;]+`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^/@\s:]+:)[^/@\s]+@`),
	regexp.MustCompile(`(^|[\s"'=(])(?:/home/[^/\s]+|/root|/var/lib/[^/\s]+|/etc/[^/\s]+)(?:/[^\s"']*)?`),
}

var trainingSensitiveAssignmentPattern = regexp.MustCompile(`(?i)\b(((?:[a-z0-9]+[_-])*(?:key|secret|password|passwd|pwd|token))["']?\s*[=:]\s*)`)

func redactTrainingSensitiveAssignments(text string) string {
	var output strings.Builder
	for {
		lineEnd := strings.IndexByte(text, '\n')
		line := text
		if lineEnd >= 0 {
			line = text[:lineEnd]
		}
		for len(line) > 0 {
			match := trainingSensitiveAssignmentPattern.FindStringSubmatchIndex(line)
			if match == nil {
				output.WriteString(line)
				break
			}
			output.WriteString(line[:match[1]])
			isPassword := false
			if len(match) >= 6 {
				keyName := strings.ToLower(line[match[4]:match[5]])
				isPassword = strings.HasSuffix(keyName, "password") || strings.HasSuffix(keyName, "passwd") || strings.HasSuffix(keyName, "pwd")
			}
			line = line[match[1]:]
			if len(line) > 0 && (line[0] == '\'' || line[0] == '"') {
				quote := line[0]
				closingQuote := -1
				for index := 1; index < len(line); index++ {
					if line[index] == '\\' {
						index++
						continue
					}
					if line[index] == quote {
						closingQuote = index
						break
					}
				}
				output.WriteString("[redacted]")
				if closingQuote < 0 {
					line = ""
					continue
				}
				line = line[closingQuote+1:]
				continue
			}
			output.WriteString("[redacted]")
			if isPassword {
				line = ""
				continue
			}
			valueEnd := strings.IndexAny(line, " \t,;")
			if valueEnd < 0 {
				line = ""
			} else if valueEnd == 0 {
				output.WriteString(line)
				line = ""
			} else {
				line = line[valueEnd:]
			}
		}
		if lineEnd < 0 {
			break
		}
		output.WriteByte('\n')
		text = text[lineEnd+1:]
		if text == "" {
			break
		}
	}
	return output.String()
}

func RedactTrainingText(text string) string {
	text = redactTrainingSensitiveAssignments(text)
	text = strings.ReplaceAll(text, "/var/lib/aimodel/training/view/", "<view>/")
	text = strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	for i, pattern := range trainingSensitivePatterns {
		switch i {
		case 0:
			text = pattern.ReplaceAllString(text, "$1: [redacted]")
		case 1:
			text = pattern.ReplaceAllString(text, "Bearer [redacted]")
		case 2:
			text = pattern.ReplaceAllString(text, "$1[redacted]@")
		case 3:
			text = pattern.ReplaceAllString(text, "$1[redacted_path]")
		}
	}
	if len(text) > 2000 {
		return string([]rune(text)[:min(500, len([]rune(text)))])
	}
	return text
}

type TrainingCompletion struct {
	Status       string `json:"status"`
	Version      int64  `json:"version"`
	ErrorCode    string `json:"error_code"`
	ErrorMessage string `json:"error_message"`
}

func (s *TrainingService) CompleteJob(ctx context.Context, ws pgtype.UUID, c TrainingClaim, in TrainingCompletion) (db.TrainingJob, error) {
	var out db.TrainingJob
	changed := false
	artifactFailure := false
	err := s.transaction(ctx, ws, func(q *db.Queries) error {
		j, err := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
		if err != nil {
			return err
		}
		if j.WorkerID == c.WorkerID && j.ClaimToken == c.ClaimToken && j.Status == in.Status && j.FinishedAt.Valid && in.Version+1 == j.Version {
			out = j
			return nil
		}
		if err = s.validateClaim(j, c); err != nil {
			return err
		}
		if in.Version != j.Version || (in.Status != "succeeded" && in.Status != "failed" && in.Status != "cancelled") || (j.Status == "cancelling") != (in.Status == "cancelled") {
			return ErrTrainingConflict
		}
		if in.Status == "succeeded" {
			if j.Status != "uploading" {
				return ErrTrainingConflict
			}
			validated, validationErr := s.validateTrainingArtifacts(ctx, q, j)
			if validationErr != nil {
				artifactFailure = true
				return validationErr
			}
			if err = s.publishTrainingArtifacts(ctx, q, &j, validated); err != nil {
				artifactFailure = true
				return err
			}
		}
		j.Status = in.Status
		j.ErrorCode = RedactTrainingText(in.ErrorCode)
		j.ErrorMessage = RedactTrainingText(in.ErrorMessage)
		releaseTrainingJob(&j, s.now())
		j.Version++
		out, err = saveTrainingJob(ctx, q, j)
		changed = err == nil
		return err
	})
	if err != nil && artifactFailure {
		_, failureErr := s.mutateJob(ctx, ws, c.JobID, func(q *db.Queries, j *db.TrainingJob) error {
			if leaseErr := s.validateClaim(*j, c); leaseErr != nil {
				return leaseErr
			}
			if in.Version != j.Version {
				return ErrTrainingConflict
			}
			uploads, listErr := q.ListTrainingArtifactUploads(ctx, db.ListTrainingArtifactUploadsParams{WorkspaceID: ws, JobID: j.ID})
			if listErr != nil {
				return listErr
			}
			if cleanupErr := scheduleTrainingUploadCleanup(ctx, q, s.now(), uploads); cleanupErr != nil {
				return cleanupErr
			}
			j.Status = "failed"
			j.ErrorCode = "artifact_validation_failed"
			j.ErrorMessage = "training artifacts failed control-plane validation"
			releaseTrainingJob(j, s.now())
			return nil
		})
		if failureErr != nil {
			return out, failureErr
		}
		return out, ErrTrainingArtifactInvalid
	}
	if err == nil && changed {
		s.publish(out, true)
		if out.Status == "succeeded" && out.OutputAssetID.Valid && s.Bus != nil {
			assetPayload := map[string]any{
				"asset_id":   out.OutputAssetID,
				"version_id": out.OutputVersionID,
				"action":     "training_model_published",
			}
			if out.IssueID.Valid {
				assetPayload["issue_id"] = out.IssueID
			}
			s.Bus.Publish(events.Event{Type: protocol.EventAssetChanged, WorkspaceID: ws.String(), ActorType: "system", Payload: assetPayload})
		}
	}
	return out, err
}

// Start runs only control-plane reclamation. It never starts training processes.
func (s *TrainingService) Start(ctx context.Context) {
	_ = s.startTrainingServiceMaintenance(ctx, trainingLeaseReclaimInterval, trainingOnboardingPendingReconcileInterval)
}

func (s *TrainingService) startTrainingServiceMaintenance(ctx context.Context, leaseInterval, revocationInterval time.Duration) <-chan struct{} {
	if ctx == nil {
		ctx = context.Background()
	}
	if leaseInterval <= 0 {
		leaseInterval = trainingLeaseReclaimInterval
	}
	if revocationInterval <= 0 {
		revocationInterval = trainingOnboardingPendingReconcileInterval
	}
	var maintenance sync.WaitGroup
	maintenance.Add(2)
	go func() {
		defer maintenance.Done()
		leaseTicker := time.NewTicker(leaseInterval)
		defer leaseTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-leaseTicker.C:
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							slog.Warn("training lease reclamation panicked", "panic", recovered)
						}
					}()
					if err := s.ReclaimExpired(ctx); err != nil && !errors.Is(err, context.Canceled) {
						slog.Warn("training lease reclamation failed", "error", err)
					}
				}()
			}
		}
	}()
	go func() {
		defer maintenance.Done()
		revocationTicker := time.NewTicker(revocationInterval)
		defer revocationTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-revocationTicker.C:
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							slog.Warn("training onboarding revocation reconciliation panicked", "panic", recovered)
						}
					}()
					if _, err := s.reconcileTrainingOnboardingPendingRevocations(ctx); err != nil && !errors.Is(err, context.Canceled) {
						slog.Warn("training onboarding revocation reconciliation failed", "error", err)
					}
				}()
			}
		}
	}()
	done := make(chan struct{})
	go func() {
		maintenance.Wait()
		close(done)
	}()
	return done
}
