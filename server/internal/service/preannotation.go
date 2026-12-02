package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	ErrPreannotationConflict    = errors.New("preannotation state changed; refresh before continuing")
	ErrPreannotationUnavailable = errors.New("the configured annotation platform is unavailable")
)

type PreannotationCVAT interface {
	Snapshot(context.Context, string) (pa.CVATSnapshot, error)
	ImportStatus(context.Context, string) (string, error)
}

// Only adapters capable of enforcing the baseline at the write boundary may
// implement this interface. The stock CVAT connection supports readback only.
type protectedPreannotationImport interface {
	SubmitProtectedImport(ctx context.Context, taskID, requestID, baselineDigest string, flow pa.Workflow, labels []pa.CVATLabel) error
}

type PreannotationService struct {
	Tasks *TaskService
	// Connections are operator-configured, workspace-scoped and never model arguments.
	Connection            func(workspace, name string) (PreannotationCVAT, error)
	ValidateSource        func(context.Context, db.PreannotationWorkflow, pa.Item) error
	TrainingTargetAllowed func(workspace, connection, task string) bool
}

type PreannotationCreate struct {
	ID, WorkspaceID, IssueID, AgentID, AccountableUserID pgtype.UUID
	ConnectionName, CVATTaskID, Instructions             string
	Labels                                               []string
	Items                                                []pa.Item
	ModelConfig                                          []byte
	Baseline                                             pa.CVATSnapshot
}

type PreannotationProgress struct {
	ID              string          `json:"id"`
	IssueID         string          `json:"issue_id"`
	Status          string          `json:"status"`
	Enabled         bool            `json:"enabled"`
	ExpectedItems   int32           `json:"expected_items"`
	Counts          pa.Counts       `json:"counts"`
	TotalUnits      int             `json:"total_units"`
	FinishedUnits   int             `json:"finished_units"`
	ActiveUnitID    string          `json:"active_unit_id,omitempty"`
	ActiveTaskID    string          `json:"active_task_id,omitempty"`
	NextAttemptAt   *time.Time      `json:"next_attempt_at,omitempty"`
	CanControl      bool            `json:"can_control,omitempty"`
	LastError       string          `json:"last_error,omitempty"`
	OutputDigest    string          `json:"output_sha256,omitempty"`
	ImportRequestID string          `json:"import_request_id,omitempty"`
	ImportReceipt   json.RawMessage `json:"import_receipt,omitempty"`
	Items           []pa.Item       `json:"items"`
}

func preannotationHash(v any) string {
	raw, _ := json.Marshal(v)
	var value any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&value)
	raw, _ = json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func preannotationText(v string) pgtype.Text { return pgtype.Text{String: v, Valid: v != ""} }
func preannotationImportIntentAt(raw json.RawMessage) (time.Time, error) {
	var receipt struct {
		IntentAt time.Time `json:"intent_at"`
	}
	if json.Unmarshal(raw, &receipt) != nil || receipt.IntentAt.IsZero() {
		return time.Time{}, errors.New("preannotation: invalid persisted import intent")
	}
	return receipt.IntentAt, nil
}
func preannotationFinal(status string) bool {
	return status == string(pa.ItemDetected) || status == string(pa.ItemNoDetection) || status == string(pa.ItemNeedsReview)
}
func preannotationUpdate(ctx context.Context, q *db.Queries, w db.PreannotationWorkflow) (db.PreannotationWorkflow, error) {
	return q.UpdatePreannotationWorkflow(ctx, db.UpdatePreannotationWorkflowParams{WorkspaceID: w.WorkspaceID, ID: w.ID, Status: w.Status, Enabled: w.Enabled, LastError: w.LastError, NextAttemptAt: w.NextAttemptAt, ActiveUnitID: w.ActiveUnitID, ImportIdempotencyKey: w.ImportIdempotencyKey, ImportRequestID: w.ImportRequestID, ImportReceipt: w.ImportReceipt, LeaseToken: w.LeaseToken})
}
func (s *PreannotationService) authorized(ctx context.Context, q *db.Queries, w db.PreannotationWorkflow) error {
	if _, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: w.AccountableUserID, WorkspaceID: w.WorkspaceID}); err != nil {
		return errors.New("preannotation: initiating member is unavailable")
	}
	_, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: w.IssueID, WorkspaceID: w.WorkspaceID})
	if err != nil {
		return errors.New("preannotation: issue is unavailable")
	}
	agent, err := q.GetAgent(ctx, w.AgentID)
	if err != nil || agent.WorkspaceID != w.WorkspaceID || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		return errors.New("preannotation: agent is unavailable")
	}
	if !CanMemberInvokeAgent(ctx, q, agent, w.AccountableUserID, w.WorkspaceID) {
		return errors.New("preannotation: initiating member can no longer invoke this agent")
	}
	runtime, err := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{ID: agent.RuntimeID, WorkspaceID: w.WorkspaceID})
	if err != nil || runtime.Provider != "native" {
		return errors.New("preannotation: native runtime required")
	}
	_, err = s.trainingSquad(ctx, q, w)
	return err
}

func (s *PreannotationService) trainingSquad(ctx context.Context, q *db.Queries, w db.PreannotationWorkflow) (pgtype.UUID, error) {
	link, err := q.GetTrainingProcessIssue(ctx, db.GetTrainingProcessIssueParams{WorkspaceID: w.WorkspaceID, IssueID: w.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	if s.TrainingTargetAllowed == nil || !s.TrainingTargetAllowed(w.WorkspaceID.String(), w.ConnectionName, w.CvatTaskID) {
		return pgtype.UUID{}, errors.New("preannotation: training annotation target is unavailable")
	}
	processes := &TrainingProcessService{Queries: q, TxStarter: s.Tasks.TxStarter}
	process, err := processes.view(ctx, q, w.WorkspaceID, link.ProcessID, w.AccountableUserID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if !process.CanEdit || process.BlockedReason != "" || !slices.ContainsFunc(process.Roles, func(role TrainingProcessRole) bool { return role.AgentID == w.AgentID.String() }) {
		return pgtype.UUID{}, errors.New("preannotation: training process authorization changed")
	}
	return util.ParseUUID(process.SquadID)
}

func (s *PreannotationService) Create(ctx context.Context, in PreannotationCreate) (PreannotationProgress, error) {
	if s.Tasks == nil || s.Tasks.TxStarter == nil || s.Connection == nil || s.ValidateSource == nil {
		return PreannotationProgress{}, errors.New("preannotation is not configured")
	}
	if !in.ID.Valid || !in.WorkspaceID.Valid || !in.IssueID.Valid || !in.AgentID.Valid || !in.AccountableUserID.Valid || len(in.Items) == 0 || len(in.Items) > 2000 || len(in.Labels) == 0 || len(in.Labels) > 100 || len(in.Instructions) == 0 || len(in.Instructions) > 16000 || len(in.ModelConfig) == 0 {
		return PreannotationProgress{}, errors.New("preannotation: incomplete workflow specification")
	}
	labels := map[string]bool{}
	for _, label := range in.Labels {
		if label == "" || labels[label] || len(label) > 100 {
			return PreannotationProgress{}, errors.New("preannotation: invalid labels")
		}
		labels[label] = true
	}
	items := append([]pa.Item(nil), in.Items...)
	slices.SortFunc(items, func(a, b pa.Item) int { return a.Frame - b.Frame })
	for i := range items {
		items[i].Status = pa.ItemNoDetection
		items[i].Annotations = nil
		items[i].Coverage = []pa.Region{{Width: items[i].Width, Height: items[i].Height}}
	}
	w := pa.Workflow{ID: util.UUIDToString(in.ID), Status: pa.StatusValidating, ExpectedItems: len(items), Items: items, AllowedLabels: labels}
	if err := w.ValidateForImport(); err != nil {
		return PreannotationProgress{}, err
	}
	if err := pa.VerifyCVAT(in.Baseline, items, nil); err != nil {
		return PreannotationProgress{}, fmt.Errorf("preannotation requires an empty target with matching full media: %w", err)
	}
	for label := range labels {
		found := false
		for _, l := range in.Baseline.Labels {
			found = found || l.Name == label
		}
		if !found {
			return PreannotationProgress{}, errors.New("preannotation: CVAT labels do not match")
		}
	}
	manifest := preannotationHash(items)
	spec, _ := json.Marshal(in.Labels)
	baseline, _ := json.Marshal(in.Baseline)
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return PreannotationProgress{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	// Parent ownership locks serialize create against teardown and other creates.
	if _, err = q.LockWorkspaceForDelete(ctx, in.WorkspaceID); err != nil {
		return PreannotationProgress{}, err
	}
	if _, err = q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{ID: in.IssueID, WorkspaceID: in.WorkspaceID}); err != nil {
		return PreannotationProgress{}, err
	}
	prior, err := q.GetPreannotationWorkflow(ctx, db.GetPreannotationWorkflowParams{WorkspaceID: in.WorkspaceID, ID: in.ID})
	if err == nil {
		if prior.IssueID != in.IssueID || prior.AgentID != in.AgentID || prior.AccountableUserID != in.AccountableUserID || prior.SourceManifestSha256 != manifest || prior.CvatTaskID != in.CVATTaskID || prior.ConnectionName != in.ConnectionName || prior.ModelConfigSha256 != preannotationHash(json.RawMessage(in.ModelConfig)) || preannotationHash(json.RawMessage(prior.LabelSpec)) != preannotationHash(json.RawMessage(spec)) || prior.Instructions != in.Instructions {
			return PreannotationProgress{}, ErrPreannotationConflict
		}
		return s.Status(ctx, in.WorkspaceID, in.ID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return PreannotationProgress{}, err
	}
	row, err := q.CreatePreannotationWorkflow(ctx, db.CreatePreannotationWorkflowParams{ID: in.ID, WorkspaceID: in.WorkspaceID, IssueID: in.IssueID, SourceIssueID: in.IssueID, AgentID: in.AgentID, AccountableUserID: in.AccountableUserID, ConnectionName: in.ConnectionName, CvatTaskID: in.CVATTaskID, SourceManifestSha256: manifest, LabelSpec: spec, ModelConfigSha256: preannotationHash(json.RawMessage(in.ModelConfig)), ExpectedItems: int32(len(items)), CvatBaseline: baseline, ModelConfig: in.ModelConfig, Instructions: in.Instructions})
	if err != nil {
		return PreannotationProgress{}, err
	}
	if err = s.authorized(ctx, q, row); err != nil {
		return PreannotationProgress{}, err
	}
	for _, item := range items {
		id, parseErr := util.ParseUUID(item.AttachmentID)
		if parseErr != nil {
			return PreannotationProgress{}, parseErr
		}
		if err = s.ValidateSource(ctx, row, item); err != nil {
			return PreannotationProgress{}, err
		}
		if err = q.CreatePreannotationItem(ctx, db.CreatePreannotationItemParams{WorkflowID: row.ID, AttachmentID: id, Filename: item.Filename, Sha256: item.SHA256, FrameIndex: int32(item.Frame), Width: int32(item.Width), Height: int32(item.Height)}); err != nil {
			return PreannotationProgress{}, err
		}
		regions, e := pa.PlanRegions(item.Width, item.Height, 2048, 256)
		if e != nil {
			return PreannotationProgress{}, e
		}
		for ordinal, region := range regions {
			raw, _ := json.Marshal(region)
			if err = q.CreatePreannotationUnit(ctx, db.CreatePreannotationUnitParams{ID: dbid.NewV7(), WorkspaceID: row.WorkspaceID, WorkflowID: row.ID, AttachmentID: id, Ordinal: int32(ordinal), Region: raw}); err != nil {
				return PreannotationProgress{}, err
			}
		}
	}
	row.Status = "annotating"
	row.Enabled = true
	if _, err = preannotationUpdate(ctx, q, row); err != nil {
		return PreannotationProgress{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return PreannotationProgress{}, err
	}
	return s.Status(ctx, row.WorkspaceID, row.ID)
}

func preannotationItem(row db.PreannotationItem) (pa.Item, error) {
	item := pa.Item{AttachmentID: util.UUIDToString(row.AttachmentID), Filename: row.Filename, SHA256: row.Sha256, Frame: int(row.FrameIndex), Width: int(row.Width), Height: int(row.Height), Status: pa.ItemStatus(row.Status)}
	if json.Unmarshal(row.Coverage, &item.Coverage) != nil || json.Unmarshal(row.Annotations, &item.Annotations) != nil {
		return item, errors.New("preannotation: invalid stored image result")
	}
	return item, nil
}
func preannotationWorkflow(ctx context.Context, q *db.Queries, row db.PreannotationWorkflow) (pa.Workflow, error) {
	w := pa.Workflow{ID: util.UUIDToString(row.ID), Status: pa.WorkflowStatus(row.Status), ExpectedItems: int(row.ExpectedItems), SourceManifestSHA: row.SourceManifestSha256, AllowedLabels: map[string]bool{}}
	var labels []string
	if json.Unmarshal(row.LabelSpec, &labels) != nil {
		return w, errors.New("preannotation: invalid stored labels")
	}
	for _, l := range labels {
		w.AllowedLabels[l] = true
	}
	items, err := q.ListPreannotationItems(ctx, row.ID)
	if err != nil {
		return w, err
	}
	for _, item := range items {
		v, e := preannotationItem(item)
		if e != nil {
			return w, e
		}
		w.Items = append(w.Items, v)
	}
	return w, nil
}
func (s *PreannotationService) Status(ctx context.Context, workspace, id pgtype.UUID) (PreannotationProgress, error) {
	row, err := s.Tasks.Queries.GetPreannotationWorkflow(ctx, db.GetPreannotationWorkflowParams{WorkspaceID: workspace, ID: id})
	if err != nil {
		return PreannotationProgress{}, err
	}
	w, err := preannotationWorkflow(ctx, s.Tasks.Queries, row)
	if err != nil {
		return PreannotationProgress{}, err
	}
	units, err := s.Tasks.Queries.ListPreannotationUnits(ctx, id)
	if err != nil {
		return PreannotationProgress{}, err
	}
	progress := PreannotationProgress{ID: w.ID, IssueID: util.UUIDToString(row.IssueID), Status: row.Status, Enabled: row.Enabled, ExpectedItems: row.ExpectedItems, Counts: w.Counts(), TotalUnits: len(units), LastError: row.LastError.String, ImportRequestID: row.ImportRequestID.String, ImportReceipt: row.ImportReceipt, Items: w.Items}
	if row.Status == "awaiting_manual_delivery" || row.Status == "ready_for_human_review" {
		progress.OutputDigest = preannotationHash(w.Items)
	}
	if row.ActiveUnitID.Valid {
		progress.ActiveUnitID = util.UUIDToString(row.ActiveUnitID)
	}
	if row.NextAttemptAt.Valid {
		progress.NextAttemptAt = &row.NextAttemptAt.Time
	}
	for _, unit := range units {
		if preannotationFinal(unit.Status) {
			progress.FinishedUnits++
		}
		if unit.ID == row.ActiveUnitID && unit.TaskID.Valid {
			progress.ActiveTaskID = util.UUIDToString(unit.TaskID)
		}
	}
	return progress, nil
}

func (s *PreannotationService) Control(ctx context.Context, workspace, id, user pgtype.UUID, action string) (PreannotationProgress, error) {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return PreannotationProgress{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	w, err := q.LockPreannotationWorkflow(ctx, db.LockPreannotationWorkflowParams{WorkspaceID: workspace, ID: id})
	if err != nil {
		return PreannotationProgress{}, err
	}
	if w.AccountableUserID != user {
		return PreannotationProgress{}, errors.New("preannotation: only initiating member may control this workflow")
	}
	switch action {
	case "verify-delivery":
		if w.Status == "ready_for_human_review" {
			return s.Status(ctx, workspace, id)
		}
		if err = s.verifyManualDelivery(ctx, q, &w); err != nil {
			return PreannotationProgress{}, err
		}
	case "pause":
		if !w.Enabled {
			return s.Status(ctx, workspace, id)
		}
		w.Status = "paused"
		w.Enabled = false
	case "cancel":
		if w.Status == "ready_for_human_review" || w.Status == "importing" || w.Status == "verifying" {
			return PreannotationProgress{}, ErrPreannotationConflict
		}
		w.Status = "cancelled"
		w.Enabled = false
	case "resume":
		if w.Status != "paused" {
			return PreannotationProgress{}, ErrPreannotationConflict
		}
		if err = s.authorized(ctx, q, w); err != nil {
			return PreannotationProgress{}, err
		}
		w.Status = "annotating"
		if w.ImportRequestID.Valid {
			w.Status = "importing"
		}
		w.Enabled = true
		w.NextAttemptAt = pgtype.Timestamptz{}
		w.LastError = pgtype.Text{}
		w.ActiveUnitID = pgtype.UUID{}
		if err = q.ResetPreannotationUnitsForResume(ctx, db.ResetPreannotationUnitsForResumeParams{WorkspaceID: workspace, WorkflowID: id}); err != nil {
			return PreannotationProgress{}, err
		}
		if err = q.ResetPreannotationWorkflowAttempts(ctx, db.ResetPreannotationWorkflowAttemptsParams{WorkspaceID: workspace, ID: id}); err != nil {
			return PreannotationProgress{}, err
		}
	default:
		return PreannotationProgress{}, errors.New("preannotation: invalid action")
	}
	if _, err = preannotationUpdate(ctx, q, w); err != nil {
		return PreannotationProgress{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return PreannotationProgress{}, err
	}
	return s.Status(ctx, workspace, id)
}

// Submit is a task-bound CAS. The HTTP boundary additionally checks the live
// dispatch, session lease, started tool and the inspected crop reference.
func (s *PreannotationService) Submit(ctx context.Context, workspace, taskID pgtype.UUID, result pa.Result) (string, error) {
	return s.submit(ctx, workspace, taskID, result, nil)
}
func (s *PreannotationService) SubmitRun(ctx context.Context, workspace, taskID pgtype.UUID, req pa.SubmitRequest) (string, error) {
	return s.submit(ctx, workspace, taskID, req.Result, func(q *db.Queries, task db.AgentTaskQueue, unit db.PreannotationUnit) error {
		dispatched, err := time.Parse(time.RFC3339Nano, req.Claim.DispatchedAt)
		if err != nil || task.Status != "running" || task.Attempt != req.Claim.Attempt || !task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(dispatched) {
			return ErrPreannotationConflict
		}
		return nil
	})
}
func (s *PreannotationService) submit(ctx context.Context, workspace, taskID pgtype.UUID, result pa.Result, verify func(*db.Queries, db.AgentTaskQueue, db.PreannotationUnit) error) (string, error) {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	unit, err := q.GetPreannotationTaskUnitAnyState(ctx, db.GetPreannotationTaskUnitAnyStateParams{WorkspaceID: workspace, TaskID: taskID})
	if err != nil {
		return "", err
	}
	w, err := q.LockPreannotationWorkflow(ctx, db.LockPreannotationWorkflowParams{WorkspaceID: workspace, ID: unit.WorkflowID})
	if err != nil {
		return "", err
	}
	unit, err = q.LockPreannotationUnit(ctx, db.LockPreannotationUnitParams{WorkspaceID: workspace, ID: unit.ID})
	if err != nil {
		return "", err
	}
	if w.Status != "annotating" || !w.Enabled || unit.TaskID != taskID {
		return "", ErrPreannotationConflict
	}
	task, err := q.LockPreannotationTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	if task.Status != "running" {
		return "", ErrPreannotationConflict
	}
	if verify != nil {
		if err = verify(q, task, unit); err != nil {
			return "", err
		}
	}
	var labels []string
	var region pa.Region
	if json.Unmarshal(w.LabelSpec, &labels) != nil || json.Unmarshal(unit.Region, &region) != nil {
		return "", errors.New("preannotation: invalid assignment")
	}
	if _, err = (pa.Assignment{Region: region, Labels: labels}).ValidateResult(result); err != nil {
		return "", err
	}
	digest := preannotationHash(result)
	if preannotationFinal(unit.Status) {
		if unit.ResultDigest.String != digest {
			return "", ErrPreannotationConflict
		}
		return digest, nil
	}
	if unit.Status != "processing" {
		return "", ErrPreannotationConflict
	}
	raw, _ := json.Marshal(result)
	if _, err = q.CommitPreannotationUnit(ctx, db.CommitPreannotationUnitParams{WorkspaceID: workspace, ID: unit.ID, TaskID: taskID, Status: string(result.Status), Result: raw, ResultDigest: preannotationText(digest)}); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return digest, nil
}

func (s *PreannotationService) Tick(ctx context.Context) error {
	if s == nil || s.Connection == nil || s.ValidateSource == nil {
		return nil
	}
	rows, err := s.Tasks.Queries.ListDuePreannotationWorkflows(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, w := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lease, err := s.Tasks.Queries.LeasePreannotationWorkflow(ctx, db.LeasePreannotationWorkflowParams{WorkspaceID: w.WorkspaceID, ID: w.ID, LeaseToken: dbid.NewV7()})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		err = s.step(ctx, lease)
		if err != nil {
			_ = s.Tasks.Queries.RecordPreannotationRetry(ctx, db.RecordPreannotationRetryParams{WorkspaceID: w.WorkspaceID, ID: w.ID, LeaseToken: lease.LeaseToken})
		}
		_ = s.Tasks.Queries.ReleasePreannotationWorkflow(context.WithoutCancel(ctx), db.ReleasePreannotationWorkflowParams{WorkspaceID: w.WorkspaceID, ID: w.ID, LeaseToken: lease.LeaseToken})
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *PreannotationService) step(ctx context.Context, leased db.PreannotationWorkflow) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	w, err := q.LockPreannotationWorkflow(ctx, db.LockPreannotationWorkflowParams{WorkspaceID: leased.WorkspaceID, ID: leased.ID})
	if err != nil {
		return err
	}
	if !w.Enabled || w.LeaseToken != leased.LeaseToken || !w.LeaseExpiresAt.Valid || !w.LeaseExpiresAt.Time.After(time.Now()) {
		return ErrPreannotationConflict
	}
	w.NextAttemptAt = pgtype.Timestamptz{}
	pause := func(reason string) { w.Status = "paused"; w.Enabled = false; w.LastError = preannotationText(reason) }
	if err = s.authorized(ctx, q, w); err != nil {
		pause(err.Error())
	}
	var enqueued *db.AgentTaskQueue
	var importClient protectedPreannotationImport
	var importWorkflow pa.Workflow
	var importLabels []pa.CVATLabel
	var importBaseline string
	switch w.Status {
	case "annotating":
		units, e := q.ListPreannotationUnits(ctx, w.ID)
		if e != nil {
			return e
		}
		// A submitted crop cannot race the next run: let the producing task finish.
		for _, unit := range units {
			if unit.TaskID.Valid {
				task, e := q.GetAgentTask(ctx, unit.TaskID)
				if e != nil {
					return e
				}
				if task.Status == "cancelled" && unit.ID == w.ActiveUnitID {
					pause("preannotation: a crop run was cancelled; resume explicitly")
					break
				}
				if task.Status == "queued" || task.Status == "dispatched" || task.Status == "running" {
					return tx.Commit(ctx)
				}
			}
		}
		if w.Status == "paused" {
			break
		}
		pending := false
		for _, unit := range units {
			if preannotationFinal(unit.Status) {
				continue
			}
			pending = true
			if unit.Status == "processing" {
				if err = q.FailPreannotationUnit(ctx, db.FailPreannotationUnitParams{WorkspaceID: w.WorkspaceID, ID: unit.ID, TaskID: unit.TaskID, Error: preannotationText("crop run ended without a committed result"), Column5: float64(int64(10) * (int64(1) << min(unit.AttemptCount, 6)))}); err != nil {
					return err
				}
				w.NextAttemptAt = pgtype.Timestamptz{Time: time.Now().Add(20 * time.Second), Valid: true}
				break
			}
			if unit.AttemptCount >= 3 {
				pause("preannotation: crop retry limit reached; inspect the failed run")
				break
			}
			if unit.NextAttemptAt.Valid && unit.NextAttemptAt.Time.After(time.Now()) {
				w.NextAttemptAt = unit.NextAttemptAt
				break
			}
			items, e := preannotationWorkflow(ctx, q, w)
			if e != nil {
				return e
			}
			var item pa.Item
			for _, v := range items.Items {
				if v.AttachmentID == util.UUIDToString(unit.AttachmentID) {
					item = v
					break
				}
			}
			if err = s.ValidateSource(ctx, w, item); err != nil {
				pause(err.Error())
				break
			}
			task, e := s.enqueue(ctx, q, w, unit)
			if errors.Is(e, ErrDuplicatePendingTask) {
				w.NextAttemptAt = pgtype.Timestamptz{Time: time.Now().Add(15 * time.Second), Valid: true}
				break
			}
			if e != nil {
				return e
			}
			if _, err = q.SetPreannotationUnitTask(ctx, db.SetPreannotationUnitTaskParams{WorkspaceID: w.WorkspaceID, ID: unit.ID, TaskID: task.ID}); err != nil {
				return err
			}
			w.ActiveUnitID = unit.ID
			enqueued = &task
			break
		}
		if !pending {
			if err = s.aggregate(ctx, q, w, units); err != nil {
				pause(err.Error())
			} else {
				w.Status = "validating"
				w.ActiveUnitID = pgtype.UUID{}
			}
		}
	case "validating":
		flow, e := preannotationWorkflow(ctx, q, w)
		if e != nil {
			return e
		}
		if e = flow.ValidateForImport(); e != nil {
			pause(e.Error())
			break
		}
		for _, item := range flow.Items {
			if e = s.ValidateSource(ctx, w, item); e != nil {
				break
			}
		}
		if e != nil {
			pause(e.Error())
			break
		}
		client, e := s.Connection(util.UUIDToString(w.WorkspaceID), w.ConnectionName)
		if e != nil {
			pause(e.Error())
			break
		}
		snap, e := client.Snapshot(ctx, w.CvatTaskID)
		if e != nil {
			return e
		}
		var baseline pa.CVATSnapshot
		if json.Unmarshal(w.CvatBaseline, &baseline) != nil {
			return errors.New("preannotation: invalid baseline")
		}
		baselineDigest := pa.SnapshotDigest(baseline)
		expected, e := pa.ExpectedAnnotations(flow, baseline.Labels)
		if e != nil {
			pause(e.Error())
			break
		}
		protected, protectedOK := client.(protectedPreannotationImport)
		if pa.SnapshotDigest(snap) != baselineDigest || len(expected) > 0 && !protectedOK {
			w.Status = "awaiting_manual_delivery"
			w.Enabled = false
			break
		}
		key, e := pa.ImportIdempotencyKey(flow.ID, preannotationHash(flow.Items))
		if e != nil {
			return e
		}
		w.ImportIdempotencyKey = preannotationText(key)
		w.ImportRequestID = preannotationText(util.UUIDToString(dbid.NewV7()))
		w.Status = "importing"
		w.ImportReceipt, _ = json.Marshal(map[string]any{"intent_at": time.Now().UTC(), "output_sha256": preannotationHash(flow.Items), "request_id": w.ImportRequestID.String})
		if len(expected) == 0 {
			w.Status = "verifying"
		} else {
			importClient = protected
			importWorkflow = flow
			importLabels = snap.Labels
			importBaseline = baselineDigest
		}
	case "importing":
		client, e := s.Connection(util.UUIDToString(w.WorkspaceID), w.ConnectionName)
		if e != nil {
			pause(e.Error())
			break
		}
		status, e := client.ImportStatus(ctx, w.ImportRequestID.String)
		if e != nil {
			return e
		}
		intentAt, e := preannotationImportIntentAt(w.ImportReceipt)
		if e != nil {
			return e
		}
		switch status {
		case "finished":
			w.Status = "verifying"
		case "failed":
			pause("preannotation: CVAT import failed; persisted request must be reconciled before another write")
		case "queued", "started":
			if time.Since(intentAt) > 24*time.Hour {
				pause("preannotation: CVAT import timed out; reconcile the persisted request")
			} else {
				w.NextAttemptAt = pgtype.Timestamptz{Time: time.Now().Add(15 * time.Second), Valid: true}
			}
		default:
			// A lost response can leave a request temporarily absent from the status
			// endpoint. Keep polling its durable identity; never replay the write.
			if time.Since(intentAt) > 24*time.Hour {
				pause("preannotation: CVAT import outcome remained unknown; reconcile the persisted request")
			} else {
				w.NextAttemptAt = pgtype.Timestamptz{Time: time.Now().Add(15 * time.Second), Valid: true}
			}
		}
	case "verifying":
		client, e := s.Connection(util.UUIDToString(w.WorkspaceID), w.ConnectionName)
		if e != nil {
			pause(e.Error())
			break
		}
		snap, e := client.Snapshot(ctx, w.CvatTaskID)
		if e != nil {
			return e
		}
		flow, e := preannotationWorkflow(ctx, q, w)
		if e != nil {
			return e
		}
		var baseline pa.CVATSnapshot
		if json.Unmarshal(w.CvatBaseline, &baseline) != nil {
			return errors.New("preannotation: invalid baseline")
		}
		expected, e := pa.ExpectedAnnotations(flow, baseline.Labels)
		if e != nil {
			return e
		}
		if e = pa.VerifyCVATLabels(snap.Labels, baseline.Labels); e != nil {
			pause(e.Error())
			break
		}
		if e = pa.VerifyCVAT(snap, flow.Items, expected); e != nil {
			pause(e.Error())
			break
		}
		w.Status = "ready_for_human_review"
		w.Enabled = false
		w.LastError = pgtype.Text{}
		w.ImportReceipt, _ = json.Marshal(map[string]any{"request_id": w.ImportRequestID.String, "verified_at": time.Now().UTC(), "snapshot_sha256": pa.SnapshotDigest(snap), "output_sha256": preannotationHash(flow.Items), "images": len(flow.Items), "boxes": len(expected)})
	}
	if w.Status != "paused" {
		w.LastError = pgtype.Text{}
	}
	if _, err = preannotationUpdate(ctx, q, w); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if enqueued != nil {
		s.Tasks.broadcastTaskEvent(ctx, protocol.EventTaskQueued, *enqueued)
		s.Tasks.NotifyTaskEnqueued(ctx, *enqueued)
	}
	if importClient != nil {
		// The intent is committed before the first and only write. Any transport
		// failure is recovered by polling the saved identity, never replaying PUT.
		return importClient.SubmitProtectedImport(ctx, w.CvatTaskID, w.ImportRequestID.String, importBaseline, importWorkflow, importLabels)
	}
	return nil
}

func (s *PreannotationService) aggregate(ctx context.Context, q *db.Queries, w db.PreannotationWorkflow, units []db.PreannotationUnit) error {
	flow, err := preannotationWorkflow(ctx, q, w)
	if err != nil {
		return err
	}
	var labels []string
	if json.Unmarshal(w.LabelSpec, &labels) != nil {
		return errors.New("preannotation: invalid labels")
	}
	for _, item := range flow.Items {
		var observations []pa.Observation
		for _, unit := range units {
			if util.UUIDToString(unit.AttachmentID) != item.AttachmentID {
				continue
			}
			var o pa.Observation
			if !preannotationFinal(unit.Status) || json.Unmarshal(unit.Region, &o.Region) != nil || json.Unmarshal(unit.Result, &o.Result) != nil {
				return errors.New("preannotation: incomplete crop results")
			}
			observations = append(observations, o)
		}
		merged, e := pa.Aggregate(item, labels, observations)
		if e != nil {
			return e
		}
		coverage, _ := json.Marshal(merged.Coverage)
		boxes, _ := json.Marshal(merged.Annotations)
		if string(boxes) == "null" {
			boxes = []byte("[]")
		}
		id, e := util.ParseUUID(item.AttachmentID)
		if e != nil {
			return e
		}
		if e = q.SetPreannotationItemResult(ctx, db.SetPreannotationItemResultParams{WorkflowID: w.ID, AttachmentID: id, Status: string(merged.Status), Coverage: coverage, Annotations: boxes}); e != nil {
			return e
		}
	}
	return nil
}

func (s *PreannotationService) enqueue(ctx context.Context, q *db.Queries, w db.PreannotationWorkflow, unit db.PreannotationUnit) (db.AgentTaskQueue, error) {
	issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: w.IssueID, WorkspaceID: w.WorkspaceID})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if err = guardIssueNotInTriage(ctx, q, w.IssueID, OriginNamed); err != nil {
		return db.AgentTaskQueue{}, err
	}
	agent, err := q.GetAgent(ctx, w.AgentID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	squad, err := s.trainingSquad(ctx, q, w)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	attr := s.Tasks.attributionForIssueTask(ctx, issue, squad, "direct_human", w.AccountableUserID)
	attr, err = s.Tasks.applyAttributionFallback(ctx, attr, agent)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	source, delegated, evidence, ref := attributionCreateParams(attr)
	task, err := q.CreateAgentTask(ctx, db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: agent.ID, RuntimeID: agent.RuntimeID, IssueID: issue.ID, SquadID: squad, ForceFreshSession: pgtype.Bool{Bool: true, Valid: true}, OriginatorUserID: attr.UserID, AccountableUserID: attr.AccountableUserID, RuleVersionID: attr.RuleVersionID, OriginatorSource: source, DelegatedFromTaskID: delegated, TriggerEvidenceKind: evidence, TriggerEvidenceRefID: ref})
	if isDuplicatePendingTaskErr(err) {
		return task, ErrDuplicatePendingTask
	}
	if err != nil {
		return task, err
	}
	var region pa.Region
	var labels []string
	if json.Unmarshal(unit.Region, &region) != nil || json.Unmarshal(w.LabelSpec, &labels) != nil {
		return task, errors.New("preannotation: invalid batch assignment")
	}
	assignment := pa.Batch{WorkflowID: util.UUIDToString(w.ID), UnitID: util.UUIDToString(unit.ID), Assignment: pa.Assignment{Region: region, Labels: labels}, Instructions: w.Instructions}
	raw, _ := json.Marshal(map[string]any{"type": "preannotation", "preannotation": assignment})
	err = q.SetPreannotationTaskContext(ctx, db.SetPreannotationTaskContextParams{ID: task.ID, Context: raw, NativeModelConfig: w.ModelConfig})
	return task, err
}
