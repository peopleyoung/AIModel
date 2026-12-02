package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type TrainingPlanInput struct {
	Spec             TrainingSpec           `json:"spec"`
	Resources        trainingexec.Resources `json:"resources"`
	StopConditions   string                 `json:"stop_conditions"`
	ExpectedRevision int32                  `json:"expected_revision"`
	ClientToken      string                 `json:"client_token"`
	Reason           string                 `json:"reason"`
}

type TrainingPlanRevision struct {
	Revision       int32             `json:"revision"`
	ContentDigest  string            `json:"content_digest"`
	DatasetDigest  string            `json:"dataset_digest"`
	OntologyDigest string            `json:"ontology_digest"`
	Input          TrainingPlanInput `json:"input"`
	ChangedBy      string            `json:"changed_by"`
	ChangedAt      time.Time         `json:"changed_at"`
}

type TrainingPlanRunner struct {
	trainingexec.Descriptor
	Resources  trainingexec.Resources `json:"resources"`
	ConfigKeys []string               `json:"config_keys"`
}

type TrainingPlanReview struct {
	ID                 string               `json:"id"`
	ContentDigest      string               `json:"content_digest"`
	State              string               `json:"state"`
	WaitingForReviewer bool                 `json:"waiting_for_reviewer"`
	CanDecide          bool                 `json:"can_decide"`
	Evidence           TrainingPlanRevision `json:"evidence"`
	Events             []StageReviewEvent   `json:"events"`
}

type TrainingPlan struct {
	WorkspaceID        string                      `json:"workspace_id"`
	ProcessID          string                      `json:"process_id"`
	State              string                      `json:"state"`
	BlockedReason      string                      `json:"blocked_reason"`
	AuthorizationState string                      `json:"authorization_state"`
	Dataset            *TrainingAuthorizationScope `json:"dataset"`
	Current            *TrainingPlanRevision       `json:"current"`
	Revisions          []TrainingPlanRevision      `json:"revisions"`
	Reviews            []TrainingPlanReview        `json:"reviews"`
	Runners            []TrainingPlanRunner        `json:"runners"`
	CanEdit            bool                        `json:"can_edit"`
	CanRequest         bool                        `json:"can_request"`
}

func planDigest(v TrainingPlanRevision) string {
	return extractionDigest(struct {
		DatasetDigest, OntologyDigest, StopConditions string
		Spec                                          TrainingSpec
		Resources                                     trainingexec.Resources
	}{v.DatasetDigest, v.OntologyDigest, v.Input.StopConditions, v.Input.Spec, v.Input.Resources})
}

func (s *TrainingDatasetService) planRunners() []TrainingPlanRunner {
	items := []TrainingPlanRunner{}
	if s.Executors == nil || s.Executors.Root == "" || s.Executors.Transfers == nil {
		return items
	}
	for id, resources := range s.Executors.PlanningLimits {
		if executor := s.Executors.Executors[id]; executor != nil && resources.Allows(resources) {
			config := s.Executors.PlanningConfigKeys[id]
			items = append(items, TrainingPlanRunner{executor.Descriptor(), resources, append([]string{}, config...)})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

func planInputsMatch(spec TrainingSpec, scope *TrainingAuthorizationScope) bool {
	if scope == nil {
		return false
	}
	refs := map[string]*TrainingReference{"dataset": &spec.Dataset, "base_model": spec.BaseModel, "evaluation": spec.Evaluation}
	for _, item := range scope.Inputs {
		ref := refs[item.Role]
		if ref == nil || ref.VersionID != item.VersionID || ref.ManifestDigest != item.ManifestDigest {
			return false
		}
		delete(refs, item.Role)
	}
	for ref := range maps.Values(refs) {
		if ref != nil {
			return false
		}
	}
	return true
}

func validatePlanRunner(input *TrainingPlanInput, runners []TrainingPlanRunner) string {
	for _, runner := range runners {
		if runner.ID != input.Spec.RunnerID {
			continue
		}
		if !runner.Resources.Allows(input.Resources) {
			return "resource_budget_unavailable"
		}
		if input.Spec.TimeoutSeconds == 0 || normalizeTrainingSpec(&input.Spec, runner.Descriptor) != nil {
			return "invalid_runner_spec"
		}
		var config map[string]json.RawMessage
		if json.Unmarshal(input.Spec.Config, &config) != nil {
			return "invalid_runner_spec"
		}
		for key, value := range config {
			switch strings.ToLower(strings.ReplaceAll(key, "-", "_")) {
			case "shell", "command", "cmd", "args", "script", "executable", "entrypoint", "url", "environment", "env":
				return "invalid_runner_spec"
			}
			if !slices.Contains(runner.ConfigKeys, key) || len(value) == 0 || value[0] == '[' || value[0] == '{' || string(value) == "null" {
				return "invalid_runner_spec"
			}
		}
		return ""
	}
	return "runner_unavailable"
}

func decodeTrainingPlanRevision(raw []byte) (TrainingPlanRevision, error) {
	var v TrainingPlanRevision
	if json.Unmarshal(raw, &v) != nil {
		return v, ErrOntologyExtractionConflict
	}
	spec := &v.Input.Spec
	pinned := trainingexec.Descriptor{ID: spec.RunnerID, CodeSHA256: spec.CodeSHA256, EnvironmentSHA256: spec.EnvironmentSHA256}
	if normalizeTrainingSpec(spec, pinned) != nil || v.ContentDigest != planDigest(v) {
		return v, ErrOntologyExtractionConflict
	}
	return v, nil
}

func (s *TrainingDatasetService) planReview(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, current bool) (TrainingPlanReview, error) {
	out := TrainingPlanReview{ID: row.ID.String(), ContentDigest: row.ContentDigest, Events: []StageReviewEvent{}}
	evidence, err := decodeTrainingPlanRevision(row.Document)
	if err != nil || evidence.ContentDigest != row.ContentDigest {
		return out, ErrOntologyExtractionConflict
	}
	out.Evidence = evidence
	events, policy, err := s.Processes.reviews().refresh(ctx, q, row, current, actor)
	if err != nil {
		return out, err
	}
	last := events[len(events)-1]
	if !current && last.State == "approved" {
		event, err := appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", "invalidated", "The fixed plan, approved dataset, or available runner changed.")
		if err != nil {
			return out, err
		}
		events = append(events, event)
		last = event
	}
	out.State = last.State
	out.WaitingForReviewer = len(policy.EligibleIDs) == 0
	out.CanDecide = current && slices.Contains(policy.EligibleIDs, actor.String()) && (last.State == "pending" || last.State == "approved")
	for _, event := range events {
		out.Events = append(out.Events, stageEvent(event))
	}
	return out, nil
}

func (s *TrainingDatasetService) planView(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID) (TrainingPlan, error) {
	out := TrainingPlan{WorkspaceID: ws.String(), ProcessID: process.String(), State: "waiting", Revisions: []TrainingPlanRevision{}, Reviews: []TrainingPlanReview{}, Runners: s.planRunners()}
	auth, err := s.trainingAuthorization(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	out.AuthorizationState, out.Dataset = auth.State, auth.Scope
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	rows, err := q.ListTrainingPlanRevisions(ctx, db.ListTrainingPlanRevisionsParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		v, err := decodeTrainingPlanRevision(row.Document)
		if err != nil {
			return out, err
		}
		if v.Revision != row.Revision {
			return out, ErrOntologyExtractionConflict
		}
		out.Revisions = append(out.Revisions, v)
	}
	if len(out.Revisions) > 0 {
		out.Current = &out.Revisions[0]
	}
	datasetFrozen := auth.G2State == "frozen" && auth.Scope != nil
	out.CanEdit = p.CanEdit && datasetFrozen && len(out.Runners) > 0
	switch {
	case !datasetFrozen:
		out.BlockedReason = "g2_required"
	case len(out.Runners) == 0:
		out.BlockedReason = "runner_unavailable"
	case out.Current == nil:
		out.BlockedReason = "plan_required"
	case out.Current.DatasetDigest != out.Dataset.DatasetDigest || out.Current.OntologyDigest != p.OntologyDigest || !planInputsMatch(out.Current.Input.Spec, out.Dataset):
		out.BlockedReason = "inputs_changed"
	default:
		plan := out.Current.Input
		out.BlockedReason = validatePlanRunner(&plan, out.Runners)
	}
	if out.BlockedReason == "" {
		out.State, out.CanRequest = "ready", out.CanEdit
	}
	reviews, err := q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "training_plan", SubjectID: process, BeforeTime: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}, BeforeID: pgtype.UUID{Bytes: [16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}, Valid: true}, Limit: 25})
	if err != nil {
		return out, err
	}
	latest := true
	for _, row := range reviews {
		current := out.Current != nil && row.ContentDigest == out.Current.ContentDigest && out.BlockedReason == ""
		review, err := s.planReview(ctx, q, row, actor, current)
		if err != nil {
			return out, err
		}
		out.Reviews = append(out.Reviews, review)
		if current && latest {
			latest = false
			out.State = review.State
			out.CanRequest = out.CanEdit && (review.State != "pending" || review.WaitingForReviewer) && review.State != "approved"
		}
	}
	return out, nil
}

func (s *TrainingDatasetService) TrainingPlan(ctx context.Context, ws, process, actor pgtype.UUID) (TrainingPlan, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingPlan{}, err
	}
	defer tx.Rollback(ctx)
	out, err := s.planView(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) SaveTrainingPlan(ctx context.Context, ws, process, actor pgtype.UUID, input TrainingPlanInput) (TrainingPlan, error) {
	var out TrainingPlan
	op, err := util.ParseUUID(input.ClientToken)
	if err != nil || input.ExpectedRevision < 0 || len(strings.TrimSpace(input.Reason)) == 0 || len(input.Reason) > 4000 || len(strings.TrimSpace(input.StopConditions)) == 0 || len(input.StopConditions) > 2000 {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	out, err = s.planView(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	if !out.CanEdit {
		p, err := s.Processes.view(ctx, q, ws, process, actor)
		if err != nil {
			return out, err
		}
		if !p.CanEdit {
			return out, ErrStageReviewForbidden
		}
		return out, ErrOntologyExtractionConflict
	}
	if !planInputsMatch(input.Spec, out.Dataset) {
		return out, ErrOntologyExtractionConflict
	}
	iteration, err := incomingTrainingIteration(ctx, q, ws, process)
	if err != nil {
		return out, err
	}
	if iteration != nil && !iteration.allowsPlan(input.Spec) {
		return out, ErrOntologyExtractionConflict
	}
	if reason := validatePlanRunner(&input, out.Runners); reason != "" {
		if reason == "invalid_runner_spec" {
			return out, ErrOntologyExtractionInvalid
		}
		return out, ErrOntologyExtractionConflict
	}
	requestDigest := extractionDigest(input)
	prior, err := q.FindTrainingPlanOperation(ctx, db.FindTrainingPlanOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.ProcessID != process || prior.ChangedBy != actor || prior.RequestDigest != requestDigest {
			return out, ErrOntologyExtractionConflict
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	var revision int32
	if out.Current != nil {
		revision = out.Current.Revision
	}
	if revision != input.ExpectedRevision {
		return out, ErrOntologyExtractionConflict
	}
	v := TrainingPlanRevision{Revision: revision + 1, DatasetDigest: out.Dataset.DatasetDigest, OntologyDigest: out.Dataset.OntologyDigest, Input: input, ChangedBy: actor.String(), ChangedAt: time.Now().UTC()}
	v.ContentDigest = planDigest(v)
	if _, err = q.CreateTrainingPlanRevision(ctx, db.CreateTrainingPlanRevisionParams{WorkspaceID: ws, ProcessID: process, Revision: v.Revision, OperationID: op, RequestDigest: requestDigest, Document: trainingJSON(v), ChangedBy: actor}); err != nil {
		return out, err
	}
	out, err = s.planView(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) RequestTrainingPlanReview(ctx context.Context, ws, process, actor pgtype.UUID, input TrainingProcessReviewInput) (TrainingPlanReview, error) {
	var out TrainingPlanReview
	op, err := util.ParseUUID(input.ClientToken)
	if err != nil || !assetSHA.MatchString(input.ContentDigest) || input.ExpectedRevision <= 0 {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	plan, err := s.planView(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	if plan.Current == nil || plan.Current.Revision != input.ExpectedRevision || plan.Current.ContentDigest != input.ContentDigest || plan.BlockedReason != "" {
		return out, ErrOntologyExtractionConflict
	}
	if !plan.CanEdit {
		return out, ErrStageReviewForbidden
	}
	prior, err := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.SubjectType != "training_plan" || prior.SubjectID != process || prior.ContentDigest != input.ContentDigest || prior.RequestedBy != actor {
			return out, ErrOntologyExtractionConflict
		}
		out, err = s.planReview(ctx, q, prior, actor, true)
		if err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if !plan.CanRequest {
		return out, ErrOntologyExtractionConflict
	}
	policy, err := s.Processes.reviews().policy(ctx, q, ws, "G3")
	if err != nil {
		return out, err
	}
	row, err := q.CreateStageReview(ctx, db.CreateStageReviewParams{WorkspaceID: ws, ID: newReviewUUID(), OperationID: op, Checkpoint: "G3", SubjectType: "training_plan", SubjectID: process, Action: "approve_training_plan", ContentDigest: input.ContentDigest, OntologyVersion: plan.Current.OntologyDigest, ConnectorVersions: trainingJSON([]string{plan.Current.Input.Spec.RunnerID}), TargetState: "training_submission", Scope: trainingJSON(map[string]string{"workspace_id": ws.String(), "process_id": process.String()}), PolicyRevision: policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true}, Document: trainingJSON(plan.Current)})
	if err != nil {
		return out, err
	}
	if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested G3 review of fixed training configuration and resource limits."); err != nil {
		return out, err
	}
	out, err = s.planReview(ctx, q, row, actor, true)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) DecideTrainingPlanReview(ctx context.Context, ws, process, review, actor pgtype.UUID, input StageReviewDecision) (TrainingPlanReview, error) {
	var out TrainingPlanReview
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	plan, err := s.planView(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: review})
	if err != nil {
		return out, err
	}
	if row.Checkpoint != "G3" || row.SubjectType != "training_plan" || row.SubjectID != process {
		return out, pgx.ErrNoRows
	}
	current := plan.Current != nil && plan.Current.ContentDigest == row.ContentDigest && plan.BlockedReason == ""
	if _, err = s.Processes.reviews().decide(ctx, q, row, actor, input, current); err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return out, commitErr
			}
		}
		return out, err
	}
	out, err = s.planReview(ctx, q, row, actor, current)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
