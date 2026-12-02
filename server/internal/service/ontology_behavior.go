package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

var ErrOntologyBehaviorForbidden = errors.New("current task claim required")

type OntologyBehaviorMapping = ontologyexec.Mapping
type OntologyExecutionPolicy = ontologyexec.Policy

func readonlyOntologyBehavior(e OntologyCandidateElement) bool {
	if e.Section != "behaviors" {
		return false
	}
	kind := strings.ToLower(candidateString(e.Data["type"]))
	if kind != "query" && kind != "查询" {
		return false
	}
	// Missing writes is allowed for query definitions; any declared write fails closed.
	if writes, ok := e.Data["writes"]; ok && writes != nil {
		list, ok := writes.([]any)
		if !ok || len(list) != 0 {
			return false
		}
	}
	return true
}
func validateOntologyMappings(mappings []OntologyBehaviorMapping, c OntologyRoleConsumer) error {
	if len(mappings) > 200 {
		return ErrOntologyExtractionInvalid
	}
	seen := map[string]bool{}
	for _, m := range mappings {
		if seen[m.BehaviorID] {
			return ErrOntologyExtractionInvalid
		}
		found := false
		for _, e := range c.Elements {
			if e.ID == m.BehaviorID && e.Section == "behaviors" && ((m.ConnectorVersion == ontologyexec.AssetSearch || m.ConnectorVersion == ontologyexec.DeploymentStatus) && readonlyOntologyBehavior(e) || (m.ConnectorVersion == ontologyexec.PreannotationDelivery || m.ConnectorVersion == ontologyexec.TrainingSubmission) && !readonlyOntologyBehavior(e)) {
				found = true
			}
		}
		if !found {
			return ErrOntologyExtractionInvalid
		}
		seen[m.BehaviorID] = true
	}
	return nil
}
func OntologyBindingExecution(input OntologyRoleBindingInput, consumer OntologyRoleConsumer) *OntologyExecutionPolicy {
	return ontologyExecutionPolicy(OntologyRoleBinding{Input: input, Consumer: consumer})
}

func ontologyExecutionPolicy(b OntologyRoleBinding) *OntologyExecutionPolicy {
	p := &OntologyExecutionPolicy{Contract: ontologyexec.Contract, Mappings: append([]OntologyBehaviorMapping{}, b.Input.BehaviorMappings...), Behaviors: []ontologyexec.Behavior{}, Connectors: []ontologyexec.Connector{ontologyexec.AssetSearchContract()}}
	for _, e := range b.Consumer.Elements {
		if e.Section != "behaviors" {
			continue
		}
		item := ontologyexec.Behavior{BehaviorID: e.ID, BlockedReason: "mapping_missing"}
		if !readonlyOntologyBehavior(e) {
			item.BlockedReason = "write_connector_unavailable"
		}
		for _, m := range p.Mappings {
			if m.BehaviorID == e.ID {
				if !slices.ContainsFunc(p.Connectors, func(connector ontologyexec.Connector) bool { return connector.Version == m.ConnectorVersion }) {
					switch m.ConnectorVersion {
					case ontologyexec.PreannotationDelivery:
						p.Connectors = append(p.Connectors, ontologyexec.PreannotationDeliveryContract())
					case ontologyexec.TrainingSubmission:
						p.Connectors = append(p.Connectors, ontologyexec.TrainingSubmissionContract())
					case ontologyexec.DeploymentStatus:
						p.Connectors = append(p.Connectors, ontologyexec.DeploymentStatusContract())
					}
				}
				item.ConnectorVersion = m.ConnectorVersion
				item.Executable = true
				item.BlockedReason = ""
			}
		}
		p.Behaviors = append(p.Behaviors, item)
	}
	return p
}

// An intention fixes a requested write but carries no approval or credentials.
// Subject adapters validate live evidence before recording a proposal.
type OntologyWriteIntent struct {
	Action           string `json:"action"`
	SubjectID        string `json:"subject_id"`
	ExpectedState    string `json:"expected_state"`
	ExpectedRevision int64  `json:"expected_revision"`
	TargetState      string `json:"target_state"`
	ReviewID         string `json:"review_id"`
}
type OntologyBehaviorRequest struct {
	OperationID      string               `json:"operation_id"`
	BehaviorID       string               `json:"behavior_id"`
	ConnectorVersion string               `json:"connector_version"`
	Parameters       json.RawMessage      `json:"parameters"`
	WriteIntent      *OntologyWriteIntent `json:"write_intent,omitempty"`
}
type OntologyBehaviorOperation struct {
	Contract          string                      `json:"contract"`
	OperationID       string                      `json:"operation_id"`
	WorkspaceID       string                      `json:"workspace_id"`
	TaskID            string                      `json:"task_id"`
	Attempt           int32                       `json:"attempt"`
	DispatchedAt      string                      `json:"dispatched_at"`
	InitiatingAgentID string                      `json:"initiating_agent_id"`
	ApprovingHumanID  string                      `json:"approving_human_id"`
	BindingID         string                      `json:"binding_id"`
	BindingRevision   int32                       `json:"binding_revision"`
	OntologyVersion   int32                       `json:"ontology_version"`
	OntologyDigest    string                      `json:"ontology_digest"`
	ConsumerDigest    string                      `json:"consumer_digest"`
	BehaviorID        string                      `json:"behavior_id"`
	ConnectorVersion  string                      `json:"connector_version"`
	RequestDigest     string                      `json:"request_digest"`
	ParametersDigest  string                      `json:"parameters_digest"`
	WriteIntent       *OntologyWriteIntent        `json:"write_intent,omitempty"`
	Status            string                      `json:"status"`
	BlockedReason     string                      `json:"blocked_reason"`
	Result            *AssetListResponse          `json:"result,omitempty"`
	Training          *TrainingRun                `json:"training,omitempty"`
	Preannotation     *PreannotationIntent        `json:"preannotation,omitempty"`
	Deployments       *[]TrainingDeploymentStatus `json:"deployments,omitempty"`
	CompletedAt       string                      `json:"completed_at"`
}
type OntologyBehaviorService struct {
	Queries       *db.Queries
	TxStarter     TxStarter
	Preannotation *PreannotationService
	Training      *AssetTrainingService
}

// Restricted includes historical pins so removing a squad/binding cannot turn
// a previously restricted credential into an ordinary business credential.
func OntologyTaskRestricted(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue) (bool, error) {
	pinned, err := q.OntologyTaskHasRunBinding(ctx, db.OntologyTaskHasRunBindingParams{WorkspaceID: ws, TaskID: task.ID})
	if err != nil || pinned {
		return pinned, err
	}
	squad, err := ontologyTaskSquad(task)
	if err != nil || !squad.Valid {
		return false, err
	}
	return q.OntologySquadRequiresBinding(ctx, db.OntologySquadRequiresBindingParams{WorkspaceID: ws, SquadID: squad})
}

// lockClaim fences dispatch changes and validates the persisted task credential
// again inside the workspace transaction used for authorization and operation.
func (s *OntologyBehaviorService) lockClaim(ctx context.Context, q *db.Queries, ws pgtype.UUID, hash string) (db.AgentTaskQueue, db.AgentRuntime, error) {
	credential, err := q.GetTaskTokenByHash(ctx, hash)
	if err != nil || credential.WorkspaceID != ws {
		return db.AgentTaskQueue{}, db.AgentRuntime{}, ErrOntologyBehaviorForbidden
	}
	task, err := q.LockOntologyBehaviorTask(ctx, credential.TaskID)
	if err != nil || task.AgentID != credential.AgentID || !task.DispatchedAt.Valid || !credential.CreatedAt.Valid || credential.CreatedAt.Time.Before(task.DispatchedAt.Time) || (task.Status != "running" && task.Status != "dispatched") {
		return task, db.AgentRuntime{}, ErrOntologyBehaviorForbidden
	}
	runtime, err := q.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil || runtime.WorkspaceID != ws || runtime.OwnerID != credential.UserID || runtime.Status != "online" || runtime.Provider != "native" {
		return task, runtime, ErrOntologyBehaviorForbidden
	}
	agent, err := q.GetAgent(ctx, task.AgentID)
	if err != nil || agent.WorkspaceID != ws || agent.RuntimeID != task.RuntimeID || agent.ArchivedAt.Valid {
		return task, runtime, ErrOntologyBehaviorForbidden
	}
	resolved, err := (&TaskService{Queries: q}).ResolveTaskWorkspaceIDChecked(ctx, task)
	if err != nil {
		return task, runtime, err
	}
	if resolved != ws.String() {
		return task, runtime, ErrOntologyBehaviorForbidden
	}
	return task, runtime, nil
}
func (s *OntologyBehaviorService) withRun(ctx context.Context, ws pgtype.UUID, hash string) (pgx.Tx, *db.Queries, db.AgentTaskQueue, *OntologyRunBinding, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, nil, db.AgentTaskQueue{}, nil, err
	}
	fail := func(e error) (pgx.Tx, *db.Queries, db.AgentTaskQueue, *OntologyRunBinding, error) {
		_ = tx.Rollback(ctx)
		return nil, nil, db.AgentTaskQueue{}, nil, e
	}
	q := s.Queries.WithTx(tx)
	task, runtime, err := s.lockClaim(ctx, q, ws, hash)
	if err != nil {
		return fail(err)
	}
	// Keep the task-before-workspace lock order used by StartTaskForClaim.
	if _, err = q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return fail(err)
	}
	binding := &OntologyBindingService{Queries: q, TxStarter: s.TxStarter}
	run, err := binding.resolveRun(ctx, q, ws, runtime.OwnerID, task, false)
	if err != nil {
		return fail(err)
	}
	if run == nil || run.Execution == nil || run.Execution.Contract != ontologyexec.Contract {
		return fail(ErrOntologyExtractionConflict)
	}
	return tx, q, task, run, nil
}
func (s *OntologyBehaviorService) Get(ctx context.Context, ws pgtype.UUID, hash, operation string) (OntologyBehaviorOperation, error) {
	var out OntologyBehaviorOperation
	id, err := util.ParseUUID(operation)
	if err != nil {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, task, _, err := s.withRun(ctx, ws, hash)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetOntologyBehaviorOperation(ctx, db.GetOntologyBehaviorOperationParams{WorkspaceID: ws, TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt, OperationID: id})
	if err != nil {
		return out, err
	}
	if json.Unmarshal(row.Document, &out) != nil {
		return out, ErrOntologyExtractionConflict
	}
	if out.Training != nil {
		run, err := q.GetAssetTrainingRun(ctx, db.GetAssetTrainingRunParams{WorkspaceID: ws, ID: out.Training.ID})
		if err != nil {
			return out, err
		}
		if !run.ProcessID.Valid {
			return out, ErrAssetConflict
		}
		current := TrainingRunDTO(run)
		out.Training = &current
	}
	return out, tx.Commit(ctx)
}

func decodeOntologyAssetSearch(raw []byte) (AssetFilters, string, int32, error) {
	var p struct {
		Search       string `json:"search"`
		Kind         string `json:"kind"`
		Publication  string `json:"publication"`
		Format       string `json:"format"`
		Framework    string `json:"framework"`
		TaskType     string `json:"task_type"`
		Verification string `json:"verification"`
		Review       string `json:"review"`
		Tag          string `json:"tag"`
		Sort         string `json:"sort"`
		Cursor       string `json:"cursor"`
		Limit        *int32 `json:"limit"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 16384 || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' || d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return AssetFilters{}, "", 0, ErrOntologyExtractionInvalid
	}
	limit := int32(20)
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > 100 || len(p.Cursor) > 4096 {
		return AssetFilters{}, "", 0, ErrOntologyExtractionInvalid
	}
	f, err := NormalizeAssetFilters(AssetFilters{Search: p.Search, Kind: p.Kind, Publication: p.Publication, Format: p.Format, Framework: p.Framework, TaskType: p.TaskType, Verification: p.Verification, Review: p.Review, Tag: p.Tag, Sort: p.Sort})
	if err != nil {
		err = ErrOntologyExtractionInvalid
	}
	return f, p.Cursor, limit, err
}
func (s *OntologyBehaviorService) Execute(ctx context.Context, ws pgtype.UUID, hash string, input OntologyBehaviorRequest) (OntologyBehaviorOperation, error) {
	var out OntologyBehaviorOperation
	id, err := util.ParseUUID(input.OperationID)
	var params map[string]json.RawMessage
	if err != nil || input.OperationID != id.String() || len(input.BehaviorID) == 0 || len(input.BehaviorID) > 512 || len(input.ConnectorVersion) > 100 || len(input.Parameters) > 16384 || json.Unmarshal(input.Parameters, &params) != nil || params == nil {
		return out, ErrOntologyExtractionInvalid
	}
	for _, reserved := range []string{"workspace_id", "agent_id", "task_id", "claim", "binding_id", "squad_id", "owner_id", "project_id", "credential", "authorization", "token", "connector_url"} {
		if _, supplied := params[reserved]; supplied {
			return out, ErrOntologyExtractionInvalid
		}
	}
	if intent := input.WriteIntent; intent != nil {
		if len(intent.Action) == 0 || len(intent.Action) > 100 || len(intent.SubjectID) == 0 || len(intent.SubjectID) > 512 || len(intent.ExpectedState) > 100 || len(intent.TargetState) > 100 || intent.ExpectedRevision < 0 {
			return out, ErrOntologyExtractionInvalid
		}
		if intent.ReviewID != "" {
			if _, err := util.ParseUUID(intent.ReviewID); err != nil {
				return out, ErrOntologyExtractionInvalid
			}
		}
	}
	// Canonical JSON makes whitespace/key ordering irrelevant to exact replay.
	input.Parameters, _ = json.Marshal(params)
	tx, q, task, run, err := s.withRun(ctx, ws, hash)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	digest := extractionDigest(struct {
		Request OntologyBehaviorRequest
		Run     *OntologyRunBinding
	}{input, run})
	key := db.GetOntologyBehaviorOperationParams{WorkspaceID: ws, TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt, OperationID: id}
	old, err := q.GetOntologyBehaviorOperation(ctx, key)
	if err == nil {
		if old.RequestDigest != digest || json.Unmarshal(old.Document, &out) != nil {
			return out, ErrOntologyExtractionConflict
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out = OntologyBehaviorOperation{Contract: ontologyexec.Contract, OperationID: id.String(), WorkspaceID: ws.String(), TaskID: task.ID.String(), Attempt: task.Attempt, DispatchedAt: run.DispatchedAt, InitiatingAgentID: task.AgentID.String(), BindingID: run.BindingID, BindingRevision: run.Revision, OntologyVersion: run.Consumer.Version, OntologyDigest: run.Consumer.ContentDigest, ConsumerDigest: run.ConsumerDigest, BehaviorID: input.BehaviorID, ConnectorVersion: input.ConnectorVersion, RequestDigest: digest, ParametersDigest: extractionDigest(params), WriteIntent: input.WriteIntent, Status: "blocked", BlockedReason: "behavior_not_in_role", CompletedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, b := range run.Execution.Behaviors {
		if b.BehaviorID != input.BehaviorID {
			continue
		}
		out.BlockedReason = b.BlockedReason
		if b.Executable && b.ConnectorVersion == ontologyexec.TrainingSubmission && input.ConnectorVersion == b.ConnectorVersion {
			training, err := s.submitProcessTraining(ctx, q, ws, task, run, id, input)
			if err != nil {
				return out, err
			}
			out.Status, out.BlockedReason = "succeeded", ""
			out.Training = &training
			if training.ProcessContext != nil {
				out.ApprovingHumanID = training.ProcessContext.G3ApproverID
			}
			break
		}
		if b.Executable && b.ConnectorVersion == ontologyexec.PreannotationDelivery && input.ConnectorVersion == b.ConnectorVersion {
			proposal, e := s.proposePreannotationDelivery(ctx, q, ws, task, run, input)
			if e != nil {
				return out, e
			}
			out.Status = "proposed"
			out.BlockedReason = "manual_delivery_required"
			out.Preannotation = &proposal
			break
		}
		if input.WriteIntent != nil {
			out.BlockedReason = "atomic_write_unavailable"
			break
		}
		if !b.Executable {
			break
		}
		if b.ConnectorVersion != input.ConnectorVersion {
			out.BlockedReason = "connector_mismatch"
			break
		}
		if b.ConnectorVersion == ontologyexec.DeploymentStatus {
			if len(params) != 0 {
				return out, ErrOntologyExtractionInvalid
			}
			if run.TrainingProcess == nil {
				out.BlockedReason = "process_required"
				break
			}
			items, err := trainingDeploymentStatuses(ctx, q, ws, run.TrainingProcess.ID)
			if err != nil {
				return out, err
			}
			out.Status, out.BlockedReason, out.Deployments = "succeeded", "", &items
			break
		}
		filters, cursor, limit, e := decodeOntologyAssetSearch(input.Parameters)
		if e != nil {
			return out, e
		}
		assets := &AssetService{Queries: q, TxStarter: s.TxStarter}
		result, e := assets.List(ctx, ws, filters, cursor, limit)
		if e != nil {
			if errors.Is(e, ErrAssetInvalid) {
				e = ErrOntologyExtractionInvalid
			}
			return out, e
		}
		out.Status = "succeeded"
		out.BlockedReason = ""
		out.Result = &result
	}
	document, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	if len(document) > 768<<10 {
		return out, ErrOntologyExtractionInvalid
	}
	err = q.InsertOntologyBehaviorOperation(ctx, db.InsertOntologyBehaviorOperationParams{WorkspaceID: ws, TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt, OperationID: id, RequestDigest: digest, Document: document})
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
