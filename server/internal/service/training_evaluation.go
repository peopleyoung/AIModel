package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type TrainingErrorExample struct {
	Path     string `json:"path"`
	Analysis string `json:"analysis"`
}

type TrainingEvaluationInput struct {
	ClientToken       string                 `json:"client_token"`
	Status            string                 `json:"status"`
	Protocol          string                 `json:"protocol"`
	CodeSHA256        string                 `json:"code_sha256"`
	EnvironmentSHA256 string                 `json:"environment_sha256"`
	Device            string                 `json:"device"`
	Metrics           map[string]float64     `json:"metrics"`
	Reference         string                 `json:"reference"`
	Limitations       string                 `json:"limitations"`
	Errors            []TrainingErrorExample `json:"errors"`
}

type TrainingEvaluationContext struct {
	Dataset           TrainingReference `json:"dataset"`
	Split             string            `json:"split"`
	Protocol          string            `json:"protocol"`
	CodeSHA256        string            `json:"code_sha256"`
	EnvironmentSHA256 string            `json:"environment_sha256"`
	Device            string            `json:"device"`
}

type TrainingEvaluationEvidence struct {
	ID             string `json:"id"`
	RunID          string `json:"run_id"`
	ModelVersionID string `json:"model_version_id"`
	ModelManifest  string `json:"model_manifest"`
	TrainingEvaluationContext
	Status           string                 `json:"status"`
	Source           string                 `json:"source"`
	RecordedBy       string                 `json:"recorded_by"`
	RecordedAt       time.Time              `json:"recorded_at"`
	Metrics          map[string]float64     `json:"metrics"`
	Reference        string                 `json:"reference"`
	Limitations      string                 `json:"limitations"`
	Errors           []TrainingErrorExample `json:"errors"`
	ComparisonDigest string                 `json:"comparison_digest"`
	Digest           string                 `json:"digest"`
}

func finishTrainingEvaluation(e TrainingEvaluationEvidence) TrainingEvaluationEvidence {
	e.ComparisonDigest = ""
	if e.Status == "completed" {
		keys := make([]string, 0, len(e.Metrics))
		for key := range e.Metrics {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		e.ComparisonDigest = extractionDigest(struct {
			Context TrainingEvaluationContext
			Metrics []string
		}{e.TrainingEvaluationContext, keys})
	}
	e.Digest = ""
	e.Digest = extractionDigest(e)
	return e
}

func validTrainingMetricSet(metrics map[string]float64) bool {
	if len(metrics) == 0 || len(metrics) > 30 {
		return false
	}
	for name, value := range metrics {
		if !boundedEvaluationText(name, 100) || strings.IndexFunc(name, unicode.IsControl) >= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}

func boundedEvaluationText(text string, limit int) bool {
	return len(text) <= limit && strings.TrimSpace(text) != ""
}

func evaluationInputValid(in TrainingEvaluationInput) bool {
	if !assetSHA.MatchString(in.CodeSHA256) || !assetSHA.MatchString(in.EnvironmentSHA256) ||
		!boundedEvaluationText(in.Protocol, 8000) || !boundedEvaluationText(in.Device, 2000) || !boundedEvaluationText(in.Reference, 2000) ||
		!boundedEvaluationText(in.Limitations, 4000) || len(in.Errors) > 30 {
		return false
	}
	switch in.Status {
	case "completed":
		return validTrainingMetricSet(in.Metrics)
	case "failed":
		return len(in.Metrics) == 0
	default:
		return false
	}
}

type trainingEvaluationBasis struct {
	objective  TrainingProcessRevision
	dataset    TrainingDatasetRevision
	test       *DatasetInventory
	split      string
	pin        ProcessTrainingRunContext
	spec       TrainingSpec
	authorized bool
}

func (s *TrainingDatasetService) evaluationBasis(ctx context.Context, q *db.Queries, run db.AssetTrainingRun, actor pgtype.UUID) (trainingEvaluationBasis, error) {
	var basis trainingEvaluationBasis
	if json.Unmarshal(run.ProcessContext, &basis.pin) != nil || basis.pin.ProcessID != run.ProcessID.String() ||
		basis.pin.PlanDigest != run.PlanDigest.String || json.Unmarshal(run.Spec, &basis.spec) != nil ||
		!assetSHA.MatchString(run.SpecDigest) {
		return basis, ErrOntologyExtractionConflict
	}
	pinned := trainingexec.Descriptor{ID: run.RunnerID, CodeSHA256: basis.spec.CodeSHA256, EnvironmentSHA256: basis.spec.EnvironmentSHA256}
	if normalizeTrainingSpec(&basis.spec, pinned) != nil || trainingHash(trainingJSON(basis.spec)) != run.SpecDigest {
		return basis, ErrOntologyExtractionConflict
	}
	approvalID, err := util.ParseUUID(basis.pin.InputApprovalID)
	if err != nil {
		return basis, ErrOntologyExtractionConflict
	}
	approval, err := q.GetTrainingInputApprovalByID(ctx, db.GetTrainingInputApprovalByIDParams{
		WorkspaceID: run.WorkspaceID, ProcessID: run.ProcessID, ID: approvalID,
	})
	if err != nil {
		return basis, err
	}
	inputs, err := trainingAuthorizationDecision(approval)
	if err != nil || inputs.Digest != basis.pin.InputScopeDigest || inputs.ActorID != basis.pin.InputApproverID ||
		inputs.Scope.OntologyDigest != basis.pin.OntologyDigest || !planInputsMatch(basis.spec, &inputs.Scope) {
		return basis, ErrOntologyExtractionConflict
	}
	dataset, err := q.GetTrainingDatasetRevisionByDigest(ctx, db.GetTrainingDatasetRevisionByDigestParams{
		WorkspaceID: run.WorkspaceID, ProcessID: run.ProcessID, ContentDigest: inputs.Scope.DatasetDigest,
	})
	if err != nil {
		return basis, err
	}
	basis.dataset, err = datasetRevision(dataset)
	if err != nil {
		return basis, err
	}
	objective, err := q.GetTrainingObjectiveByDigest(ctx, db.GetTrainingObjectiveByDigestParams{
		WorkspaceID: run.WorkspaceID, ProcessID: run.ProcessID, ContentDigest: basis.dataset.ObjectiveDigest,
	})
	if err != nil {
		return basis, err
	}
	basis.objective, err = trainingRevision(objective)
	if err != nil || basis.objective.OntologyDigest != basis.pin.OntologyDigest {
		return basis, ErrOntologyExtractionConflict
	}
	role, ref := "dataset", basis.spec.Dataset
	basis.split = "test"
	if basis.spec.Evaluation != nil {
		role, ref = "evaluation", *basis.spec.Evaluation
		basis.split = basis.spec.EvaluationSplit
	}
	for _, input := range basis.dataset.Inputs {
		if input.Role == role && input.VersionID == ref.VersionID && input.ManifestDigest == ref.ManifestDigest &&
			input.Manifest != nil && basis.split != "train" &&
			slices.ContainsFunc(input.Manifest.Samples, func(sample DatasetSample) bool { return sample.Split == basis.split }) {
			basis.test = &input
			break
		}
	}
	auth, err := s.trainingAuthorization(ctx, q, run.WorkspaceID, run.ProcessID, actor)
	if err != nil {
		return basis, err
	}
	basis.authorized = auth.State == "authorized" && auth.G2State == "frozen" && auth.Approval != nil &&
		auth.Approval.ID == basis.pin.InputApprovalID && auth.ScopeDigest == basis.pin.InputScopeDigest
	return basis, nil
}

func (b trainingEvaluationBasis) eligible(e TrainingEvaluationEvidence) bool {
	return b.test != nil && e.Dataset == (TrainingReference{b.test.VersionID, b.test.ManifestDigest}) &&
		e.Split == b.split && e.Protocol == b.objective.Objective.EvaluationProtocol
}

func executorTrainingEvaluation(ctx context.Context, q *db.Queries, run db.AssetTrainingRun, model TrainingAcceptedModel, basis trainingEvaluationBasis) (*TrainingEvaluationEvidence, error) {
	row, err := q.GetExecutorTrainingEvaluation(ctx, db.GetExecutorTrainingEvaluationParams{WorkspaceID: run.WorkspaceID, TrainingRunID: run.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runResult trainingexec.Response
	if json.Unmarshal(run.Result, &runResult) != nil || runResult.Evaluation == nil || runResult.State != "succeeded" || runResult.JobID != run.JobID {
		return nil, ErrOntologyExtractionConflict
	}
	e := TrainingEvaluationEvidence{
		ID: row.ID.String(), RunID: run.ID.String(), ModelVersionID: row.ModelVersionID.String(), ModelManifest: model.ManifestDigest,
		TrainingEvaluationContext: TrainingEvaluationContext{
			Dataset: TrainingReference{row.DatasetVersionID.String(), row.DatasetManifest},
			Split:   row.Split, Protocol: row.Protocol, CodeSHA256: row.CodeSha256, EnvironmentSHA256: row.EnvironmentSha256, Device: row.Device,
		},
		Status: "completed", Source: "executor_reported", RecordedAt: row.CreatedAt.Time.UTC(), Reference: run.JobID, Errors: []TrainingErrorExample{},
	}
	if row.ID != run.ID || row.Source != e.Source || e.ModelVersionID != run.OutputVersionID.String() ||
		basis.spec.Evaluation == nil || e.Dataset != *basis.spec.Evaluation ||
		e.Split != basis.spec.EvaluationSplit || e.Protocol != basis.spec.EvaluationProtocol ||
		e.CodeSHA256 != basis.spec.EvaluationCodeSHA256 || e.EnvironmentSHA256 != basis.spec.EnvironmentSHA256 ||
		!boundedEvaluationText(e.Device, 2000) || json.Unmarshal(row.Metrics, &e.Metrics) != nil || !validTrainingMetricSet(e.Metrics) ||
		e.Device != runResult.Evaluation.Device || !maps.Equal(e.Metrics, runResult.Evaluation.Metrics) || row.ContextDigest != trainingHash(trainingJSON([]any{basis.spec.Evaluation, e.Split, e.Protocol, e.CodeSHA256, e.EnvironmentSHA256, e.Device})) {
		return nil, ErrOntologyExtractionConflict
	}
	e = finishTrainingEvaluation(e)
	return &e, nil
}

func decodeTrainingEvaluation(row db.TrainingEvaluationEvidence) (TrainingEvaluationEvidence, error) {
	var e TrainingEvaluationEvidence
	if json.Unmarshal(row.Document, &e) != nil || e.RunID != row.RunID.String() || e.ID != row.ID.String() ||
		e.Source != "independent_verification" || e.RecordedBy != row.RecordedBy.String() ||
		e.Digest != finishTrainingEvaluation(e).Digest {
		return e, ErrOntologyExtractionConflict
	}
	return e, nil
}
