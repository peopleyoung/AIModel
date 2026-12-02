package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type TrainingAcceptedModel struct {
	AssetID        string           `json:"asset_id"`
	ModelVersionID string           `json:"model_version_id"`
	ManifestDigest string           `json:"manifest_digest"`
	Files          []AssetFileInput `json:"files"`
}

type TrainingAcceptanceEvidence struct {
	TrainingAcceptedModel
	Evaluation         TrainingEvaluationEvidence `json:"evaluation"`
	Objective          TrainingObjective          `json:"objective"`
	ObjectiveDigest    string                     `json:"objective_digest"`
	DatasetDigest      string                     `json:"dataset_digest"`
	Run                ProcessTrainingRunContext  `json:"run"`
	TrainingRunID      string                     `json:"training_run_id"`
	TrainingSpecDigest string                     `json:"training_spec_digest"`
}

type TrainingAcceptanceReview struct {
	ID                 string                     `json:"id"`
	ContentDigest      string                     `json:"content_digest"`
	State              string                     `json:"state"`
	Evidence           TrainingAcceptanceEvidence `json:"evidence"`
	WaitingForReviewer bool                       `json:"waiting_for_reviewer"`
	CanDecide          bool                       `json:"can_decide"`
	CanApprove         bool                       `json:"can_approve"`
	Events             []StageReviewEvent         `json:"events"`
}

type TrainingTestBasis struct {
	AssetID  string            `json:"asset_id"`
	Dataset  TrainingReference `json:"dataset"`
	Split    string            `json:"split"`
	Protocol string            `json:"protocol"`
}

type TrainingRunAcceptance struct {
	WorkspaceID         string                       `json:"workspace_id"`
	ProcessID           string                       `json:"process_id"`
	RunID               string                       `json:"run_id"`
	State               string                       `json:"state"`
	BlockedReason       string                       `json:"blocked_reason"`
	Model               *TrainingAcceptedModel       `json:"model"`
	TestBasis           *TrainingTestBasis           `json:"test_basis"`
	Accepted            *TrainingAcceptanceEvidence  `json:"accepted"`
	Evaluations         []TrainingEvaluationEvidence `json:"evaluations"`
	Reviews             []TrainingAcceptanceReview   `json:"reviews"`
	CanProposeIteration bool                         `json:"can_propose_iteration"`
	CanRecord           bool                         `json:"can_record"`
	CanRequest          bool                         `json:"can_request"`
}

type TrainingAcceptanceRequest struct {
	EvaluationID   string `json:"evaluation_id"`
	EvidenceDigest string `json:"evidence_digest"`
	ClientToken    string `json:"client_token"`
}

type trainingAcceptanceTarget struct {
	run     db.AssetTrainingRun
	basis   trainingEvaluationBasis
	model   *TrainingAcceptedModel
	canEdit bool
}

func trainingCandidateModel(ctx context.Context, q *db.Queries, run db.AssetTrainingRun) (*TrainingAcceptedModel, error) {
	asset, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: run.WorkspaceID, ID: run.OutputAssetID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if asset.Kind != "model" || asset.ArchivedAt.Valid {
		return nil, nil
	}
	key := db.GetAssetVersionParams{WorkspaceID: run.WorkspaceID, AssetID: asset.ID, ID: run.OutputVersionID}
	v, err := q.GetAssetVersion(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v.VerificationStatus != "verified" || !v.ManifestDigest.Valid {
		return nil, nil
	}
	var declaration AssetVersionInput
	var metadata AssetMetadata
	if json.Unmarshal(run.OutputDeclaration, &declaration) != nil || json.Unmarshal(v.Metadata, &metadata) != nil {
		return nil, ErrOntologyExtractionConflict
	}
	if extractionDigest(metadata) != extractionDigest(declaration.Metadata) {
		return nil, nil
	}
	files, err := q.ListAssetFiles(ctx, db.ListAssetFilesParams{
		WorkspaceID: key.WorkspaceID, AssetID: key.AssetID, VersionID: key.ID, PageLimit: 1001,
	})
	if err != nil {
		return nil, err
	}
	if len(files) != len(declaration.Files) {
		return nil, nil
	}
	declared := make(map[string]AssetFileInput, len(declaration.Files))
	for _, file := range declaration.Files {
		declared[file.RelativePath] = file
	}
	for _, file := range files {
		want, present := declared[file.RelativePath]
		if !present || want.Role != file.Role || want.SHA256 != file.Sha256.String || want.SizeBytes == nil ||
			!file.SizeBytes.Valid || *want.SizeBytes != file.SizeBytes.Int64 || want.ContentType != file.ContentType {
			return nil, nil
		}
	}
	receipts, err := q.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{
		WorkspaceID: key.WorkspaceID, AssetID: key.AssetID, VersionID: key.ID,
	})
	if err != nil {
		return nil, err
	}
	digest, verified, err := assetManifest("model", v.Metadata, files, receipts)
	if err != nil || !verified || digest != v.ManifestDigest.String {
		return nil, err
	}
	return &TrainingAcceptedModel{asset.ID.String(), v.ID.String(), digest, declaration.Files}, nil
}

func (s *TrainingDatasetService) acceptanceTarget(ctx context.Context, q *db.Queries, ws, process, runID, actor pgtype.UUID) (trainingAcceptanceTarget, error) {
	var out trainingAcceptanceTarget
	run, err := q.GetAssetTrainingRun(ctx, db.GetAssetTrainingRunParams{WorkspaceID: ws, ID: runID})
	if err != nil {
		return out, err
	}
	if !run.ProcessID.Valid || run.ProcessID != process {
		return out, pgx.ErrNoRows
	}
	out.run = run
	if run.State != "succeeded" {
		return out, nil
	}
	out.basis, err = s.evaluationBasis(ctx, q, run, actor)
	if err != nil {
		return out, err
	}
	out.model, err = trainingCandidateModel(ctx, q, run)
	if err != nil {
		return out, err
	}
	revision, err := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return out, err
	}
	current, err := trainingRevision(revision)
	if err != nil {
		return out, err
	}
	out.canEdit, err = s.Processes.canEdit(ctx, q, ws, actor, current)
	if err != nil || out.canEdit {
		return out, err
	}
	policy, err := s.Processes.reviews().policy(ctx, q, ws, "G4")
	out.canEdit = slices.Contains(policy.EligibleIDs, actor.String())
	return out, err
}

func (t trainingAcceptanceTarget) blockedReason() string {
	switch {
	case t.run.State != "succeeded":
		return "training_not_succeeded"
	case t.model == nil:
		return "model_unavailable"
	case t.basis.test == nil:
		return "test_split_unavailable"
	case !t.basis.authorized:
		return "inputs_changed"
	}
	return ""
}

func (t trainingAcceptanceTarget) evidence(e TrainingEvaluationEvidence) TrainingAcceptanceEvidence {
	return TrainingAcceptanceEvidence{
		TrainingAcceptedModel: *t.model, Evaluation: e, Objective: t.basis.objective.Objective,
		ObjectiveDigest: t.basis.objective.ContentDigest, DatasetDigest: t.basis.dataset.ContentDigest,
		Run: t.basis.pin, TrainingRunID: t.run.ID.String(), TrainingSpecDigest: t.run.SpecDigest,
	}
}

func (t trainingAcceptanceTarget) matches(e TrainingEvaluationEvidence) bool {
	return t.model != nil && e.RunID == t.run.ID.String() && e.ModelVersionID == t.model.ModelVersionID &&
		e.ModelManifest == t.model.ManifestDigest
}

func (t trainingAcceptanceTarget) current(e TrainingAcceptanceEvidence, digest string) bool {
	return t.blockedReason() == "" && t.matches(e.Evaluation) && extractionDigest(t.evidence(e.Evaluation)) == digest
}

func (s *TrainingDatasetService) acceptanceReview(ctx context.Context, q *db.Queries, row db.StageReview, target trainingAcceptanceTarget, actor pgtype.UUID) (TrainingAcceptanceReview, error) {
	out := TrainingAcceptanceReview{ID: row.ID.String(), ContentDigest: row.ContentDigest, Events: []StageReviewEvent{}}
	if json.Unmarshal(row.Document, &out.Evidence) != nil || extractionDigest(out.Evidence) != row.ContentDigest ||
		out.Evidence.TrainingRunID != row.SubjectID.String() {
		return out, ErrOntologyExtractionConflict
	}
	current := target.current(out.Evidence, row.ContentDigest)
	events, policy, err := s.Processes.reviews().refresh(ctx, q, row, current, actor)
	if err != nil {
		return out, err
	}
	last := events[len(events)-1]
	if !current && last.State == "approved" {
		last, err = appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", "invalidated", "The candidate or its fixed acceptance basis is no longer available.")
		if err != nil {
			return out, err
		}
		events = append(events, last)
	}
	out.State = last.State
	out.WaitingForReviewer = len(policy.EligibleIDs) == 0
	out.CanDecide = current && slices.Contains(policy.EligibleIDs, actor.String()) && (last.State == "pending" || last.State == "approved")
	out.CanApprove = out.CanDecide && last.State == "pending" && out.Evidence.Evaluation.Status == "completed" && target.basis.eligible(out.Evidence.Evaluation)
	for _, event := range events {
		out.Events = append(out.Events, stageEvent(event))
	}
	return out, nil
}

func (s *TrainingDatasetService) acceptanceReviews(ctx context.Context, q *db.Queries, target trainingAcceptanceTarget, actor pgtype.UUID) ([]TrainingAcceptanceReview, error) {
	rows, err := q.ListTrainingAcceptanceReviews(ctx, db.ListTrainingAcceptanceReviewsParams{
		WorkspaceID: target.run.WorkspaceID, SubjectID: target.run.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]TrainingAcceptanceReview, 0, len(rows))
	for _, row := range rows {
		review, err := s.acceptanceReview(ctx, q, row, target, actor)
		if err != nil {
			return nil, err
		}
		out = append(out, review)
	}
	return out, nil
}

func (s *TrainingDatasetService) TrainingRunAcceptance(ctx context.Context, ws, process, run, actor pgtype.UUID) (TrainingRunAcceptance, error) {
	out := TrainingRunAcceptance{
		WorkspaceID: ws.String(), ProcessID: process.String(), RunID: run.String(),
		State: "waiting", Evaluations: []TrainingEvaluationEvidence{}, Reviews: []TrainingAcceptanceReview{},
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return out, err
	}
	out.Model, out.BlockedReason = target.model, target.blockedReason()
	if test := target.basis.test; test != nil {
		out.TestBasis = &TrainingTestBasis{
			AssetID: test.AssetID, Dataset: TrainingReference{test.VersionID, test.ManifestDigest},
			Split: target.basis.split, Protocol: target.basis.objective.Objective.EvaluationProtocol,
		}
	}
	out.CanRecord = out.BlockedReason == "" && target.canEdit
	if out.Model != nil {
		report, err := executorTrainingEvaluation(ctx, q, target.run, *out.Model, target.basis)
		if err != nil {
			return out, err
		}
		if report != nil {
			out.Evaluations = append(out.Evaluations, *report)
		}
	}
	rows, err := q.ListTrainingEvaluationEvidence(ctx, db.ListTrainingEvaluationEvidenceParams{WorkspaceID: ws, RunID: run})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		report, err := decodeTrainingEvaluation(row)
		if err != nil {
			return out, err
		}
		out.Evaluations = append(out.Evaluations, report)
	}
	out.Reviews, err = s.acceptanceReviews(ctx, q, target, actor)
	if err != nil {
		return out, err
	}
	out.CanRequest = out.CanRecord && slices.ContainsFunc(out.Evaluations, target.matches)
	if out.BlockedReason == "" {
		out.State = "missing_evidence"
		if len(out.Evaluations) > 0 {
			out.State = "ready"
		}
	}
	if len(out.Reviews) > 0 {
		latest := out.Reviews[0]
		out.State = latest.State
		out.CanRequest = out.CanRequest && latest.State != "pending" && latest.State != "approved"
		if latest.State == "returned" && out.BlockedReason == "" {
			p, err := s.Processes.view(ctx, q, ws, process, actor)
			if err != nil {
				return out, err
			}
			policy, err := s.Processes.reviews().policy(ctx, q, ws, "G4")
			if err != nil {
				return out, err
			}
			event := latest.Events[len(latest.Events)-1]
			if event.Origin == "human" && slices.Contains(policy.EligibleIDs, event.ActorID) {
				out.CanProposeIteration, err = s.canProposeIteration(ctx, q, ws, actor, p)
			}
			if err != nil {
				return out, err
			}
		}
		if latest.State == "approved" {
			out.Accepted = &latest.Evidence
		}
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) RecordTrainingEvaluation(ctx context.Context, ws, process, run, actor pgtype.UUID, in TrainingEvaluationInput) (TrainingEvaluationEvidence, error) {
	var out TrainingEvaluationEvidence
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || op == run || !evaluationInputValid(in) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return out, err
	}
	if target.run.State == "succeeded" && !target.canEdit {
		return out, ErrStageReviewForbidden
	}
	if target.blockedReason() != "" {
		return out, ErrOntologyExtractionConflict
	}
	digest := extractionDigest(in)
	prior, err := q.GetTrainingEvaluationEvidence(ctx, db.GetTrainingEvaluationEvidenceParams{WorkspaceID: ws, ID: op})
	if err == nil {
		if prior.RunID != run || prior.RecordedBy != actor || prior.RequestDigest != digest {
			return out, ErrOntologyExtractionConflict
		}
		out, err = decodeTrainingEvaluation(prior)
		if err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	test := target.basis.test
	seen := make(map[string]bool, len(in.Errors))
	for _, example := range in.Errors {
		if seen[example.Path] || !boundedEvaluationText(example.Analysis, 2000) || !slices.ContainsFunc(test.Manifest.Samples,
			func(sample DatasetSample) bool {
				return sample.Path == example.Path && sample.Split == target.basis.split
			}) {
			return out, ErrOntologyExtractionInvalid
		}
		seen[example.Path] = true
	}
	if in.Metrics == nil {
		in.Metrics = map[string]float64{}
	}
	out = finishTrainingEvaluation(TrainingEvaluationEvidence{
		ID: op.String(), RunID: run.String(), ModelVersionID: target.model.ModelVersionID, ModelManifest: target.model.ManifestDigest,
		TrainingEvaluationContext: TrainingEvaluationContext{
			Dataset: TrainingReference{test.VersionID, test.ManifestDigest}, Split: target.basis.split,
			Protocol: in.Protocol, CodeSHA256: in.CodeSHA256, EnvironmentSHA256: in.EnvironmentSHA256, Device: strings.TrimSpace(in.Device),
		},
		Status: in.Status, Source: "independent_verification", RecordedBy: actor.String(), RecordedAt: time.Now().UTC(),
		Metrics: in.Metrics, Reference: in.Reference, Limitations: in.Limitations, Errors: append([]TrainingErrorExample{}, in.Errors...),
	})
	if err = q.SaveTrainingEvaluationEvidence(ctx, db.SaveTrainingEvaluationEvidenceParams{
		WorkspaceID: ws, RunID: run, ID: op, RequestDigest: digest, RecordedBy: actor, Document: trainingJSON(out),
	}); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) RequestTrainingAcceptance(ctx context.Context, ws, process, run, actor pgtype.UUID, in TrainingAcceptanceRequest) (TrainingAcceptanceReview, error) {
	var out TrainingAcceptanceReview
	op, err := util.ParseUUID(in.ClientToken)
	evaluationID, evaluationErr := util.ParseUUID(in.EvaluationID)
	if err != nil || evaluationErr != nil || !assetSHA.MatchString(in.EvidenceDigest) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return out, err
	}
	if target.blockedReason() != "" {
		return out, ErrOntologyExtractionConflict
	}
	if !target.canEdit {
		return out, ErrStageReviewForbidden
	}
	var report TrainingEvaluationEvidence
	if evaluationID == run {
		executor, err := executorTrainingEvaluation(ctx, q, target.run, *target.model, target.basis)
		if err != nil {
			return out, err
		}
		if executor == nil {
			return out, pgx.ErrNoRows
		}
		report = *executor
	} else {
		row, err := q.GetTrainingEvaluationEvidence(ctx, db.GetTrainingEvaluationEvidenceParams{WorkspaceID: ws, ID: evaluationID})
		if err != nil {
			return out, err
		}
		report, err = decodeTrainingEvaluation(row)
		if err != nil {
			return out, err
		}
	}
	if !target.matches(report) || report.Digest != in.EvidenceDigest {
		return out, ErrOntologyExtractionConflict
	}
	evidence := target.evidence(report)
	digest := extractionDigest(evidence)
	row, err := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if row.SubjectType != "training_candidate" || row.SubjectID != run || row.ContentDigest != digest || row.RequestedBy != actor {
			return out, ErrOntologyExtractionConflict
		}
	} else {
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
		reviews, err := s.acceptanceReviews(ctx, q, target, actor)
		if err != nil {
			return out, err
		}
		if len(reviews) > 0 && (reviews[0].State == "approved" || reviews[0].State == "pending") {
			return out, ErrOntologyExtractionConflict
		}
		policy, err := s.Processes.reviews().policy(ctx, q, ws, "G4")
		if err != nil {
			return out, err
		}
		row, err = q.CreateTrainingAcceptanceReview(ctx, db.CreateTrainingAcceptanceReviewParams{
			WorkspaceID: ws, ID: newReviewUUID(), OperationID: op, SubjectID: run,
			ContentDigest: digest, OntologyVersion: target.basis.pin.OntologyDigest,
			ConnectorVersions: trainingJSON([]string{target.basis.pin.ConnectorVersion}),
			Scope:             trainingJSON(map[string]string{"process_id": process.String(), "model_version_id": target.model.ModelVersionID}),
			PolicyRevision:    policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true},
			Document: trainingJSON(evidence),
		})
		if err != nil {
			return out, err
		}
		if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested G4 review of the fixed candidate and evaluation."); err != nil {
			return out, err
		}
	}
	out, err = s.acceptanceReview(ctx, q, row, target, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) DecideTrainingAcceptance(ctx context.Context, ws, process, run, review, actor pgtype.UUID, in StageReviewDecision) (TrainingAcceptanceReview, error) {
	var out TrainingAcceptanceReview
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return out, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: review})
	if err != nil {
		return out, err
	}
	if row.Checkpoint != "G4" || row.SubjectType != "training_candidate" || row.SubjectID != run {
		return out, pgx.ErrNoRows
	}
	out, err = s.acceptanceReview(ctx, q, row, target, actor)
	if err != nil {
		return out, err
	}
	current := target.current(out.Evidence, row.ContentDigest)
	if in.Action == "approve" && (out.Evidence.Evaluation.Status != "completed" || !target.basis.eligible(out.Evidence.Evaluation)) {
		return out, ErrOntologyExtractionConflict
	}
	if _, err = s.Processes.reviews().decide(ctx, q, row, actor, in, current); err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return out, commitErr
			}
		}
		return out, err
	}
	out, err = s.acceptanceReview(ctx, q, row, target, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
