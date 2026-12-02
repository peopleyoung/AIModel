package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrTrainingProcessWaiting = fmt.Errorf("training process requires a current G1 approval: %w", ErrOntologyExtractionConflict)

type TrainingObjective struct {
	Goal               string `json:"goal"`
	Scope              string `json:"scope"`
	SuccessCriteria    string `json:"success_criteria"`
	EvaluationProtocol string `json:"evaluation_protocol"`
}
type TrainingProcessInput struct {
	Name             string            `json:"name"`
	SquadID          string            `json:"squad_id"`
	OwnerID          string            `json:"owner_id"`
	BindingIDs       []string          `json:"binding_ids"`
	Objective        TrainingObjective `json:"objective"`
	ExpectedRevision int32             `json:"expected_revision"`
	ClientToken      string            `json:"client_token"`
	Reason           string            `json:"reason"`
}
type TrainingProcessRole struct {
	BindingID      string `json:"binding_id"`
	Revision       int32  `json:"revision"`
	AgentID        string `json:"agent_id"`
	Role           string `json:"role"`
	ConsumerDigest string `json:"consumer_digest"`
}
type TrainingProcessRevision struct {
	Migration        *TrainingMigrationReceipt `json:"migration,omitempty"`
	Revision         int32                     `json:"revision"`
	Name             string                    `json:"name"`
	OwnerID          string                    `json:"owner_id"`
	SquadID          string                    `json:"squad_id"`
	ExtractionID     string                    `json:"extraction_id"`
	Version          int32                     `json:"version"`
	OntologyDigest   string                    `json:"ontology_digest"`
	ConsumerContract string                    `json:"consumer_contract"`
	ContractDigest   string                    `json:"contract_digest"`
	Roles            []TrainingProcessRole     `json:"roles"`
	Objective        TrainingObjective         `json:"objective"`
	ContentDigest    string                    `json:"content_digest"`
	Reason           string                    `json:"reason"`
	ChangedBy        string                    `json:"changed_by"`
	CreatedAt        string                    `json:"created_at"`
}
type TrainingProcessReview struct {
	WorkspaceID        string                  `json:"workspace_id"`
	ProcessID          string                  `json:"process_id"`
	ID                 string                  `json:"id"`
	ContentDigest      string                  `json:"content_digest"`
	Revision           int32                   `json:"revision"`
	State              string                  `json:"state"`
	CanDecide          bool                    `json:"can_decide"`
	WaitingForReviewer bool                    `json:"waiting_for_reviewer"`
	ExpiresAt          string                  `json:"expires_at"`
	Evidence           TrainingProcessRevision `json:"evidence"`
	Events             []StageReviewEvent      `json:"events"`
}
type TrainingProcessTask struct {
	TaskID   string `json:"task_id"`
	IssueID  string `json:"issue_id"`
	AgentID  string `json:"agent_id"`
	Status   string `json:"status"`
	Attempt  int32  `json:"attempt"`
	LinkedBy string `json:"linked_by"`
}
type TrainingProcess struct {
	TrainingProcessRevision
	ID            string                  `json:"id"`
	WorkspaceID   string                  `json:"workspace_id"`
	Stage         string                  `json:"stage"`
	BlockedReason string                  `json:"blocked_reason"`
	CanEdit       bool                    `json:"can_edit"`
	Reviews       []TrainingProcessReview `json:"reviews"`
	Tasks         []TrainingProcessTask   `json:"tasks"`
}
type TrainingProcessReviewInput struct {
	ExpectedRevision int32  `json:"expected_revision"`
	ContentDigest    string `json:"content_digest"`
	ClientToken      string `json:"client_token"`
}
type TrainingProcessLinkInput struct {
	TaskID           string `json:"task_id"`
	ExpectedRevision int32  `json:"expected_revision"`
	ClientToken      string `json:"client_token"`
}
type TrainingProcessContext struct {
	Handoff       *TrainingHandoffEvidence `json:"handoff,omitempty"`
	Objective     TrainingObjective        `json:"objective"`
	ID            string                   `json:"id"`
	ContentDigest string                   `json:"content_digest"`
}
type TrainingProcessService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

func (s *TrainingProcessService) publications() *OntologyPublicationService {
	return &OntologyPublicationService{Queries: s.Queries, TxStarter: s.TxStarter}
}
func (s *TrainingProcessService) reviews() *StageReviewService {
	return &StageReviewService{Queries: s.Queries, TxStarter: s.TxStarter}
}
func trainingObjectiveDigest(v TrainingProcessRevision) string {
	return extractionDigest(struct {
		Objective                                        TrainingObjective
		SquadID, ExtractionID                            string
		Version                                          int32
		OntologyDigest, ConsumerContract, ContractDigest string
		Roles                                            []TrainingProcessRole
	}{v.Objective, v.SquadID, v.ExtractionID, v.Version, v.OntologyDigest, v.ConsumerContract, v.ContractDigest, v.Roles})
}
func trainingRevision(row db.TrainingProcessRevision) (TrainingProcessRevision, error) {
	var v TrainingProcessRevision
	if json.Unmarshal(row.Document, &v) != nil || v.Revision != row.Revision || v.ContentDigest != trainingObjectiveDigest(v) {
		return v, ErrOntologyExtractionConflict
	}
	return v, nil
}
func trainingInputValid(input TrainingProcessInput) bool {
	for _, v := range []string{input.Name, input.Reason, input.Objective.Goal, input.Objective.Scope, input.Objective.SuccessCriteria, input.Objective.EvaluationProtocol} {
		if len(strings.TrimSpace(v)) == 0 || len(v) > 8000 {
			return false
		}
	}
	return len(input.Name) <= 160 && input.ExpectedRevision >= 0 && input.ExpectedRevision < math.MaxInt32-1 && len(input.BindingIDs) > 0 && len(input.BindingIDs) <= 100
}
func (s *TrainingProcessService) canEdit(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, v TrainingProcessRevision) (bool, error) {
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	return err == nil && (member.Role == "owner" || member.Role == "admin" || actor.String() == v.OwnerID), err
}
func (s *TrainingProcessService) pin(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, input TrainingProcessInput) (TrainingProcessRevision, error) {
	v := TrainingProcessRevision{Name: input.Name, OwnerID: input.OwnerID, SquadID: input.SquadID, Objective: input.Objective, Roles: []TrainingProcessRole{}, Reason: input.Reason, ChangedBy: actor.String(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	owner, e := util.ParseUUID(input.OwnerID)
	if e != nil || owner.String() != input.OwnerID {
		return v, ErrOntologyExtractionInvalid
	}
	if _, e = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: owner}); e != nil {
		return v, e
	}
	seen := map[string]bool{}
	for _, raw := range input.BindingIDs {
		id, err := util.ParseUUID(raw)
		if err != nil || id.String() != raw || seen[id.String()] {
			return v, ErrOntologyExtractionInvalid
		}
		seen[id.String()] = true
		row, err := q.GetTrainingProcessRole(ctx, db.GetTrainingProcessRoleParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return v, err
		}
		b, err := bindingFromRow(row)
		if err != nil {
			return v, err
		}
		latest, err := q.GetOntologyRoleBinding(ctx, db.GetOntologyRoleBindingParams{WorkspaceID: ws, SquadID: row.SquadID, AgentID: row.AgentID})
		if err != nil {
			return v, err
		}
		if b.State != "active" || b.SquadID != input.SquadID || latest.ID != row.ID {
			return v, ErrOntologyExtractionConflict
		}
		if _, err = (&OntologyBindingService{Queries: q}).preview(ctx, q, ws, actor, b.Input); err != nil {
			return v, err
		}
		if len(v.Roles) == 0 {
			v.ExtractionID = b.Consumer.ExtractionID
			v.Version = b.Consumer.Version
			v.OntologyDigest = b.Consumer.ContentDigest
			v.ConsumerContract = b.Consumer.Contract
			v.ContractDigest = b.Consumer.ContractDigest
		} else if v.ExtractionID != b.Consumer.ExtractionID || v.Version != b.Consumer.Version || v.OntologyDigest != b.Consumer.ContentDigest || v.ContractDigest != b.Consumer.ContractDigest {
			return v, ErrOntologyExtractionConflict
		}
		v.Roles = append(v.Roles, TrainingProcessRole{b.ID, b.Revision, b.AgentID, b.Consumer.Role, b.ConsumerDigest})
	}
	slices.SortFunc(v.Roles, func(a, b TrainingProcessRole) int { return strings.Compare(a.AgentID, b.AgentID) })
	v.ContentDigest = trainingObjectiveDigest(v)
	return v, nil
}
func (s *TrainingProcessService) Save(ctx context.Context, ws, id, actor pgtype.UUID, input TrainingProcessInput) (TrainingProcess, error) {
	if !trainingInputValid(input) {
		return TrainingProcess{}, ErrOntologyExtractionInvalid
	}
	token, err := util.ParseUUID(input.ClientToken)
	if err != nil {
		return TrainingProcess{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingProcess{}, err
	}
	defer tx.Rollback(ctx)
	digest := extractionDigest(input)
	if !id.Valid {
		if input.ExpectedRevision != 0 {
			return TrainingProcess{}, ErrOntologyExtractionInvalid
		}
		old, e := q.FindTrainingProcessOperation(ctx, db.FindTrainingProcessOperationParams{WorkspaceID: ws, ClientToken: token})
		if e == nil {
			if old.InputDigest != digest || old.CreatedBy != actor {
				return TrainingProcess{}, ErrOntologyExtractionConflict
			}
			view, e := s.view(ctx, q, ws, old.ID, actor)
			if e != nil {
				return view, e
			}
			return view, tx.Commit(ctx)
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return TrainingProcess{}, e
		}
		created, err := s.create(ctx, q, ws, actor, input, token, digest)
		if err != nil {
			return created, err
		}
		return created, tx.Commit(ctx)
	}
	row, e := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: id})
	if e != nil {
		return TrainingProcess{}, e
	}
	v, e := trainingRevision(row)
	if e != nil {
		return TrainingProcess{}, e
	}
	allowed, e := s.canEdit(ctx, q, ws, actor, v)
	if e != nil {
		return TrainingProcess{}, e
	}
	if !allowed {
		return TrainingProcess{}, ErrStageReviewForbidden
	}
	retry, e := q.FindTrainingProcessRevisionOperation(ctx, db.FindTrainingProcessRevisionOperationParams{WorkspaceID: ws, OperationID: token})
	if e == nil {
		if retry.ProcessID != id || retry.InputDigest != digest || retry.ChangedBy != actor {
			return TrainingProcess{}, ErrOntologyExtractionConflict
		}
		view, e := s.view(ctx, q, ws, id, actor)
		if e != nil {
			return view, e
		}
		return view, tx.Commit(ctx)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return TrainingProcess{}, e
	}
	if input.ExpectedRevision != v.Revision || input.SquadID != v.SquadID || len(input.BindingIDs) != len(v.Roles) {
		return TrainingProcess{}, ErrOntologyExtractionConflict
	}
	for _, role := range v.Roles {
		if !slices.Contains(input.BindingIDs, role.BindingID) {
			return TrainingProcess{}, ErrOntologyExtractionConflict
		}
	}
	owner, e := util.ParseUUID(input.OwnerID)
	if e != nil {
		return TrainingProcess{}, ErrOntologyExtractionInvalid
	}
	if _, e = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: owner}); e != nil {
		return TrainingProcess{}, e
	}
	v.Name = input.Name
	v.OwnerID = input.OwnerID
	incoming, e := incomingTrainingIteration(ctx, q, ws, id)
	if e != nil {
		return TrainingProcess{}, e
	}
	if incoming != nil && input.Objective.EvaluationProtocol != incoming.TestBasis.Protocol {
		return TrainingProcess{}, ErrOntologyExtractionConflict
	}
	v.Objective = input.Objective
	v.Migration = nil
	v.Reason = input.Reason
	v.ChangedBy = actor.String()
	v.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	v.ContentDigest = trainingObjectiveDigest(v)
	v.Revision = input.ExpectedRevision + 1
	document, _ := json.Marshal(v)
	if _, err = q.CreateTrainingProcessRevision(ctx, db.CreateTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: id, Revision: v.Revision, OperationID: token, InputDigest: digest, Document: document, ChangedBy: actor}); err != nil {
		return TrainingProcess{}, err
	}
	result, err := s.view(ctx, q, ws, id, actor)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// create shares the same pinning and revision write with confirmed successors.
func (s *TrainingProcessService) create(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, input TrainingProcessInput, token pgtype.UUID, digest string) (TrainingProcess, error) {
	v, err := s.pin(ctx, q, ws, actor, input)
	if err != nil {
		return TrainingProcess{}, err
	}
	id := newReviewUUID()
	squad, err := util.ParseUUID(input.SquadID)
	if err != nil {
		return TrainingProcess{}, ErrOntologyExtractionInvalid
	}
	if _, err = q.CreateTrainingProcess(ctx, db.CreateTrainingProcessParams{
		ID: id, WorkspaceID: ws, SquadID: squad, CreatedBy: actor, ClientToken: token, InputDigest: digest,
	}); err != nil {
		return TrainingProcess{}, err
	}
	v.Revision = 1
	if _, err = q.CreateTrainingProcessRevision(ctx, db.CreateTrainingProcessRevisionParams{
		WorkspaceID: ws, ProcessID: id, Revision: v.Revision, OperationID: token, InputDigest: digest, Document: trainingJSON(v), ChangedBy: actor,
	}); err != nil {
		return TrainingProcess{}, err
	}
	return s.view(ctx, q, ws, id, actor)
}

func (s *TrainingProcessService) liveRoles(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, v TrainingProcessRevision) (map[string]OntologyRoleBinding, error) {
	result := map[string]OntologyRoleBinding{}
	for _, role := range v.Roles {
		id, err := util.ParseUUID(role.BindingID)
		if err != nil {
			return nil, err
		}
		row, err := q.GetTrainingProcessRole(ctx, db.GetTrainingProcessRoleParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return nil, err
		}
		b, err := bindingFromRow(row)
		if err != nil {
			return nil, err
		}
		latest, err := q.GetOntologyRoleBinding(ctx, db.GetOntologyRoleBindingParams{WorkspaceID: ws, SquadID: row.SquadID, AgentID: row.AgentID})
		if err != nil {
			return nil, err
		}
		current, err := bindingFromRow(latest)
		if err != nil {
			return nil, err
		}
		if current.State != "active" || b.State != "active" || b.ConsumerDigest != role.ConsumerDigest || b.Consumer.ContentDigest != v.OntologyDigest || b.Revision != role.Revision || b.SquadID != v.SquadID {
			return nil, ErrOntologyExtractionConflict
		}
		revoked, err := q.OntologyRoleBindingRevokedAfter(ctx, db.OntologyRoleBindingRevokedAfterParams{
			WorkspaceID: ws, SquadID: row.SquadID, AgentID: row.AgentID, Revision: row.Revision,
		})
		if err != nil {
			return nil, err
		}
		if revoked {
			return nil, ErrOntologyExtractionConflict
		}
		if _, err = (&OntologyBindingService{Queries: q}).preview(ctx, q, ws, actor, b.Input); err != nil {
			return nil, err
		}
		result[role.AgentID] = b
	}
	return result, nil
}
func (s *TrainingProcessService) reviewBasisBlocker(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, v TrainingProcessRevision) (string, error) {
	if _, err := s.liveRoles(ctx, q, ws, actor, v); err != nil {
		if OntologyBindingUnavailable(err) {
			return "binding_or_publication_unavailable", nil
		}
		return "", err
	}
	owner, err := util.ParseUUID(v.OwnerID)
	if err != nil {
		return "", err
	}
	_, err = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return "owner_unavailable", nil
	}
	return "", err
}

func (s *TrainingProcessService) reviewView(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, digest, blocker string) (TrainingProcessReview, error) {
	var evidence TrainingProcessRevision
	if json.Unmarshal(row.Document, &evidence) != nil || evidence.ContentDigest != row.ContentDigest || trainingObjectiveDigest(evidence) != row.ContentDigest {
		return TrainingProcessReview{}, ErrOntologyExtractionConflict
	}
	current := row.ContentDigest == digest && blocker == ""
	events, policy, err := s.reviews().refresh(ctx, q, row, current, actor)
	if err != nil {
		return TrainingProcessReview{}, err
	}
	last := events[len(events)-1]
	// A changed G1 objective invalidates its authority, while retaining the full
	// original evidence. Metadata-only revisions deliberately preserve approval.
	if !current && last.State == "approved" {
		reason := "The training objectives or their fixed ontology and role bindings changed."
		if row.ContentDigest == digest {
			reason = "The fixed ontology, role bindings or responsible member are no longer available."
		}
		e, err := appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", "invalidated", reason)
		if err != nil {
			return TrainingProcessReview{}, err
		}
		events = append(events, e)
		last = e
	}
	view := TrainingProcessReview{WorkspaceID: row.WorkspaceID.String(), ProcessID: row.SubjectID.String(), ID: row.ID.String(), ContentDigest: row.ContentDigest, Revision: evidence.Revision, State: last.State, CanDecide: slices.Contains(policy.EligibleIDs, actor.String()) && (last.State == "pending" || last.State == "approved"), WaitingForReviewer: len(policy.EligibleIDs) == 0, ExpiresAt: row.ExpiresAt.Time.UTC().Format(time.RFC3339Nano), Evidence: evidence, Events: []StageReviewEvent{}}
	for _, event := range events {
		view.Events = append(view.Events, stageEvent(event))
	}
	return view, nil
}
func (s *TrainingProcessService) reviewRows(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) ([]db.StageReview, error) {
	return q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "training_process", SubjectID: id, BeforeTime: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}, BeforeID: pgtype.UUID{Bytes: [16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}, Valid: true}, Limit: 26})
}
func (s *TrainingProcessService) view(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID) (TrainingProcess, error) {
	row, err := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: id})
	if err != nil {
		return TrainingProcess{}, err
	}
	v, err := trainingRevision(row)
	if err != nil {
		return TrainingProcess{}, err
	}
	result := TrainingProcess{TrainingProcessRevision: v, ID: id.String(), WorkspaceID: ws.String(), Stage: "objectives", BlockedReason: "g1_not_requested", Reviews: []TrainingProcessReview{}, Tasks: []TrainingProcessTask{}}
	result.CanEdit, err = s.canEdit(ctx, q, ws, actor, v)
	if err != nil {
		return result, err
	}
	blocker, err := s.reviewBasisBlocker(ctx, q, ws, actor, v)
	if err != nil {
		return result, err
	}
	reviews, err := s.reviewRows(ctx, q, ws, id)
	if err != nil {
		return result, err
	}
	for _, review := range reviews {
		view, e := s.reviewView(ctx, q, review, actor, v.ContentDigest, blocker)
		if e != nil {
			return result, e
		}
		result.Reviews = append(result.Reviews, view)
	}
	// Only the latest review of the current objective can grant progression;
	// a newer refusal or revocation must never revive an older approval.
	for _, review := range result.Reviews {
		if review.ContentDigest == v.ContentDigest {
			result.BlockedReason = "g1_" + review.State
			if review.State == "approved" {
				result.Stage = "data_preparation"
				result.BlockedReason = ""
			}
			break
		}
	}
	if result.BlockedReason == "g1_not_requested" && len(result.Reviews) > 0 && result.Reviews[0].State == "invalidated" {
		result.BlockedReason = "g1_invalidated"
	}
	if blocker != "" {
		result.Stage = "objectives"
		result.BlockedReason = blocker
	}
	tasks, err := q.ListTrainingProcessTasks(ctx, db.ListTrainingProcessTasksParams{WorkspaceID: ws, ProcessID: id})
	if err != nil {
		return result, err
	}
	for _, task := range tasks {
		issue := ""
		if task.IssueID.Valid {
			issue = task.IssueID.String()
		}
		result.Tasks = append(result.Tasks, TrainingProcessTask{task.ID.String(), issue, task.AgentID.String(), task.Status, task.Attempt, task.LinkedBy.String()})
	}
	return result, nil
}
func (s *TrainingProcessService) Get(ctx context.Context, ws, id, actor pgtype.UUID) (TrainingProcess, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingProcess{}, err
	}
	defer tx.Rollback(ctx)
	v, err := s.view(ctx, q, ws, id, actor)
	if err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}
func (s *TrainingProcessService) List(ctx context.Context, ws, actor, before pgtype.UUID) ([]TrainingProcess, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := q.ListTrainingProcesses(ctx, db.ListTrainingProcessesParams{WorkspaceID: ws, BeforeID: before})
	if err != nil {
		return nil, err
	}
	items := []TrainingProcess{}
	for _, row := range rows {
		v, e := s.view(ctx, q, ws, row.ID, actor)
		if e != nil {
			return nil, e
		}
		items = append(items, v)
	}
	return items, tx.Commit(ctx)
}
func (s *TrainingProcessService) Request(ctx context.Context, ws, id, actor pgtype.UUID, input TrainingProcessReviewInput) (TrainingProcessReview, error) {
	operation, err := util.ParseUUID(input.ClientToken)
	if err != nil {
		return TrainingProcessReview{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingProcessReview{}, err
	}
	defer tx.Rollback(ctx)
	process, err := s.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingProcessReview{}, err
	}
	if !process.CanEdit {
		return TrainingProcessReview{}, ErrStageReviewForbidden
	}
	if input.ExpectedRevision != process.Revision || input.ContentDigest != process.ContentDigest {
		return TrainingProcessReview{}, ErrOntologyExtractionConflict
	}
	if process.BlockedReason == "binding_or_publication_unavailable" || process.BlockedReason == "owner_unavailable" {
		return TrainingProcessReview{}, ErrOntologyExtractionConflict
	}
	retry, e := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: operation})
	if e == nil {
		if retry.SubjectType != "training_process" || retry.SubjectID != id || retry.ContentDigest != input.ContentDigest || retry.RequestedBy != actor {
			return TrainingProcessReview{}, ErrOntologyExtractionConflict
		}
		v, e := s.reviewView(ctx, q, retry, actor, process.ContentDigest, "")
		if e != nil {
			return v, e
		}
		return v, tx.Commit(ctx)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return TrainingProcessReview{}, e
	}
	for _, r := range process.Reviews {
		if r.ContentDigest == process.ContentDigest && (r.State == "pending" || r.State == "approved") {
			return TrainingProcessReview{}, ErrOntologyExtractionConflict
		}
	}
	policy, err := s.reviews().policy(ctx, q, ws, "G1")
	if err != nil {
		return TrainingProcessReview{}, err
	}
	document, _ := json.Marshal(process.TrainingProcessRevision)
	scope, _ := json.Marshal(map[string]string{"workspace_id": ws.String(), "process_id": id.String(), "squad_id": process.SquadID})
	row, err := q.CreateStageReview(ctx, db.CreateStageReviewParams{WorkspaceID: ws, ID: newReviewUUID(), OperationID: operation, Checkpoint: "G1", SubjectType: "training_process", SubjectID: id, Action: "accept_objectives", ContentDigest: process.ContentDigest, OntologyVersion: process.OntologyDigest, ConnectorVersions: []byte("[]"), TargetState: "data_preparation", Scope: scope, PolicyRevision: policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true}, Document: document})
	if err != nil {
		return TrainingProcessReview{}, err
	}
	if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested G1 review of exact objectives and evaluation protocol."); err != nil {
		return TrainingProcessReview{}, err
	}
	v, err := s.reviewView(ctx, q, row, actor, process.ContentDigest, "")
	if err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}
func (s *TrainingProcessService) Decide(ctx context.Context, ws, id, reviewID, actor pgtype.UUID, input StageReviewDecision) (TrainingProcessReview, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingProcessReview{}, err
	}
	defer tx.Rollback(ctx)
	process, err := s.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingProcessReview{}, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: reviewID})
	if err != nil {
		return TrainingProcessReview{}, err
	}
	if row.SubjectType != "training_process" || row.SubjectID != id || row.Checkpoint != "G1" {
		return TrainingProcessReview{}, pgx.ErrNoRows
	}
	basisUnavailable := process.BlockedReason == "binding_or_publication_unavailable" || process.BlockedReason == "owner_unavailable"
	_, err = s.reviews().decide(ctx, q, row, actor, input, row.ContentDigest == process.ContentDigest && !basisUnavailable)
	if err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if e := tx.Commit(ctx); e != nil {
				return TrainingProcessReview{}, e
			}
		}
		return TrainingProcessReview{}, err
	}
	v, err := s.reviewView(ctx, q, row, actor, process.ContentDigest, "")
	if err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}
func (s *TrainingProcessService) History(ctx context.Context, ws, id, actor pgtype.UUID, before int32) ([]TrainingProcessRevision, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = q.GetTrainingProcess(ctx, db.GetTrainingProcessParams{WorkspaceID: ws, ID: id}); err != nil {
		return nil, err
	}
	rows, err := q.ListTrainingProcessRevisions(ctx, db.ListTrainingProcessRevisionsParams{WorkspaceID: ws, ProcessID: id, Revision: before})
	if err != nil {
		return nil, err
	}
	items := []TrainingProcessRevision{}
	for _, row := range rows {
		v, e := trainingRevision(row)
		if e != nil {
			return nil, e
		}
		items = append(items, v)
	}
	return items, tx.Commit(ctx)
}

func (s *TrainingProcessService) LinkTask(ctx context.Context, ws, id, actor pgtype.UUID, input TrainingProcessLinkInput) (TrainingProcess, error) {
	taskID, e1 := util.ParseUUID(input.TaskID)
	operation, e2 := util.ParseUUID(input.ClientToken)
	if e1 != nil || e2 != nil {
		return TrainingProcess{}, ErrOntologyExtractionInvalid
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return TrainingProcess{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	// Match claim/start lock ordering: task first, then workspace.
	task, err := q.LockTrainingProcessTask(ctx, db.LockTrainingProcessTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		return TrainingProcess{}, err
	}
	if _, err = q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return TrainingProcess{}, err
	}
	process, err := s.view(ctx, q, ws, id, actor)
	if err != nil {
		return process, err
	}
	if !process.CanEdit {
		return process, ErrStageReviewForbidden
	}
	previous, e := q.FindTrainingProcessTaskOperation(ctx, db.FindTrainingProcessTaskOperationParams{WorkspaceID: ws, OperationID: operation})
	if e == nil {
		if previous.ProcessID != id || previous.TaskID != taskID || previous.LinkedBy != actor || previous.InputDigest != extractionDigest(input) {
			return process, ErrOntologyExtractionConflict
		}
		return process, tx.Commit(ctx)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return process, e
	}
	if input.ExpectedRevision != process.Revision || task.Status != "queued" || task.SquadID.String() != process.SquadID {
		return process, ErrOntologyExtractionConflict
	}
	roles, err := s.liveRoles(ctx, q, ws, actor, process.TrainingProcessRevision)
	if err != nil {
		return process, err
	}
	if _, ok := roles[task.AgentID.String()]; !ok {
		return process, ErrOntologyExtractionConflict
	}
	if task.IssueID.Valid {
		issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: ws})
		if err != nil {
			return process, err
		}
		if issue.WorkspaceID != ws {
			return process, pgx.ErrNoRows
		}
		previous, e := q.GetTrainingProcessIssue(ctx, db.GetTrainingProcessIssueParams{WorkspaceID: ws, IssueID: task.IssueID})
		if e == nil && previous.ProcessID != id {
			return process, ErrOntologyExtractionConflict
		}
		if errors.Is(e, pgx.ErrNoRows) {
			active, e := q.TrainingIssueHasActiveRuns(ctx, task.IssueID)
			if e != nil {
				return process, e
			}
			if active {
				return process, ErrOntologyExtractionConflict
			}
			if e = q.LinkTrainingProcessIssue(ctx, db.LinkTrainingProcessIssueParams{WorkspaceID: ws, IssueID: task.IssueID, ProcessID: id, LinkedBy: actor}); e != nil {
				return process, e
			}
		} else if e != nil {
			return process, e
		}
	}
	if _, err = q.GetTrainingProcessTask(ctx, db.GetTrainingProcessTaskParams{WorkspaceID: ws, TaskID: taskID}); err == nil {
		return process, ErrOntologyExtractionConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return process, err
	}
	_, err = q.LinkTrainingProcessTask(ctx, db.LinkTrainingProcessTaskParams{WorkspaceID: ws, ProcessID: id, TaskID: taskID, OperationID: operation, LinkedBy: actor, InputDigest: extractionDigest(input)})
	if err != nil {
		return process, err
	}
	process, err = s.view(ctx, q, ws, id, actor)
	if err != nil {
		return process, err
	}
	return process, tx.Commit(ctx)
}

// trainingTaskProcess derives the process only from existing task or issue links.
func trainingTaskProcess(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue) (pgtype.UUID, error) {
	link, err := q.GetTrainingProcessTask(ctx, db.GetTrainingProcessTaskParams{WorkspaceID: ws, TaskID: task.ID})
	if !errors.Is(err, pgx.ErrNoRows) {
		return link.ProcessID, err
	}
	if !task.IssueID.Valid {
		return pgtype.UUID{}, nil
	}
	issueLink, err := q.GetTrainingProcessIssue(ctx, db.GetTrainingProcessIssueParams{WorkspaceID: ws, IssueID: task.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	return issueLink.ProcessID, err
}

// resolveTask is used at claim, start and authorized tool calls.
func (s *TrainingProcessService) resolveTask(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, task db.AgentTaskQueue) (*OntologyRoleBinding, *TrainingProcessContext, error) {
	processID, err := trainingTaskProcess(ctx, q, ws, task)
	if err != nil || !processID.Valid {
		return nil, nil, err
	}

	process, err := s.view(ctx, q, ws, processID, actor)
	if err != nil {
		return nil, nil, err
	}
	if process.Stage != "data_preparation" || process.BlockedReason != "" || task.SquadID.String() != process.SquadID {
		return nil, nil, ErrTrainingProcessWaiting
	}
	roles, err := s.liveRoles(ctx, q, ws, actor, process.TrainingProcessRevision)
	if err != nil {
		return nil, nil, err
	}
	b, ok := roles[task.AgentID.String()]
	if !ok {
		return nil, nil, ErrTrainingProcessWaiting
	}
	handoff, err := activeTrainingHandoff(ctx, q, ws, task, process, b)
	if err != nil {
		return nil, nil, err
	}
	return &b, &TrainingProcessContext{ID: process.ID, ContentDigest: process.ContentDigest, Objective: process.Objective, Handoff: handoff}, nil
}

func (s *TrainingProcessService) ReviewHistory(ctx context.Context, ws, id, actor pgtype.UUID, before time.Time, beforeID pgtype.UUID) ([]TrainingProcessReview, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	current, err := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: id})
	if err != nil {
		return nil, err
	}
	v, err := trainingRevision(current)
	if err != nil {
		return nil, err
	}
	blocker, err := s.reviewBasisBlocker(ctx, q, ws, actor, v)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "training_process", SubjectID: id, BeforeTime: pgtype.Timestamptz{Time: before, Valid: true}, BeforeID: beforeID, Limit: 26})
	if err != nil {
		return nil, err
	}
	items := []TrainingProcessReview{}
	for _, row := range rows {
		item, e := s.reviewView(ctx, q, row, actor, v.ContentDigest, blocker)
		if e != nil {
			return nil, e
		}
		items = append(items, item)
	}
	return items, tx.Commit(ctx)
}
