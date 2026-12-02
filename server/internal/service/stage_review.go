package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrStageReviewForbidden = errors.New("stage review requires an assigned human reviewer")

var StageReviewCheckpoints = []string{"G0", "G1", "G2", "G3", "G4", "G5"}

type StageReviewPolicy struct {
	Checkpoint  string   `json:"checkpoint"`
	Revision    int32    `json:"revision"`
	ReviewerIDs []string `json:"reviewer_ids"`
	EligibleIDs []string `json:"eligible_ids"`
}
type StageReviewPolicyInput struct {
	ExpectedRevision int32    `json:"expected_revision"`
	ReviewerIDs      []string `json:"reviewer_ids"`
}
type StageReviewDecision struct {
	Action        string `json:"action"`
	ContentDigest string `json:"content_digest"`
	ExpectedEvent int32  `json:"expected_event"`
	ClientToken   string `json:"client_token"`
	Reason        string `json:"reason"`
	Confirmed     bool   `json:"confirmed"`
}
type StageReviewEvent struct {
	Sequence    int32  `json:"sequence"`
	OperationID string `json:"operation_id"`
	ActorID     string `json:"actor_id"`
	Origin      string `json:"origin"`
	State       string `json:"state"`
	Reason      string `json:"reason"`
	CreatedAt   string `json:"created_at"`
}

// StageReviewService owns the shared G0-G5 responsibility and decision semantics.
// Subject services capture evidence and execute their exact operation in the same
// transaction as the human decision. They cannot manufacture an approval flag.
type StageReviewService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

func stageCheckpoint(value string) bool { return slices.Contains(StageReviewCheckpoints, value) }
func (s *StageReviewService) policy(ctx context.Context, q *db.Queries, ws pgtype.UUID, gate string) (StageReviewPolicy, error) {
	p := StageReviewPolicy{Checkpoint: gate, ReviewerIDs: []string{}, EligibleIDs: []string{}}
	row, err := q.GetStageReviewPolicy(ctx, db.GetStageReviewPolicyParams{WorkspaceID: ws, Checkpoint: gate})
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Revision = row.Revision
	for _, id := range row.ReviewerIds {
		p.ReviewerIDs = append(p.ReviewerIDs, id.String())
		if _, e := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: id}); e == nil {
			p.EligibleIDs = append(p.EligibleIDs, id.String())
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return p, e
		}
	}
	return p, nil
}
func (s *StageReviewService) Policies(ctx context.Context, ws pgtype.UUID) ([]StageReviewPolicy, error) {
	result := []StageReviewPolicy{}
	for _, gate := range StageReviewCheckpoints {
		p, err := s.policy(ctx, s.Queries, ws, gate)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, nil
}
func (s *StageReviewService) SetPolicy(ctx context.Context, ws, actor pgtype.UUID, gate string, input StageReviewPolicyInput) (StageReviewPolicy, error) {
	if !stageCheckpoint(gate) || input.ExpectedRevision < 0 || input.ExpectedRevision >= math.MaxInt32-1 || len(input.ReviewerIDs) > 100 {
		return StageReviewPolicy{}, ErrOntologyExtractionInvalid
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return StageReviewPolicy{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Queries.WithTx(tx)
	if _, err = q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return StageReviewPolicy{}, err
	}
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return StageReviewPolicy{}, err
	}
	if member.Role != "owner" && member.Role != "admin" {
		return StageReviewPolicy{}, ErrStageReviewForbidden
	}
	old, err := s.policy(ctx, q, ws, gate)
	if err != nil {
		return old, err
	}
	if old.Revision != input.ExpectedRevision {
		return old, ErrOntologyExtractionConflict
	}
	ids := []pgtype.UUID{}
	seen := map[string]bool{}
	for _, raw := range input.ReviewerIDs {
		id, e := util.ParseUUID(raw)
		if e != nil || seen[id.String()] {
			return old, ErrOntologyExtractionInvalid
		}
		seen[id.String()] = true
		if _, e = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: id}); e != nil {
			return old, e
		}
		ids = append(ids, id)
	}
	if _, err = q.CreateStageReviewPolicy(ctx, db.CreateStageReviewPolicyParams{WorkspaceID: ws, Checkpoint: gate, Revision: old.Revision + 1, ReviewerIds: ids, ChangedBy: actor}); err != nil {
		return old, err
	}
	result, err := s.policy(ctx, q, ws, gate)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}
func stageEvent(row db.StageReviewEvent) StageReviewEvent {
	return StageReviewEvent{row.Sequence, row.OperationID.String(), row.ActorID.String(), row.Origin, row.State, row.Reason, row.CreatedAt.Time.Format(time.RFC3339Nano)}
}
func appendStageEvent(ctx context.Context, q *db.Queries, row db.StageReview, sequence int32, actor, operation pgtype.UUID, origin, state, reason string) (db.StageReviewEvent, error) {
	return q.CreateStageReviewEvent(ctx, db.CreateStageReviewEventParams{WorkspaceID: row.WorkspaceID, ReviewID: row.ID, Sequence: sequence, ActorID: actor, OperationID: operation, Origin: origin, State: state, Reason: reason})
}
func newReviewUUID() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }

// refresh appends invalidation/expiry; history is never rewritten. Approved
// subjects remain pinned when a draft changes, but authority is rechecked.
func (s *StageReviewService) refresh(ctx context.Context, q *db.Queries, row db.StageReview, current bool, actor pgtype.UUID) ([]db.StageReviewEvent, StageReviewPolicy, error) {
	events, err := q.ListStageReviewEvents(ctx, db.ListStageReviewEventsParams{WorkspaceID: row.WorkspaceID, ReviewID: row.ID})
	if err != nil {
		return nil, StageReviewPolicy{}, err
	}
	policy, err := s.policy(ctx, q, row.WorkspaceID, row.Checkpoint)
	if err != nil {
		return nil, policy, err
	}
	if len(events) == 0 {
		return nil, policy, ErrOntologyExtractionInvalid
	}
	last := events[len(events)-1]
	state, reason := "", ""
	if last.State == "pending" || last.State == "approved" {
		if !time.Now().Before(row.ExpiresAt.Time) {
			state, reason = "expired", "The time-bounded review expired."
		} else if last.State == "pending" && (!current || policy.Revision != row.PolicyRevision) {
			state, reason = "invalidated", "The reviewed content or reviewer policy changed."
		} else if last.State == "approved" && !slices.Contains(policy.EligibleIDs, last.ActorID.String()) {
			state, reason = "invalidated", "The approving reviewer no longer has current authority."
		}
	}
	if state != "" {
		event, e := appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", state, reason)
		if e != nil {
			return nil, policy, e
		}
		events = append(events, event)
	}
	return events, policy, nil
}

// decide is shared by all checkpoints. Only the subject service can supply a
// current evidence check; callers cannot choose a target or change review scope.
func (s *StageReviewService) decide(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, input StageReviewDecision, current bool) (db.StageReviewEvent, error) {
	operation, err := util.ParseUUID(input.ClientToken)
	if err != nil || !input.Confirmed || len(strings.TrimSpace(input.Reason)) == 0 || len(input.Reason) > 4000 || input.ContentDigest != row.ContentDigest {
		return db.StageReviewEvent{}, ErrOntologyExtractionInvalid
	}
	events, policy, err := s.refresh(ctx, q, row, current, actor)
	if err != nil {
		return db.StageReviewEvent{}, err
	}
	last := events[len(events)-1]
	states := map[string]string{"approve": "approved", "return": "returned", "reject": "rejected", "revoke": "revoked"}
	target, ok := states[input.Action]
	if !ok {
		return last, ErrOntologyExtractionInvalid
	}
	if !slices.Contains(policy.EligibleIDs, actor.String()) {
		return last, ErrStageReviewForbidden
	}
	retry, e := q.FindStageReviewEventOperation(ctx, db.FindStageReviewEventOperationParams{WorkspaceID: row.WorkspaceID, OperationID: operation})
	if e == nil {
		if retry.ReviewID != row.ID || retry.ActorID != actor || retry.State != target || retry.Reason != input.Reason || retry.Sequence != input.ExpectedEvent+1 || last.State != retry.State {
			return last, ErrOntologyExtractionConflict
		}
		return retry, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return last, e
	}
	if last.Sequence != input.ExpectedEvent || target == "revoked" && last.State != "approved" || target != "revoked" && last.State != "pending" || target == "approved" && !current {
		return last, ErrOntologyExtractionConflict
	}
	return appendStageEvent(ctx, q, row, last.Sequence+1, actor, operation, "human", target, input.Reason)
}

// StageReviewBinding is the exact execution intent, supplied by the consuming
// business service rather than accepted as an authorization claim from a client.
type StageReviewBinding struct {
	Checkpoint        string
	SubjectType       string
	SubjectID         pgtype.UUID
	Action            string
	ContentDigest     string
	OntologyVersion   string
	ConnectorVersions []string
	TargetState       string
	Scope             map[string]string
}

// RequireApproval rechecks the authenticated consumer's membership, the exact
// business binding and the approving human's current eligibility. Callers must
// hold the workspace lock and check live subject evidence in this transaction.
func (s *StageReviewService) RequireApproval(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID, want StageReviewBinding) error {
	if _, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor}); err != nil {
		return err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return err
	}
	var connectors []string
	var scope map[string]string
	if json.Unmarshal(row.ConnectorVersions, &connectors) != nil || json.Unmarshal(row.Scope, &scope) != nil {
		return ErrOntologyExtractionInvalid
	}
	if row.Checkpoint != want.Checkpoint || row.SubjectType != want.SubjectType || row.SubjectID != want.SubjectID || row.Action != want.Action || row.ContentDigest != want.ContentDigest || row.OntologyVersion != want.OntologyVersion || row.TargetState != want.TargetState || extractionDigest(scope) != extractionDigest(want.Scope) || !slices.Equal(connectors, want.ConnectorVersions) {
		return ErrOntologyExtractionConflict
	}
	events, _, err := s.refresh(ctx, q, row, true, actor)
	if err != nil {
		return err
	}
	if events[len(events)-1].State != "approved" || events[len(events)-1].Origin != "human" {
		return ErrOntologyExtractionConflict
	}
	return nil
}
