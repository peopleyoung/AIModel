package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TrainingReleaseTargets resolves a workspace-scoped release against trusted
// server configuration. It must only expose public identities and readiness.
type TrainingReleaseTargets interface {
	Resolve(context.Context, pgtype.UUID, TrainingReleaseSpec) (TrainingReleaseTarget, bool)
}

type TrainingReleaseTarget struct {
	Environment                 string `json:"environment"`
	Service                     string `json:"service"`
	ConnectorVersion            string `json:"connector_version"`
	PolicyDigest                string `json:"policy_digest"`
	ValidationCriteria          string `json:"validation_criteria"`
	RollbackModelManifest       string `json:"rollback_model_manifest"`
	RollbackProgramDigest       string `json:"rollback_program_digest"`
	RollbackConfigurationDigest string `json:"rollback_configuration_digest"`
	CredentialsReady            bool   `json:"credentials_ready"`
	MonitoringReady             bool   `json:"monitoring_ready"`
	RollbackReady               bool   `json:"rollback_ready"`
}

type TrainingReleaseSpec struct {
	Target              string `json:"target"`
	ProgramDigest       string `json:"program_digest"`
	ConfigurationDigest string `json:"configuration_digest"`
	Batches             []int  `json:"batches"`
	ValidationPolicy    string `json:"validation_policy"`
	RollbackDeployment  string `json:"rollback_deployment"`
	Impact              string `json:"impact"`
	RollbackPlan        string `json:"rollback_plan"`
}

type TrainingReleaseInput struct {
	ExpectedRevision   int32               `json:"expected_revision"`
	ClientToken        string              `json:"client_token"`
	RunID              string              `json:"run_id"`
	AcceptanceReviewID string              `json:"acceptance_review_id"`
	Spec               TrainingReleaseSpec `json:"spec"`
	Reason             string              `json:"reason"`
}

type TrainingReleaseBasis struct {
	RunID              string                 `json:"run_id"`
	AcceptanceReviewID string                 `json:"acceptance_review_id"`
	AcceptanceDigest   string                 `json:"acceptance_digest"`
	ModelAssetID       string                 `json:"model_asset_id"`
	ModelVersionID     string                 `json:"model_version_id"`
	ModelManifest      string                 `json:"model_manifest"`
	OntologyVersion    int32                  `json:"ontology_version"`
	OntologyDigest     string                 `json:"ontology_digest"`
	ObjectiveDigest    string                 `json:"objective_digest"`
	Spec               TrainingReleaseSpec    `json:"spec"`
	Target             *TrainingReleaseTarget `json:"target"`
}

type TrainingReleaseRevision struct {
	TrainingReleaseBasis
	WorkspaceID   string `json:"workspace_id"`
	ProcessID     string `json:"process_id"`
	ID            string `json:"id"`
	Revision      int32  `json:"revision"`
	ContentDigest string `json:"content_digest"`
	ChangedBy     string `json:"changed_by"`
	CreatedAt     string `json:"created_at"`
	Reason        string `json:"reason"`
}

type TrainingReleaseReview struct {
	ID        string                  `json:"id"`
	State     string                  `json:"state"`
	CanDecide bool                    `json:"can_decide"`
	ExpiresAt string                  `json:"expires_at"`
	Evidence  TrainingReleaseRevision `json:"evidence"`
	Events    []StageReviewEvent      `json:"events"`
}

type TrainingRelease struct {
	WorkspaceID   string                   `json:"workspace_id"`
	ProcessID     string                   `json:"process_id"`
	Previous      *TrainingReleaseRevision `json:"previous"`
	Current       *TrainingReleaseRevision `json:"current"`
	Reviews       []TrainingReleaseReview  `json:"reviews"`
	State         string                   `json:"state"`
	BlockedReason string                   `json:"blocked_reason"`
	CanEdit       bool                     `json:"can_edit"`
	CanRequest    bool                     `json:"can_request"`
}

type TrainingReleaseService struct {
	Datasets *TrainingDatasetService
	Targets  TrainingReleaseTargets
}

var releaseReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$`)

func validTrainingReleaseSpec(v TrainingReleaseSpec) bool {
	if !releaseReference.MatchString(v.Target) || !releaseReference.MatchString(v.ValidationPolicy) ||
		!releaseReference.MatchString(v.RollbackDeployment) || !assetSHA.MatchString(v.ProgramDigest) ||
		!assetSHA.MatchString(v.ConfigurationDigest) || !boundedEvaluationText(v.Impact, 4000) ||
		!boundedEvaluationText(v.RollbackPlan, 4000) || len(v.Batches) == 0 || len(v.Batches) > 20 {
		return false
	}
	last := 0
	for _, coverage := range v.Batches {
		if coverage <= last || coverage > 100 {
			return false
		}
		last = coverage
	}
	return last == 100
}

func (s *TrainingReleaseService) target(ctx context.Context, ws pgtype.UUID, spec TrainingReleaseSpec) *TrainingReleaseTarget {
	if s.Targets == nil {
		return nil
	}
	target, ok := s.Targets.Resolve(ctx, ws, spec)
	if !ok || !releaseReference.MatchString(target.Environment) || !releaseReference.MatchString(target.Service) ||
		!boundedEvaluationText(target.ConnectorVersion, 160) ||
		!assetSHA.MatchString(target.PolicyDigest) {
		return nil
	}
	return &target
}

func (s *TrainingReleaseService) accepted(ctx context.Context, q *db.Queries, ws, process, run, reviewID, actor pgtype.UUID) (TrainingAcceptanceReview, error) {
	var out TrainingAcceptanceReview
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: reviewID})
	if err != nil {
		return out, err
	}
	if row.Checkpoint != "G4" || row.SubjectType != "training_candidate" || row.SubjectID != run ||
		row.Action != "accept_model" || row.TargetState != "model_accepted" {
		return out, pgx.ErrNoRows
	}
	target, err := s.Datasets.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return out, err
	}
	out, err = s.Datasets.acceptanceReview(ctx, q, row, target, actor)
	if err != nil {
		return out, err
	}
	last := out.Events[len(out.Events)-1]
	if out.State != "approved" || last.Origin != "human" {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func releaseRevision(row db.TrainingReleaseRevision) (*TrainingReleaseRevision, error) {
	var v TrainingReleaseRevision
	if json.Unmarshal(row.Document, &v) != nil || v.ContentDigest != extractionDigest(v.TrainingReleaseBasis) ||
		v.ID != row.ID.String() || v.Revision != row.Revision || v.WorkspaceID != row.WorkspaceID.String() ||
		v.ProcessID != row.ProcessID.String() || v.ChangedBy != row.ChangedBy.String() || !validTrainingReleaseSpec(v.Spec) {
		return nil, ErrOntologyExtractionConflict
	}
	return &v, nil
}

func (s *TrainingReleaseService) process(ctx context.Context, q *db.Queries, ws, process pgtype.UUID) (TrainingProcessRevision, error) {
	row, err := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return TrainingProcessRevision{}, err
	}
	return trainingRevision(row)
}

func (s *TrainingReleaseService) readiness(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID, p TrainingProcessRevision, plan *TrainingReleaseRevision) (string, error) {
	if plan == nil {
		return "plan_required", nil
	}
	if p.ContentDigest != plan.ObjectiveDigest || p.OntologyDigest != plan.OntologyDigest || p.Version != plan.OntologyVersion {
		return "process_changed", nil
	}
	blocker, err := s.Datasets.Processes.reviewBasisBlocker(ctx, q, ws, actor, p)
	if err != nil {
		return "", err
	}
	if blocker != "" {
		return "process_changed", nil
	}
	run, err := util.ParseUUID(plan.RunID)
	if err != nil {
		return "", err
	}
	g4, err := util.ParseUUID(plan.AcceptanceReviewID)
	if err != nil {
		return "", err
	}
	accepted, err := s.accepted(ctx, q, ws, process, run, g4, actor)
	if errors.Is(err, ErrOntologyExtractionConflict) || errors.Is(err, pgx.ErrNoRows) {
		return "g4_required", nil
	}
	if err != nil {
		return "", err
	}
	if accepted.ContentDigest != plan.AcceptanceDigest || accepted.Evidence.ModelVersionID != plan.ModelVersionID ||
		accepted.Evidence.AssetID != plan.ModelAssetID || accepted.Evidence.ManifestDigest != plan.ModelManifest ||
		accepted.Evidence.ObjectiveDigest != plan.ObjectiveDigest {
		return "g4_required", nil
	}
	current := s.target(ctx, ws, plan.Spec)
	switch {
	case current == nil:
		return "target_unavailable", nil
	case !current.CredentialsReady:
		return "credentials_required", nil
	case !current.MonitoringReady || !boundedEvaluationText(current.ValidationCriteria, 4000):
		return "monitoring_required", nil
	case !current.RollbackReady || !assetSHA.MatchString(current.RollbackModelManifest) ||
		!assetSHA.MatchString(current.RollbackProgramDigest) || !assetSHA.MatchString(current.RollbackConfigurationDigest):
		return "rollback_required", nil
	case plan.Target == nil || *current != *plan.Target:
		return "target_changed", nil
	}
	return "", nil
}

func (s *TrainingReleaseService) Save(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingReleaseInput) (*TrainingReleaseRevision, error) {
	op, opErr := util.ParseUUID(in.ClientToken)
	run, runErr := util.ParseUUID(in.RunID)
	g4, g4Err := util.ParseUUID(in.AcceptanceReviewID)
	if opErr != nil || runErr != nil || g4Err != nil || in.ExpectedRevision < 0 || in.ExpectedRevision == math.MaxInt32 ||
		!validTrainingReleaseSpec(in.Spec) || !boundedEvaluationText(in.Reason, 4000) {
		return nil, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	p, err := s.process(ctx, q, ws, process)
	if err != nil {
		return nil, err
	}
	edit, err := s.Datasets.Processes.canEdit(ctx, q, ws, actor, p)
	if err != nil {
		return nil, err
	}
	if !edit {
		return nil, ErrStageReviewForbidden
	}
	inputDigest := extractionDigest(in)
	retry, err := q.FindTrainingReleaseRevisionOperation(ctx, db.FindTrainingReleaseRevisionOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if retry.ProcessID != process || retry.ChangedBy != actor || retry.InputDigest != inputDigest {
			return nil, ErrOntologyExtractionConflict
		}
		out, err := releaseRevision(retry)
		if err != nil {
			return nil, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	prior, err := q.LatestTrainingReleaseRevision(ctx, db.LatestTrainingReleaseRevisionParams{WorkspaceID: ws, ProcessID: process})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if prior.Revision != in.ExpectedRevision {
		return nil, ErrOntologyExtractionConflict
	}
	accepted, err := s.accepted(ctx, q, ws, process, run, g4, actor)
	if err != nil {
		return nil, err
	}
	if accepted.Evidence.ObjectiveDigest != p.ContentDigest || accepted.Evidence.Run.OntologyDigest != p.OntologyDigest {
		return nil, ErrOntologyExtractionConflict
	}
	basis := TrainingReleaseBasis{
		RunID: run.String(), AcceptanceReviewID: g4.String(), AcceptanceDigest: accepted.ContentDigest,
		ModelAssetID: accepted.Evidence.AssetID, ModelVersionID: accepted.Evidence.ModelVersionID,
		ModelManifest: accepted.Evidence.ManifestDigest, OntologyVersion: p.Version, OntologyDigest: p.OntologyDigest,
		ObjectiveDigest: p.ContentDigest, Spec: in.Spec, Target: s.target(ctx, ws, in.Spec),
	}
	digest := extractionDigest(basis)
	if prior.Revision != 0 {
		previous, err := releaseRevision(prior)
		if err != nil {
			return nil, err
		}
		if previous.ContentDigest == digest {
			return nil, ErrOntologyExtractionConflict
		}
	}
	id := newReviewUUID()
	out := &TrainingReleaseRevision{
		TrainingReleaseBasis: basis, WorkspaceID: ws.String(), ProcessID: process.String(), ID: id.String(), Revision: prior.Revision + 1,
		ContentDigest: digest, ChangedBy: actor.String(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Reason: strings.TrimSpace(in.Reason),
	}
	if err = q.SaveTrainingReleaseRevision(ctx, db.SaveTrainingReleaseRevisionParams{
		WorkspaceID: ws, ProcessID: process, Revision: out.Revision, ID: id, OperationID: op,
		InputDigest: inputDigest, ChangedBy: actor, Document: trainingJSON(out),
	}); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

func (p TrainingReleaseRevision) binding(process pgtype.UUID) StageReviewBinding {
	return StageReviewBinding{
		Checkpoint: "G5", SubjectType: "training_release", SubjectID: process, Action: "deploy_model",
		ContentDigest: p.ContentDigest, OntologyVersion: p.OntologyDigest, ConnectorVersions: []string{p.Target.ConnectorVersion},
		TargetState: "deployment_authorized", Scope: map[string]string{
			"release_id": p.ID, "target": p.Spec.Target, "model_version_id": p.ModelVersionID,
		},
	}
}

func (s *TrainingReleaseService) review(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, current *TrainingReleaseRevision) (TrainingReleaseReview, error) {
	out := TrainingReleaseReview{ID: row.ID.String(), ExpiresAt: row.ExpiresAt.Time.Format(time.RFC3339Nano), Events: []StageReviewEvent{}}
	if json.Unmarshal(row.Document, &out.Evidence) != nil || out.Evidence.ContentDigest != row.ContentDigest ||
		extractionDigest(out.Evidence.TrainingReleaseBasis) != row.ContentDigest || out.Evidence.WorkspaceID != row.WorkspaceID.String() ||
		out.Evidence.ProcessID != row.SubjectID.String() {
		return out, ErrOntologyExtractionConflict
	}
	matches := current != nil && out.Evidence.ID == current.ID && row.ContentDigest == current.ContentDigest
	events, policy, err := s.Datasets.Processes.reviews().refresh(ctx, q, row, matches, actor)
	if err != nil {
		return out, err
	}
	last := events[len(events)-1]
	if !matches && last.State == "approved" {
		last, err = appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", "invalidated", "The release plan or its required evidence changed.")
		if err != nil {
			return out, err
		}
		events = append(events, last)
	}
	out.State = last.State
	out.CanDecide = matches && slices.Contains(policy.EligibleIDs, actor.String()) && (last.State == "pending" || last.State == "approved")
	for _, event := range events {
		out.Events = append(out.Events, stageEvent(event))
	}
	return out, nil
}

func (s *TrainingReleaseService) view(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID) (TrainingRelease, error) {
	out := TrainingRelease{WorkspaceID: ws.String(), ProcessID: process.String(), State: "waiting", Reviews: []TrainingReleaseReview{}}
	p, err := s.process(ctx, q, ws, process)
	if err != nil {
		return out, err
	}
	out.CanEdit, err = s.Datasets.Processes.canEdit(ctx, q, ws, actor, p)
	if err != nil {
		return out, err
	}
	row, err := q.LatestTrainingReleaseRevision(ctx, db.LatestTrainingReleaseRevisionParams{WorkspaceID: ws, ProcessID: process})
	if err == nil {
		out.Current, err = releaseRevision(row)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if out.Current != nil && out.Current.Revision > 1 {
		previous, err := q.GetTrainingReleaseRevision(ctx, db.GetTrainingReleaseRevisionParams{
			WorkspaceID: ws, ProcessID: process, Revision: out.Current.Revision - 1,
		})
		if err != nil {
			return out, err
		}
		out.Previous, err = releaseRevision(previous)
		if err != nil {
			return out, err
		}
	}
	out.BlockedReason, err = s.readiness(ctx, q, ws, process, actor, p, out.Current)
	if err != nil {
		return out, err
	}
	policy, err := s.Datasets.Processes.reviews().policy(ctx, q, ws, "G5")
	if err != nil {
		return out, err
	}
	rows, err := q.ListTrainingReleaseReviews(ctx, db.ListTrainingReleaseReviewsParams{WorkspaceID: ws, SubjectID: process})
	if err != nil {
		return out, err
	}
	var current *TrainingReleaseRevision
	if out.BlockedReason == "" {
		current = out.Current
	}
	for _, row := range rows {
		review, err := s.review(ctx, q, row, actor, current)
		if err != nil {
			return out, err
		}
		if current != nil && review.Evidence.ID == current.ID && out.State == "waiting" {
			out.State = review.State
		}
		out.Reviews = append(out.Reviews, review)
	}
	if out.BlockedReason == "" && out.State != "approved" {
		out.BlockedReason = "g5_required"
		if len(policy.EligibleIDs) == 0 {
			out.BlockedReason = "reviewer_required"
		}
	}
	out.CanRequest = out.CanEdit && current != nil && len(policy.EligibleIDs) > 0 && out.State != "approved" && out.State != "pending"
	return out, nil
}

func (s *TrainingReleaseService) Get(ctx context.Context, ws, process, actor pgtype.UUID) (TrainingRelease, error) {
	tx, q, err := s.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingRelease{}, err
	}
	defer tx.Rollback(ctx)
	out, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingReleaseService) Request(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingProcessReviewInput) (TrainingReleaseReview, error) {
	var out TrainingReleaseReview
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || in.ExpectedRevision <= 0 || !assetSHA.MatchString(in.ContentDigest) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	view, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	if !view.CanEdit {
		return out, ErrStageReviewForbidden
	}
	if view.Current == nil || view.Current.Revision != in.ExpectedRevision || view.Current.ContentDigest != in.ContentDigest {
		return out, ErrOntologyExtractionConflict
	}
	row, err := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if row.Checkpoint != "G5" || row.SubjectType != "training_release" || row.SubjectID != process || row.RequestedBy != actor {
			return out, ErrOntologyExtractionConflict
		}
		for _, review := range view.Reviews {
			if review.ID == row.ID.String() && review.Evidence.ID == view.Current.ID {
				return review, tx.Commit(ctx)
			}
		}
		return out, ErrOntologyExtractionConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if !view.CanRequest {
		return out, ErrOntologyExtractionConflict
	}
	policy, err := s.Datasets.Processes.reviews().policy(ctx, q, ws, "G5")
	if err != nil {
		return out, err
	}
	binding := view.Current.binding(process)
	row, err = q.CreateTrainingReleaseReview(ctx, db.CreateTrainingReleaseReviewParams{
		WorkspaceID: ws, ID: newReviewUUID(), OperationID: op, SubjectID: process, ContentDigest: binding.ContentDigest,
		OntologyVersion: binding.OntologyVersion, ConnectorVersions: trainingJSON(binding.ConnectorVersions), Scope: trainingJSON(binding.Scope),
		PolicyRevision: policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true},
		Document: trainingJSON(view.Current),
	})
	if err != nil {
		return out, err
	}
	if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested G5 review of the fixed deployment plan."); err != nil {
		return out, err
	}
	out, err = s.review(ctx, q, row, actor, view.Current)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingReleaseService) Decide(ctx context.Context, ws, process, reviewID, actor pgtype.UUID, in StageReviewDecision) (TrainingReleaseReview, error) {
	var out TrainingReleaseReview
	tx, q, err := s.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: reviewID})
	if err != nil {
		return out, err
	}
	if row.Checkpoint != "G5" || row.SubjectType != "training_release" || row.SubjectID != process {
		return out, pgx.ErrNoRows
	}
	view, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	var current *TrainingReleaseRevision
	if view.BlockedReason == "" || view.BlockedReason == "g5_required" {
		current = view.Current
	}
	isCurrent := current != nil && len(view.Reviews) > 0 && view.Reviews[0].ID == reviewID.String() &&
		view.Reviews[0].Evidence.ID == current.ID
	_, err = s.Datasets.Processes.reviews().decide(ctx, q, row, actor, in, isCurrent)
	if err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return out, commitErr
			}
		}
		return out, err
	}
	out, err = s.review(ctx, q, row, actor, current)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
