package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

type ProcessTrainingRunContext struct {
	ProcessID             string                 `json:"process_id"`
	PlanDigest            string                 `json:"plan_digest"`
	PlanReviewID          string                 `json:"plan_review_id"`
	G3ApproverID          string                 `json:"g3_approver_id"`
	InputApprovalID       string                 `json:"input_approval_id"`
	InputApproverID       string                 `json:"input_approver_id"`
	InputScopeDigest      string                 `json:"input_scope_digest"`
	InitiatingAgentID     string                 `json:"initiating_agent_id"`
	InitiatingTaskID      string                 `json:"initiating_task_id"`
	InitiatingOperationID string                 `json:"initiating_operation_id"`
	BindingID             string                 `json:"binding_id"`
	BindingRevision       int32                  `json:"binding_revision"`
	OntologyDigest        string                 `json:"ontology_digest"`
	BehaviorID            string                 `json:"behavior_id"`
	ConnectorVersion      string                 `json:"connector_version"`
	Resources             trainingexec.Resources `json:"resources"`
	StopConditions        string                 `json:"stop_conditions"`
}

type TrainingSubmissionBasis struct {
	Intent     OntologyWriteIntent `json:"write_intent"`
	Parameters struct {
		PlanDigest  string `json:"plan_digest"`
		ScopeDigest string `json:"scope_digest"`
	} `json:"parameters"`
}

type TrainingExecutionView struct {
	Submission *TrainingSubmissionBasis `json:"training_submission,omitempty"`
	RecentRuns []TrainingRun            `json:"training_runs"`
}

func (s *OntologyBehaviorService) TrainingExecutionView(ctx context.Context, ws pgtype.UUID, hash string) (*TrainingExecutionView, error) {
	tx, q, task, run, err := s.withRun(ctx, ws, hash)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if s.Training == nil || run.TrainingProcess == nil || !task.AccountableUserID.Valid ||
		!slices.ContainsFunc(run.Execution.Behaviors, func(b ontologyexec.Behavior) bool {
			return b.Executable && b.ConnectorVersion == ontologyexec.TrainingSubmission
		}) {
		return nil, nil
	}
	process, err := util.ParseUUID(run.TrainingProcess.ID)
	if err != nil {
		return nil, ErrAssetConflict
	}
	rows, err := q.ListProcessTrainingRuns(ctx, db.ListProcessTrainingRunsParams{WorkspaceID: ws, ProcessID: process, PageLimit: 5})
	if err != nil {
		return nil, err
	}
	view := &TrainingExecutionView{RecentRuns: make([]TrainingRun, 0, len(rows))}
	for _, row := range rows {
		view.RecentRuns = append(view.RecentRuns, TrainingRunDTO(row))
	}
	plan, auth, review, err := s.Training.processTrainingEvidence(ctx, q, ws, process, task.AccountableUserID, task.AgentID, "")
	if errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrOntologyExtractionConflict) {
		return view, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := &TrainingSubmissionBasis{Intent: OntologyWriteIntent{Action: "submit_approved_training", SubjectID: process.String(),
		ExpectedState: "approved", ExpectedRevision: int64(plan.Current.Revision), TargetState: "queued", ReviewID: review.ID}}
	out.Parameters.PlanDigest, out.Parameters.ScopeDigest = plan.Current.ContentDigest, auth.ScopeDigest
	view.Submission = out
	return view, tx.Commit(ctx)
}

func (s *AssetTrainingService) processDatasets(q *db.Queries) *TrainingDatasetService {
	return &TrainingDatasetService{Processes: &TrainingProcessService{Queries: q, TxStarter: s.TxStarter}, Transfers: s.Transfers, Preannotation: s.ProcessPreannotation, Executors: s}
}

func (s *AssetTrainingService) processTrainingEvidence(ctx context.Context, q *db.Queries, ws, process, actor, agentID pgtype.UUID, planDigest string) (TrainingPlan, TrainingAuthorization, TrainingPlanReview, error) {
	datasets := s.processDatasets(q)
	plan, err := datasets.planView(ctx, q, ws, process, actor)
	if err != nil {
		return plan, TrainingAuthorization{}, TrainingPlanReview{}, err
	}
	if plan.Current == nil || (planDigest != "" && plan.Current.ContentDigest != planDigest) || plan.State != "approved" || plan.BlockedReason != "" {
		return plan, TrainingAuthorization{}, TrainingPlanReview{}, ErrAssetConflict
	}
	idx := slices.IndexFunc(plan.Reviews, func(review TrainingPlanReview) bool {
		return review.State == "approved" && review.ContentDigest == plan.Current.ContentDigest
	})
	if idx < 0 {
		return plan, TrainingAuthorization{}, TrainingPlanReview{}, ErrAssetConflict
	}
	review := plan.Reviews[idx]
	reviewID, err := util.ParseUUID(review.ID)
	if err != nil || validatePlanRunner(&plan.Current.Input, plan.Runners) != "" {
		return plan, TrainingAuthorization{}, TrainingPlanReview{}, ErrAssetConflict
	}
	if err = datasets.Processes.reviews().RequireApproval(ctx, q, ws, reviewID, actor, StageReviewBinding{
		Checkpoint: "G3", SubjectType: "training_plan", SubjectID: process, Action: "approve_training_plan",
		ContentDigest: plan.Current.ContentDigest, OntologyVersion: plan.Current.OntologyDigest, TargetState: "training_submission",
		ConnectorVersions: []string{plan.Current.Input.Spec.RunnerID}, Scope: map[string]string{"workspace_id": ws.String(), "process_id": process.String()},
	}); err != nil {
		return plan, TrainingAuthorization{}, TrainingPlanReview{}, err
	}
	auth, err := datasets.trainingAuthorization(ctx, q, ws, process, actor)
	if err != nil {
		return plan, auth, TrainingPlanReview{}, err
	}
	if auth.State != "authorized" || auth.Approval == nil || auth.G2State != "frozen" {
		return plan, auth, TrainingPlanReview{}, ErrAssetConflict
	}
	current, err := datasets.latest(ctx, q, ws, process)
	if err != nil {
		return plan, auth, TrainingPlanReview{}, err
	}
	if current == nil {
		return plan, auth, TrainingPlanReview{}, ErrAssetConflict
	}
	if fixed := current.Input.Delivery.Preannotation; fixed != nil {
		workflow, err := util.ParseUUID(fixed.WorkflowID)
		if err != nil {
			return plan, auth, TrainingPlanReview{}, ErrAssetConflict
		}
		actual, _, _, err := datasets.preannotationReview(ctx, q, ws, process, workflow)
		if err != nil || actual != *fixed {
			return plan, auth, TrainingPlanReview{}, ErrAssetConflict
		}
	}
	agent, err := q.GetAgent(ctx, agentID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (agent.WorkspaceID != ws || agent.ArchivedAt.Valid) {
		return plan, auth, TrainingPlanReview{}, ErrAssetConflict
	}
	if err != nil {
		return plan, auth, TrainingPlanReview{}, err
	}
	allowed, err := memberMayInvokeAgent(ctx, q, agent, actor, ws)
	if err != nil {
		return plan, auth, TrainingPlanReview{}, err
	}
	if !allowed {
		return plan, auth, TrainingPlanReview{}, ErrAssetConflict
	}
	return plan, auth, review, nil
}

func (s *OntologyBehaviorService) submitProcessTraining(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue, run *OntologyRunBinding, op pgtype.UUID, input OntologyBehaviorRequest) (TrainingRun, error) {
	var out TrainingRun
	intent := input.WriteIntent
	if intent == nil || intent.Action != "submit_approved_training" || intent.ExpectedState != "approved" || intent.TargetState != "queued" {
		return out, ErrOntologyExtractionInvalid
	}
	process, err := util.ParseUUID(intent.SubjectID)
	if err != nil || run.TrainingProcess == nil || run.TrainingProcess.ID != process.String() || !task.AccountableUserID.Valid || s.Training == nil {
		return out, ErrStageReviewForbidden
	}
	var params struct {
		PlanDigest  string `json:"plan_digest"`
		ScopeDigest string `json:"scope_digest"`
	}
	decoder := json.NewDecoder(bytes.NewReader(input.Parameters))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF || !assetSHA.MatchString(params.PlanDigest) || !assetSHA.MatchString(params.ScopeDigest) {
		return out, ErrOntologyExtractionInvalid
	}
	executor := s.Training
	plan, auth, review, err := executor.processTrainingEvidence(ctx, q, ws, process, task.AccountableUserID, task.AgentID, params.PlanDigest)
	if err != nil {
		return out, err
	}
	if intent.ExpectedRevision != int64(plan.Current.Revision) || intent.ReviewID != review.ID || params.ScopeDigest != auth.ScopeDigest || run.Consumer.ContentDigest != plan.Current.OntologyDigest {
		return out, ErrAssetConflict
	}
	prior, err := q.GetProcessTrainingRunByPlan(ctx, db.GetProcessTrainingRunByPlanParams{WorkspaceID: ws, ProcessID: process, PlanDigest: pgtype.Text{String: params.PlanDigest, Valid: true}})
	if err == nil {
		return TrainingRunDTO(prior), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	pin := ProcessTrainingRunContext{ProcessID: process.String(), PlanDigest: params.PlanDigest, PlanReviewID: review.ID,
		G3ApproverID: review.Events[len(review.Events)-1].ActorID, InputApprovalID: auth.Approval.ID, InputApproverID: auth.Approval.ActorID,
		InputScopeDigest: auth.ScopeDigest, InitiatingAgentID: task.AgentID.String(), InitiatingTaskID: task.ID.String(), InitiatingOperationID: op.String(),
		BindingID: run.BindingID, BindingRevision: run.Revision, OntologyDigest: run.Consumer.ContentDigest, BehaviorID: input.BehaviorID, ConnectorVersion: ontologyexec.TrainingSubmission,
		Resources: plan.Current.Input.Resources, StopConditions: plan.Current.Input.StopConditions}
	spec := plan.Current.Input.Spec
	raw := trainingJSON(spec)
	var inputs []TrainingInput
	count := 0
	for _, fixed := range auth.Scope.Inputs {
		current, err := executor.captureInput(ctx, q, ws, TrainingReference{fixed.VersionID, fixed.ManifestDigest}, fixed.Role, false)
		if err != nil {
			return out, err
		}
		if !bytes.Equal(trainingJSON(current), trainingJSON(fixed)) {
			return out, ErrAssetConflict
		}
		inputs = append(inputs, current)
		count += len(current.Files)
	}
	if len(inputs) == 0 {
		return out, ErrAssetConflict
	}
	if count > 1000 {
		return out, ErrAssetQuota
	}
	runID := dbid.NewV7()
	created, err := q.CreateProcessTrainingRun(ctx, db.CreateProcessTrainingRunParams{ID: runID, WorkspaceID: ws, ActorID: task.AccountableUserID, ClientToken: runID, RunnerID: spec.RunnerID, Spec: raw, SpecDigest: trainingHash(raw), Inputs: trainingJSON(inputs), OutputAssetID: dbid.NewV7(), OutputVersionID: dbid.NewV7(), ProcessID: process, PlanDigest: pgtype.Text{String: pin.PlanDigest, Valid: true}, ProcessContext: trainingJSON(pin)})
	if err != nil {
		return out, err
	}
	asset, err := util.ParseUUID(inputs[0].AssetID)
	if err != nil {
		return out, err
	}
	version, err := util.ParseUUID(inputs[0].VersionID)
	if err != nil {
		return out, err
	}
	err = (&AssetService{}).audit(ctx, q, ws, asset, version, task.AccountableUserID, "process_training_submitted", 0)
	return TrainingRunDTO(created), err
}

func (s *AssetTrainingService) verifyProcessTrainingRun(ctx context.Context, q *db.Queries, row db.AssetTrainingRun, fixed ProcessTrainingRunContext) error {
	agent, err := util.ParseUUID(fixed.InitiatingAgentID)
	if err != nil || fixed.ProcessID != row.ProcessID.String() || fixed.PlanDigest != row.PlanDigest.String || fixed.ConnectorVersion != ontologyexec.TrainingSubmission {
		return ErrAssetConflict
	}
	plan, auth, review, err := s.processTrainingEvidence(ctx, q, row.WorkspaceID, row.ProcessID, row.ActorID, agent, fixed.PlanDigest)
	if err != nil {
		return err
	}
	raw := trainingJSON(plan.Current.Input.Spec)
	if auth.ScopeDigest != fixed.InputScopeDigest || auth.Approval.ID != fixed.InputApprovalID || auth.Approval.ActorID != fixed.InputApproverID ||
		review.ID != fixed.PlanReviewID || review.Events[len(review.Events)-1].ActorID != fixed.G3ApproverID || plan.Current.OntologyDigest != fixed.OntologyDigest ||
		plan.Current.Input.Resources != fixed.Resources || plan.Current.Input.StopConditions != fixed.StopConditions || trainingHash(raw) != row.SpecDigest {
		return ErrAssetConflict
	}
	processes := s.processDatasets(q).Processes
	p, err := processes.view(ctx, q, row.WorkspaceID, row.ProcessID, row.ActorID)
	if err != nil {
		return err
	}
	roles, err := processes.liveRoles(ctx, q, row.WorkspaceID, row.ActorID, p.TrainingProcessRevision)
	if err != nil {
		return err
	}
	binding, ok := roles[fixed.InitiatingAgentID]
	if !ok || binding.ID != fixed.BindingID || binding.Revision != fixed.BindingRevision ||
		!slices.Contains(binding.Input.BehaviorMappings, OntologyBehaviorMapping{BehaviorID: fixed.BehaviorID, ConnectorVersion: fixed.ConnectorVersion}) {
		return ErrAssetConflict
	}
	return nil
}

func (s *AssetTrainingService) ListProcessRuns(ctx context.Context, ws, process pgtype.UUID, cursor string, limit int32) (AssetPage[TrainingRun], error) {
	var out AssetPage[TrainingRun]
	if limit < 1 || limit > 100 {
		return out, ErrAssetInvalid
	}
	if _, err := s.Queries.GetTrainingProcess(ctx, db.GetTrainingProcessParams{WorkspaceID: ws, ID: process}); err != nil {
		return out, err
	}
	scope := assetScope(ws, "process-training", process)
	page, err := readAssetCursor(cursor, scope)
	if err != nil {
		return out, err
	}
	before, err := optionalAssetUUID(page.ID)
	if err != nil {
		return out, err
	}
	rows, err := s.Queries.ListProcessTrainingRuns(ctx, db.ListProcessTrainingRunsParams{WorkspaceID: ws, ProcessID: process, BeforeID: before, PageLimit: limit + 1})
	if err != nil {
		return out, err
	}
	return trainingRunPage(rows, scope, limit), nil
}
