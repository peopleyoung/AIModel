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
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type TrainingHandoffInput struct {
	TaskID           string `json:"task_id"`
	SourceTaskID     string `json:"source_task_id,omitempty"`
	ExpectedRevision int32  `json:"expected_revision"`
	NextWork         string `json:"next_work"`
	ClientToken      string `json:"client_token"`
}

type TrainingHandoffDecision struct {
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	ClientToken string `json:"client_token"`
}

// The claim and its installed consumer file carry the same immutable snapshot.
// Live task, review, and membership checks supply authority at each use.
type TrainingHandoffEvidence struct {
	ID               string              `json:"id"`
	ProcessID        string              `json:"process_id"`
	ProcessRevision  int32               `json:"process_revision"`
	ObjectiveDigest  string              `json:"objective_digest"`
	Stage            string              `json:"stage"`
	G1ReviewID       string              `json:"g1_review_id"`
	G1ApproverID     string              `json:"g1_approver_id"`
	SquadID          string              `json:"squad_id"`
	ExtractionID     string              `json:"extraction_id"`
	OntologyVersion  int32               `json:"ontology_version"`
	OntologyDigest   string              `json:"ontology_digest"`
	ConsumerContract string              `json:"consumer_contract"`
	ContractDigest   string              `json:"contract_digest"`
	RecipientRole    TrainingProcessRole `json:"recipient_role"`
	RecipientUserID  string              `json:"recipient_user_id"`
	AskedBy          string              `json:"asked_by"`
	TaskID           string              `json:"task_id"`
	IssueID          string              `json:"issue_id,omitempty"`
	SourceTaskID     string              `json:"source_task_id,omitempty"`
	NextWork         string              `json:"next_work"`
}

type TrainingHandoff struct {
	TrainingHandoffEvidence
	State                 string     `json:"state"`
	BlockedReason         string     `json:"blocked_reason"`
	CreatedAt             time.Time  `json:"created_at"`
	ResolvedAt            *time.Time `json:"resolved_at"`
	ResolvedBy            string     `json:"resolved_by,omitempty"`
	Resolution            string     `json:"resolution_reason"`
	ClaimAttempt          *int32     `json:"claim_attempt"`
	ClaimDispatchedAt     *time.Time `json:"claim_dispatched_at,omitempty"`
	OperationID           string     `json:"operation_id"`
	ResolutionOperationID string     `json:"resolution_operation_id,omitempty"`
	CanDecide             bool       `json:"can_decide"`
}

func handoffFromRow(row db.TrainingProcessHandoff) (TrainingHandoff, error) {
	out := TrainingHandoff{State: row.State, CreatedAt: row.CreatedAt.Time, Resolution: row.ResolutionReason, OperationID: row.OperationID.String()}
	if row.ResolvedAt.Valid {
		out.ResolvedAt = &row.ResolvedAt.Time
		out.ResolvedBy = row.ResolvedBy.String()
	}
	if row.ClaimAttempt.Valid {
		out.ClaimAttempt = &row.ClaimAttempt.Int32
	}
	if row.ClaimDispatchedAt.Valid {
		out.ClaimDispatchedAt = &row.ClaimDispatchedAt.Time
	}
	if row.ResolutionOperationID.Valid {
		out.ResolutionOperationID = row.ResolutionOperationID.String()
	}
	if json.Unmarshal(row.Document, &out.TrainingHandoffEvidence) != nil ||
		out.ID != row.ID.String() || out.ProcessID != row.ProcessID.String() || out.TaskID != row.TaskID.String() ||
		out.RecipientUserID != row.RecipientUserID.String() || out.AskedBy != row.RequestedBy.String() {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func handoffG1(p TrainingProcess) *TrainingProcessReview {
	if p.Stage != "data_preparation" || p.BlockedReason != "" {
		return nil
	}
	for _, review := range p.Reviews {
		if review.ContentDigest == p.ContentDigest {
			if review.State == "approved" {
				return &review
			}
			break
		}
	}
	return nil
}

func trainingHandoffRecipient(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue) (bool, error) {
	if !task.AccountableUserID.Valid {
		return false, nil
	}
	if _, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: task.AccountableUserID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	agent, err := q.GetAgent(ctx, task.AgentID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (agent.WorkspaceID != ws || agent.ArchivedAt.Valid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return memberMayInvokeAgent(ctx, q, agent, task.AccountableUserID, ws)
}

func handoffBasisCurrent(h TrainingHandoffEvidence, p TrainingProcess, task db.AgentTaskQueue) bool {
	review := handoffG1(p)
	issue := ""
	if task.IssueID.Valid {
		issue = task.IssueID.String()
	}
	return review != nil && h.Stage == p.Stage && h.G1ReviewID == review.ID &&
		h.G1ApproverID == review.Events[len(review.Events)-1].ActorID && h.ObjectiveDigest == p.ContentDigest &&
		h.SquadID == p.SquadID && h.SquadID == task.SquadID.String() && h.OntologyDigest == p.OntologyDigest &&
		h.ExtractionID == p.ExtractionID && h.OntologyVersion == p.Version && h.ConsumerContract == p.ConsumerContract && h.ContractDigest == p.ContractDigest &&
		h.IssueID == issue && h.TaskID == task.ID.String() && h.RecipientUserID == task.AccountableUserID.String() &&
		h.RecipientRole.AgentID == task.AgentID.String() && slices.Contains(p.Roles, h.RecipientRole)
}

func activeTrainingHandoff(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue, p TrainingProcess, b OntologyRoleBinding) (*TrainingHandoffEvidence, error) {
	row, err := q.GetTrainingTaskHandoff(ctx, db.GetTrainingTaskHandoffParams{WorkspaceID: ws, TaskID: task.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h, err := handoffFromRow(row)
	if err != nil {
		return nil, err
	}
	if h.ProcessID != p.ID || (h.State != "offered" && h.State != "claimed") ||
		!handoffBasisCurrent(h.TrainingHandoffEvidence, p, task) || h.RecipientRole.BindingID != b.ID ||
		h.RecipientRole.Revision != b.Revision || h.RecipientRole.ConsumerDigest != b.ConsumerDigest {
		return nil, ErrTrainingProcessWaiting
	}
	eligible, err := trainingHandoffRecipient(ctx, q, ws, task)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, ErrTrainingProcessWaiting
	}
	return &h.TrainingHandoffEvidence, nil
}

// Lock order is shared with task linking and claim start.
func (s *TrainingProcessService) lockHandoffTask(ctx context.Context, ws, taskID, actor pgtype.UUID) (pgx.Tx, *db.Queries, db.AgentTaskQueue, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, nil, db.AgentTaskQueue{}, err
	}
	q := s.Queries.WithTx(tx)
	task, err := q.LockTrainingProcessTask(ctx, db.LockTrainingProcessTaskParams{WorkspaceID: ws, ID: taskID})
	if err == nil {
		_, err = q.LockStageReviewWorkspace(ctx, ws)
	}
	if err == nil {
		_, err = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, nil, task, err
	}
	return tx, q, task, nil
}

func (s *TrainingProcessService) CreateHandoff(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingHandoffInput) (TrainingHandoff, error) {
	var out TrainingHandoff
	taskID, err := util.ParseUUID(in.TaskID)
	op, opErr := util.ParseUUID(in.ClientToken)
	if err != nil || opErr != nil || in.ExpectedRevision <= 0 || len(in.NextWork) > 4000 || strings.TrimSpace(in.NextWork) == "" {
		return out, ErrOntologyExtractionInvalid
	}
	var sourceID pgtype.UUID
	if in.SourceTaskID != "" {
		sourceID, err = util.ParseUUID(in.SourceTaskID)
		if err != nil || sourceID == taskID {
			return out, ErrOntologyExtractionInvalid
		}
	}
	tx, q, task, err := s.lockHandoffTask(ctx, ws, taskID, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	p, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	if !p.CanEdit {
		return out, ErrStageReviewForbidden
	}
	prior, err := q.GetTrainingHandoffOperation(ctx, db.GetTrainingHandoffOperationParams{WorkspaceID: ws, OperationID: op})
	digest := extractionDigest(in)
	if err == nil {
		if prior.ProcessID != process || prior.TaskID != taskID || prior.RequestedBy != actor || prior.RequestDigest != digest {
			return out, ErrOntologyExtractionConflict
		}
		out, err = handoffFromRow(prior)
		if err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	taskProcess, err := trainingTaskProcess(ctx, q, ws, task)
	if err != nil {
		return out, err
	}
	g1 := handoffG1(p)
	if taskProcess != process || g1 == nil || p.Revision != in.ExpectedRevision || task.SquadID.String() != p.SquadID ||
		(task.Status != "queued" && task.Status != "deferred") {
		return out, ErrOntologyExtractionConflict
	}
	recipient := slices.IndexFunc(p.Roles, func(role TrainingProcessRole) bool { return role.AgentID == task.AgentID.String() })
	allowed, err := trainingHandoffRecipient(ctx, q, ws, task)
	if err != nil {
		return out, err
	}
	if recipient < 0 || !allowed {
		return out, ErrOntologyExtractionConflict
	}
	if sourceID.Valid {
		source, err := q.GetAgentTask(ctx, sourceID)
		if err != nil {
			return out, err
		}
		sourceProcess, err := trainingTaskProcess(ctx, q, ws, source)
		if err != nil {
			return out, err
		}
		if sourceProcess != process || source.SquadID != task.SquadID || source.AgentID == task.AgentID ||
			!slices.Contains([]string{"running", "completed", "failed", "cancelled"}, source.Status) {
			return out, ErrOntologyExtractionConflict
		}
	}
	latest, err := q.GetTrainingTaskHandoff(ctx, db.GetTrainingTaskHandoffParams{WorkspaceID: ws, TaskID: taskID})
	if err == nil {
		h, err := handoffFromRow(latest)
		if err != nil {
			return out, err
		}
		if (h.State == "offered" || h.State == "claimed") && handoffBasisCurrent(h.TrainingHandoffEvidence, p, task) {
			return out, ErrOntologyExtractionConflict
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	id := dbid.NewV7()
	evidence := TrainingHandoffEvidence{
		ID: id.String(), ProcessID: p.ID, ProcessRevision: p.Revision, Stage: p.Stage, ObjectiveDigest: p.ContentDigest,
		G1ReviewID: g1.ID, G1ApproverID: g1.Events[len(g1.Events)-1].ActorID, SquadID: p.SquadID,
		ExtractionID: p.ExtractionID, OntologyVersion: p.Version, OntologyDigest: p.OntologyDigest,
		ConsumerContract: p.ConsumerContract, ContractDigest: p.ContractDigest, RecipientRole: p.Roles[recipient],
		RecipientUserID: task.AccountableUserID.String(), AskedBy: actor.String(), TaskID: taskID.String(),
		SourceTaskID: in.SourceTaskID, NextWork: strings.TrimSpace(in.NextWork),
	}
	if task.IssueID.Valid {
		evidence.IssueID = task.IssueID.String()
	}
	row, err := q.CreateTrainingHandoff(ctx, db.CreateTrainingHandoffParams{
		WorkspaceID: ws, ProcessID: process, ID: id, TaskID: taskID, RequestedBy: actor,
		RecipientUserID: task.AccountableUserID, OperationID: op, RequestDigest: digest, Document: trainingJSON(evidence),
	})
	if err != nil {
		return out, err
	}
	out, err = handoffFromRow(row)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingProcessService) ListHandoffs(ctx context.Context, ws, process, actor, before pgtype.UUID) ([]TrainingHandoff, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	p, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListTrainingHandoffs(ctx, db.ListTrainingHandoffsParams{WorkspaceID: ws, ProcessID: process, BeforeID: before})
	if err != nil {
		return nil, err
	}
	items := make([]TrainingHandoff, 0, len(rows))
	for _, row := range rows {
		h, err := handoffFromRow(row)
		if err != nil {
			return nil, err
		}
		if row.State == "offered" || row.State == "claimed" {
			task, err := q.GetAgentTask(ctx, row.TaskID)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				h.BlockedReason = "task_unavailable"
			case err != nil:
				return nil, err
			case !handoffBasisCurrent(h.TrainingHandoffEvidence, p, task):
				h.BlockedReason = "basis_changed"
			default:
				eligible, err := trainingHandoffRecipient(ctx, q, ws, task)
				if err != nil {
					return nil, err
				}
				if !eligible {
					h.BlockedReason = "recipient_unavailable"
				}
			}
			h.CanDecide = row.State == "offered" && (task.Status == "queued" || task.Status == "deferred") &&
				(p.CanEdit || (row.RecipientUserID == actor && h.BlockedReason == ""))
		}
		items = append(items, h)
	}
	return items, tx.Commit(ctx)
}

func (s *TrainingProcessService) DecideHandoff(ctx context.Context, ws, process, handoff, actor pgtype.UUID, in TrainingHandoffDecision) (TrainingHandoff, error) {
	var out TrainingHandoff
	op, err := util.ParseUUID(in.ClientToken)
	next := map[string]string{"return": "returned", "reject": "rejected"}[in.Action]
	if err != nil || next == "" || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 4000 {
		return out, ErrOntologyExtractionInvalid
	}
	key := db.GetTrainingHandoffParams{WorkspaceID: ws, ProcessID: process, ID: handoff}
	initial, err := s.Queries.GetTrainingHandoff(ctx, key)
	if err != nil {
		return out, err
	}
	tx, q, task, err := s.lockHandoffTask(ctx, ws, initial.TaskID, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	p, err := s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	row, err := q.GetTrainingHandoff(ctx, key)
	if err != nil {
		return out, err
	}
	out, err = handoffFromRow(row)
	if err != nil {
		return out, err
	}
	if !p.CanEdit {
		allowed, err := trainingHandoffRecipient(ctx, q, ws, task)
		if err != nil {
			return out, err
		}
		if !allowed || row.RecipientUserID != actor || !handoffBasisCurrent(out.TrainingHandoffEvidence, p, task) {
			return out, ErrStageReviewForbidden
		}
	}
	prior, err := q.GetTrainingHandoffResolution(ctx, db.GetTrainingHandoffResolutionParams{WorkspaceID: ws, ResolutionOperationID: op})
	if err == nil {
		if prior.ID != handoff || prior.State != next || prior.ResolvedBy != actor || prior.ResolutionReason != in.Reason {
			return out, ErrOntologyExtractionConflict
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if row.State != "offered" || (task.Status != "queued" && task.Status != "deferred") {
		return out, ErrOntologyExtractionConflict
	}
	latest, err := q.GetTrainingTaskHandoff(ctx, db.GetTrainingTaskHandoffParams{WorkspaceID: ws, TaskID: task.ID})
	if err != nil {
		return out, err
	}
	if latest.ID != handoff {
		return out, ErrOntologyExtractionConflict
	}
	row, err = q.DecideTrainingHandoff(ctx, db.DecideTrainingHandoffParams{
		WorkspaceID: ws, ID: handoff, State: next, ResolvedBy: actor, ResolutionOperationID: op, ResolutionReason: in.Reason,
	})
	if err != nil {
		return out, err
	}
	out, err = handoffFromRow(row)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

type TrainingHandoffProgress struct {
	ProcessID     string `json:"process_id"`
	HandoffID     string `json:"handoff_id"`
	G1ReviewID    string `json:"g1_review_id"`
	DatasetDigest string `json:"dataset_digest,omitempty"`
	G2ReviewID    string `json:"g2_review_id,omitempty"`
	DatasetState  string `json:"dataset_state"`
	BlockedReason string `json:"blocked_reason,omitempty"`
}

func (s *TrainingDatasetService) RecoverHandoff(ctx context.Context, ws pgtype.UUID, task db.AgentTaskQueue, handoff TrainingHandoffEvidence) (TrainingHandoffProgress, error) {
	out := TrainingHandoffProgress{ProcessID: handoff.ProcessID, HandoffID: handoff.ID}
	actor := task.AccountableUserID
	process, err := util.ParseUUID(handoff.ProcessID)
	if err != nil {
		return out, ErrOntologyExtractionConflict
	}
	tx, q, liveTask, err := s.Processes.lockHandoffTask(ctx, ws, task.ID, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if liveTask.AgentID != task.AgentID || liveTask.DispatchedAt != task.DispatchedAt || liveTask.Attempt != task.Attempt ||
		(liveTask.Status != "dispatched" && liveTask.Status != "running") {
		return out, ErrTrainingProcessWaiting
	}
	_, live, err := s.Processes.resolveTask(ctx, q, ws, actor, liveTask)
	if err != nil {
		return out, err
	}
	if live == nil || live.Handoff == nil || live.Handoff.ID != handoff.ID {
		return out, ErrTrainingProcessWaiting
	}
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	out.G1ReviewID = live.Handoff.G1ReviewID
	dataset, err := s.view(ctx, q, ws, process, actor, p)
	if err != nil {
		return out, err
	}
	out.DatasetState, out.BlockedReason = dataset.State, dataset.BlockedReason
	if dataset.Current != nil {
		out.DatasetDigest = dataset.Current.ContentDigest
	}
	if dataset.State == "frozen" && out.DatasetDigest != "" {
		for _, review := range dataset.Reviews {
			if review.ContentDigest == out.DatasetDigest && review.State == "approved" {
				out.G2ReviewID = review.ID
				break
			}
		}
	}
	return out, tx.Commit(ctx)
}
