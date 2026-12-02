package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type TrainingReference struct {
	VersionID      string `json:"version_id"`
	ManifestDigest string `json:"manifest_digest"`
}
type TrainingSpec struct {
	RunnerID             string             `json:"runner_id"`
	Dataset              TrainingReference  `json:"dataset"`
	BaseModel            *TrainingReference `json:"base_model,omitempty"`
	Evaluation           *TrainingReference `json:"evaluation,omitempty"`
	CodeSHA256           string             `json:"code_sha256"`
	EnvironmentSHA256    string             `json:"environment_sha256"`
	Config               json.RawMessage    `json:"config"`
	OutputName           string             `json:"output_name"`
	Framework            string             `json:"framework,omitempty"`
	TaskType             string             `json:"task_type,omitempty"`
	EvaluationSplit      string             `json:"evaluation_split,omitempty"`
	EvaluationProtocol   string             `json:"evaluation_protocol,omitempty"`
	EvaluationCodeSHA256 string             `json:"evaluation_code_sha256,omitempty"`
	TimeoutSeconds       int64              `json:"timeout_seconds"`
}
type TrainingInputFile struct {
	ID string `json:"id"`
	AssetFileInput
}
type TrainingInput struct {
	Role           string              `json:"role"`
	AssetID        string              `json:"asset_id"`
	VersionID      string              `json:"version_id"`
	ManifestDigest string              `json:"manifest_digest"`
	ApprovalID     string              `json:"approval_id,omitempty"`
	Files          []TrainingInputFile `json:"files,omitempty"`
}
type TrainingRun struct {
	ProcessContext     *ProcessTrainingRunContext `json:"process_context,omitempty"`
	ExternalJobID      string                     `json:"external_job_id,omitempty"`
	ExecutorState      string                     `json:"executor_state,omitempty"`
	ExecutorObservedAt *pgtype.Timestamptz        `json:"executor_observed_at,omitempty"`
	ID                 pgtype.UUID                `json:"id"`
	ActorID            pgtype.UUID                `json:"actor_id"`
	RunnerID           string                     `json:"runner_id"`
	State              string                     `json:"state"`
	SpecDigest         string                     `json:"spec_digest"`
	ConfigSHA256       string                     `json:"config_sha256"`
	CodeSHA256         string                     `json:"code_sha256"`
	EnvironmentSHA256  string                     `json:"environment_sha256"`
	Inputs             []TrainingInput            `json:"inputs"`
	OutputAssetID      pgtype.UUID                `json:"output_asset_id"`
	OutputVersionID    pgtype.UUID                `json:"output_version_id"`
	ErrorCode          string                     `json:"error_code"`
	CancelReason       string                     `json:"cancel_reason"`
	CreatedAt          pgtype.Timestamptz         `json:"created_at"`
	FinishedAt         pgtype.Timestamptz         `json:"finished_at"`
}
type AssetTrainingService struct {
	Queries              *db.Queries
	TxStarter            TxStarter
	Transfers            *AssetTransferService
	Executors            map[string]trainingexec.Executor
	PlanningLimits       map[string]trainingexec.Resources
	PlanningConfigKeys   map[string][]string
	ProcessPreannotation *PreannotationService
	Root                 string
	OnChanged            func(workspaceID, assetID string)
}

func trainingHash(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func trainingJSON(value any) []byte  { raw, _ := json.Marshal(value); return raw }
func TrainingRunDTO(row db.AssetTrainingRun) TrainingRun {
	var spec TrainingSpec
	_ = json.Unmarshal(row.Spec, &spec)
	_ = normalizeTrainingSpec(&spec, trainingexec.Descriptor{ID: spec.RunnerID, CodeSHA256: spec.CodeSHA256, EnvironmentSHA256: spec.EnvironmentSHA256})
	inputs := []TrainingInput{}
	_ = json.Unmarshal(row.Inputs, &inputs)
	for i := range inputs {
		inputs[i].Files = nil
	}
	out := TrainingRun{ID: row.ID, ActorID: row.ActorID, RunnerID: row.RunnerID, State: row.State, SpecDigest: row.SpecDigest, ConfigSHA256: trainingHash(spec.Config), CodeSHA256: spec.CodeSHA256, EnvironmentSHA256: spec.EnvironmentSHA256, Inputs: inputs, ErrorCode: row.ErrorCode, CancelReason: row.CancelReason, CreatedAt: row.CreatedAt, FinishedAt: row.FinishedAt}
	if row.ProcessID.Valid {
		pinned := trainingexec.Descriptor{ID: row.RunnerID, CodeSHA256: spec.CodeSHA256, EnvironmentSHA256: spec.EnvironmentSHA256}
		if normalizeTrainingSpec(&spec, pinned) == nil {
			out.ConfigSHA256 = trainingHash(spec.Config)
		}
		var process ProcessTrainingRunContext
		if json.Unmarshal(row.ProcessContext, &process) == nil && process.ProcessID == row.ProcessID.String() {
			out.ProcessContext = &process
			out.ExternalJobID = row.JobID
			out.ExecutorState = row.ExecutorState
			if row.ExecutorObservedAt.Valid {
				out.ExecutorObservedAt = &row.ExecutorObservedAt
			}
		}
	}
	if len(row.OutputDeclaration) > 0 && (!row.ProcessID.Valid || row.State == "succeeded") {
		out.OutputAssetID = row.OutputAssetID
		out.OutputVersionID = row.OutputVersionID
	}
	return out
}
func (s *AssetTrainingService) Capabilities() []trainingexec.Descriptor {
	items := []trainingexec.Descriptor{}
	for _, e := range s.Executors {
		items = append(items, e.Descriptor())
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}
func (s *AssetTrainingService) transaction(ctx context.Context, ws, actor pgtype.UUID, fn func(*db.Queries, db.Member) error) error {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	if _, err = q.LockAssetTransferWorkspace(ctx, ws); err != nil {
		return err
	}
	member, err := q.LockAssetTransferMember(ctx, db.LockAssetTransferMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return err
	}
	if err = fn(q, member); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *AssetTrainingService) captureInput(ctx context.Context, q *db.Queries, ws pgtype.UUID, ref TrainingReference, role string, approval bool) (TrainingInput, error) {
	in := TrainingInput{Role: role, VersionID: ref.VersionID, ManifestDigest: ref.ManifestDigest}
	version, err := util.ParseUUID(ref.VersionID)
	if err != nil || !trainingexec.DigestValid(ref.ManifestDigest) {
		return in, ErrAssetInvalid
	}
	asset, err := q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: version})
	if err != nil {
		return in, err
	}
	a, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: asset})
	if err != nil {
		return in, err
	}
	v, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset, ID: version})
	if err != nil {
		return in, err
	}
	kind := "dataset"
	if role == "base_model" {
		kind = "model"
	}
	if a.Kind != kind || a.ArchivedAt.Valid || v.PublicationStatus != "published" || v.VerificationStatus != "verified" || !v.ManifestDigest.Valid || v.ManifestDigest.String != ref.ManifestDigest || s.Transfers == nil {
		return in, ErrAssetConflict
	}
	files, err := q.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: ws, AssetID: asset, VersionID: version, PageLimit: 1001})
	if err != nil {
		return in, err
	}
	receipts, err := q.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: asset, VersionID: version})
	if err != nil {
		return in, err
	}
	digest, verified, err := assetManifest(kind, v.Metadata, files, receipts)
	if err != nil {
		return in, err
	}
	if !verified || digest != ref.ManifestDigest {
		return in, ErrAssetConflict
	}
	for _, r := range receipts {
		if r.StoreID != s.Transfers.Bytes.ID() {
			return in, ErrAssetStorageDisabled
		}
	}
	for _, f := range files {
		size := f.SizeBytes.Int64
		in.Files = append(in.Files, TrainingInputFile{ID: f.ID.String(), AssetFileInput: AssetFileInput{RelativePath: f.RelativePath, Role: f.Role, SizeBytes: &size, SHA256: f.Sha256.String, ContentType: f.ContentType}})
	}
	if role != "base_model" {
		hashes := make([]string, 0, len(files))
		for _, file := range files {
			hashes = append(hashes, file.Sha256.String)
		}
		unreviewed, err := q.TrainingFeedbackUnreviewedHashes(ctx, db.TrainingFeedbackUnreviewedHashesParams{
			WorkspaceID: ws, CandidateVersionID: version, Hashes: hashes,
		})
		if err != nil {
			return in, err
		}
		if len(unreviewed) > 0 {
			return in, ErrAssetConflict
		}
		if role == "evaluation" || approval {
			feedback, err := q.TrainingFeedbackSampleHashes(ctx, db.TrainingFeedbackSampleHashesParams{WorkspaceID: ws, Hashes: hashes})
			if err != nil {
				return in, err
			}
			if len(feedback) > 0 {
				return in, ErrAssetConflict
			}
		}
	}
	in.AssetID = asset.String()
	if approval {
		a, err := q.GetAssetTrainingApproval(ctx, db.GetAssetTrainingApprovalParams{WorkspaceID: ws, VersionID: version, ManifestDigest: ref.ManifestDigest})
		if err != nil {
			return in, err
		}
		in.ApprovalID = a.ID.String()
	}
	return in, nil
}
func (s *AssetTrainingService) Authorize(ctx context.Context, ws, asset, version, actor pgtype.UUID, digest, rationale string, approve bool) (*db.AssetTrainingApproval, error) {
	var out *db.AssetTrainingApproval
	err := s.transaction(ctx, ws, actor, func(q *db.Queries, member db.Member) error {
		if member.Role != "owner" && member.Role != "admin" {
			return ErrAssetConflict
		}
		v, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset, ID: version})
		if err != nil {
			return err
		}
		if !trainingexec.DigestValid(digest) || v.ManifestDigest.String != digest {
			return ErrAssetConflict
		}
		if !approve {
			if err := q.RevokeAssetTrainingApproval(ctx, db.RevokeAssetTrainingApprovalParams{WorkspaceID: ws, VersionID: version, ManifestDigest: digest}); err != nil {
				return err
			}
			return (&AssetService{}).audit(ctx, q, ws, asset, version, actor, "training_authorization_revoked", v.Revision)
		}
		if len(strings.TrimSpace(rationale)) < 10 || len(rationale) > 2000 {
			return ErrAssetInvalid
		}
		if _, err = s.captureInput(ctx, q, ws, TrainingReference{version.String(), digest}, "dataset", false); err != nil {
			return err
		}
		row, err := q.CreateAssetTrainingApproval(ctx, db.CreateAssetTrainingApprovalParams{ID: dbid.NewV7(), WorkspaceID: ws, VersionID: version, ManifestDigest: digest, ActorID: actor, Rationale: rationale})
		if err != nil {
			return err
		}
		out = &row
		return (&AssetService{}).audit(ctx, q, ws, asset, version, actor, "training_authorized", v.Revision)
	})
	return out, err
}
func normalizeTrainingSpec(spec *TrainingSpec, descriptor trainingexec.Descriptor) error {
	if spec.RunnerID != descriptor.ID || spec.CodeSHA256 != descriptor.CodeSHA256 || spec.EnvironmentSHA256 != descriptor.EnvironmentSHA256 || len(spec.OutputName) == 0 || len(spec.OutputName) > 200 || len(spec.Framework) > 200 || len(spec.TaskType) > 200 || len(spec.Config) > 64<<10 {
		return ErrAssetInvalid
	}
	if spec.TimeoutSeconds == 0 {
		spec.TimeoutSeconds = 86400
	}
	if spec.TimeoutSeconds < 60 || spec.TimeoutSeconds > 7*86400 {
		return ErrAssetInvalid
	}
	if spec.Evaluation != nil && (spec.EvaluationSplit == "" || len(spec.EvaluationSplit) > 200 || spec.EvaluationProtocol == "" || len(spec.EvaluationProtocol) > 2000 || !trainingexec.DigestValid(spec.EvaluationCodeSHA256)) {
		return ErrAssetInvalid
	}
	var config map[string]any
	decoder := json.NewDecoder(bytes.NewReader(spec.Config))
	decoder.UseNumber()
	if err := decoder.Decode(&config); err != nil || config == nil {
		return ErrAssetInvalid
	}
	if decoder.Decode(new(any)) != io.EOF {
		return ErrAssetInvalid
	}
	var inspect func(any, int) bool
	inspect = func(v any, depth int) bool {
		if depth > 32 {
			return false
		}
		switch x := v.(type) {
		case map[string]any:
			for k, value := range x {
				key := strings.ToLower(strings.ReplaceAll(k, "-", "_"))
				switch key {
				case "password", "secret", "token", "access_token", "authorization", "api_key", "credentials":
					return false
				}
				if !inspect(value, depth+1) {
					return false
				}
			}
		case []any:
			for _, value := range x {
				if !inspect(value, depth+1) {
					return false
				}
			}
		}
		return true
	}
	if !inspect(config, 0) {
		return ErrAssetInvalid
	}
	spec.Config = trainingJSON(config)
	return nil
}
func (s *AssetTrainingService) Submit(ctx context.Context, ws, actor pgtype.UUID, clientToken string, spec TrainingSpec) (TrainingRun, error) {
	var out db.AssetTrainingRun
	executor, ok := s.Executors[spec.RunnerID]
	if !ok || s.Root == "" || s.Transfers == nil {
		return TrainingRun{}, ErrAssetStorageDisabled
	}
	if err := normalizeTrainingSpec(&spec, executor.Descriptor()); err != nil {
		return TrainingRun{}, err
	}
	client, err := util.ParseUUID(clientToken)
	if err != nil {
		return TrainingRun{}, ErrAssetInvalid
	}
	raw := trainingJSON(spec)
	digest := trainingHash(raw)
	err = s.transaction(ctx, ws, actor, func(q *db.Queries, _ db.Member) error {
		prior, e := q.GetAssetTrainingRunByToken(ctx, db.GetAssetTrainingRunByTokenParams{WorkspaceID: ws, ActorID: actor, ClientToken: client})
		if e == nil {
			if prior.SpecDigest != digest {
				return ErrAssetConflict
			}
			out = prior
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		var inputs []TrainingInput
		in, e := s.captureInput(ctx, q, ws, spec.Dataset, "dataset", true)
		if e != nil {
			return e
		}
		inputs = append(inputs, in)
		if spec.BaseModel != nil {
			in, e = s.captureInput(ctx, q, ws, *spec.BaseModel, "base_model", false)
			if e != nil {
				return e
			}
			inputs = append(inputs, in)
		}
		if spec.Evaluation != nil {
			in, e = s.captureInput(ctx, q, ws, *spec.Evaluation, "evaluation", true)
			if e != nil {
				return e
			}
			inputs = append(inputs, in)
		}
		count := 0
		for _, in := range inputs {
			count += len(in.Files)
		}
		if count > 1000 {
			return ErrAssetQuota
		}
		out, e = q.CreateAssetTrainingRun(ctx, db.CreateAssetTrainingRunParams{ID: dbid.NewV7(), WorkspaceID: ws, ActorID: actor, ClientToken: client, RunnerID: spec.RunnerID, Spec: raw, SpecDigest: digest, Inputs: trainingJSON(inputs), OutputAssetID: dbid.NewV7(), OutputVersionID: dbid.NewV7()})
		if e != nil {
			return e
		}
		asset, _ := util.ParseUUID(inputs[0].AssetID)
		version, _ := util.ParseUUID(inputs[0].VersionID)
		return (&AssetService{}).audit(ctx, q, ws, asset, version, actor, "training_submitted", 0)
	})
	return TrainingRunDTO(out), err
}
func (s *AssetTrainingService) Cancel(ctx context.Context, ws, id, actor pgtype.UUID) error {
	return s.transaction(ctx, ws, actor, func(q *db.Queries, member db.Member) error {
		run, err := q.LockAssetTrainingRun(ctx, db.LockAssetTrainingRunParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return err
		}
		if run.ActorID != actor && member.Role != "admin" && member.Role != "owner" {
			return ErrAssetConflict
		}
		if run.State == "succeeded" || run.State == "failed" || run.State == "cancelled" || run.State == "cancelling" {
			return nil
		}
		_, err = q.CancelAssetTrainingRun(ctx, db.CancelAssetTrainingRunParams{WorkspaceID: ws, ID: id, CancelReason: "user_requested"})
		return err
	})
}

func (s *AssetTrainingService) ReconcileProcessRunSoon(ctx context.Context, ws, id, actor pgtype.UUID) error {
	return s.transaction(ctx, ws, actor, func(q *db.Queries, member db.Member) error {
		run, err := q.LockAssetTrainingRun(ctx, db.LockAssetTrainingRunParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return err
		}
		if !run.ProcessID.Valid {
			return pgx.ErrNoRows
		}
		if run.ActorID != actor && member.Role != "admin" && member.Role != "owner" {
			return ErrAssetConflict
		}
		if _, err = q.ReconcileProcessTrainingRunSoon(ctx, db.ReconcileProcessTrainingRunSoonParams{WorkspaceID: ws, ID: id}); errors.Is(err, pgx.ErrNoRows) {
			return ErrAssetConflict
		}
		return err
	})
}
func (s *AssetTrainingService) currentTrainingInputs(ctx context.Context, q *db.Queries, run db.AssetTrainingRun) ([]TrainingInput, error) {
	var inputs []TrainingInput
	if json.Unmarshal(run.Inputs, &inputs) != nil || len(inputs) == 0 || len(inputs) > 3 {
		return nil, ErrAssetInvalid
	}
	if run.ProcessID.Valid {
		var fixed ProcessTrainingRunContext
		if json.Unmarshal(run.ProcessContext, &fixed) != nil {
			return nil, ErrAssetConflict
		}
		if err := s.verifyProcessTrainingRun(ctx, q, run, fixed); err != nil {
			return nil, err
		}
	}
	for _, in := range inputs {
		current, err := s.captureInput(ctx, q, run.WorkspaceID, TrainingReference{in.VersionID, in.ManifestDigest}, in.Role, in.ApprovalID != "")
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(trainingJSON(in), trainingJSON(current)) {
			return nil, ErrAssetConflict
		}
	}
	return inputs, nil
}
func (s *AssetTrainingService) List(ctx context.Context, ws, version pgtype.UUID, cursor string, limit int32) (AssetPage[TrainingRun], error) {
	out := AssetPage[TrainingRun]{Items: []TrainingRun{}}
	if limit < 1 || limit > 100 {
		return out, ErrAssetInvalid
	}
	scope := assetScope(ws, "training", version)
	c, err := readAssetCursor(cursor, scope)
	if err != nil {
		return out, err
	}
	before, err := optionalAssetUUID(c.ID)
	if err != nil {
		return out, err
	}
	rows, err := s.Queries.ListAssetTrainingRuns(ctx, db.ListAssetTrainingRunsParams{WorkspaceID: ws, VersionID: version, BeforeID: before, PageLimit: limit + 1})
	if err != nil {
		return out, err
	}
	return trainingRunPage(rows, scope, limit), nil
}

func trainingRunPage(rows []db.AssetTrainingRun, scope string, limit int32) AssetPage[TrainingRun] {
	out := AssetPage[TrainingRun]{Items: []TrainingRun{}}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		out.NextCursor = writeAssetCursor(assetCursor{Scope: scope, ID: last.ID.String(), Time: last.CreatedAt.Time})
	}
	for _, row := range rows {
		out.Items = append(out.Items, TrainingRunDTO(row))
	}
	return out
}
