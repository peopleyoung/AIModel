package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type TrainingAuthorizationScope struct {
	ProcessID      string          `json:"process_id"`
	Use            string          `json:"use"`
	DatasetDigest  string          `json:"dataset_digest"`
	OntologyDigest string          `json:"ontology_digest"`
	Inputs         []TrainingInput `json:"inputs"`
}

type TrainingAuthorizationDecision struct {
	ID               string                     `json:"id"`
	Scope            TrainingAuthorizationScope `json:"scope"`
	Digest           string                     `json:"scope_digest"`
	ActorID          string                     `json:"actor_id"`
	Reason           string                     `json:"reason"`
	CreatedAt        time.Time                  `json:"created_at"`
	RevokedAt        *time.Time                 `json:"revoked_at"`
	RevokedBy        string                     `json:"revoked_by"`
	RevocationReason string                     `json:"revocation_reason"`
}

type TrainingAuthorization struct {
	WorkspaceID  string                          `json:"workspace_id"`
	ProcessID    string                          `json:"process_id"`
	ScopeDigest  string                          `json:"scope_digest"`
	Scope        *TrainingAuthorizationScope     `json:"scope"`
	State        string                          `json:"state"`
	G2State      string                          `json:"g2_state"`
	CanAuthorize bool                            `json:"can_authorize"`
	CanRevoke    bool                            `json:"can_revoke"`
	Approval     *TrainingAuthorizationDecision  `json:"approval"`
	History      []TrainingAuthorizationDecision `json:"history"`
}

type TrainingAuthorizationInput struct {
	ScopeDigest string `json:"scope_digest"`
	ClientToken string `json:"client_token"`
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	Confirmed   bool   `json:"confirmed"`
}

func trainingAuthorizationDecision(row db.AssetTrainingApproval) (TrainingAuthorizationDecision, error) {
	out := TrainingAuthorizationDecision{ID: row.ID.String(), Digest: row.ScopeDigest.String, ActorID: row.ActorID.String(), Reason: row.Rationale, CreatedAt: row.CreatedAt.Time, RevokedBy: row.RevokedBy.String(), RevocationReason: row.RevocationReason.String}
	if row.RevokedAt.Valid {
		out.RevokedAt = &row.RevokedAt.Time
	}
	if json.Unmarshal(row.ScopeDocument, &out.Scope) != nil || extractionDigest(out.Scope) != out.Digest || out.Scope.ProcessID != row.ProcessID.String() {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func trainingAuthorizedRole(role string) bool {
	return role == "owner" || role == "admin"
}

func (s *TrainingDatasetService) trainingAuthorization(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID) (TrainingAuthorization, error) {
	out := TrainingAuthorization{WorkspaceID: ws.String(), ProcessID: process.String(), State: "inputs_required", History: []TrainingAuthorizationDecision{}}
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	data, err := s.view(ctx, q, ws, process, actor, p)
	if err != nil {
		return out, err
	}
	out.G2State = data.State
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return out, err
	}
	history, err := q.ListScopedTrainingApprovals(ctx, db.ListScopedTrainingApprovalsParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return out, err
	}
	for _, row := range history {
		decision, err := trainingAuthorizationDecision(row)
		if err != nil {
			return out, err
		}
		out.History = append(out.History, decision)
	}
	if data.Current == nil || len(data.Inputs) == 0 {
		return out, nil
	}
	scope := TrainingAuthorizationScope{ProcessID: process.String(), Use: "managed_training", DatasetDigest: data.Current.ContentDigest, OntologyDigest: p.OntologyDigest, Inputs: []TrainingInput{}}
	for _, input := range data.Inputs {
		scope.Inputs = append(scope.Inputs, input.TrainingInput)
	}
	out.Scope = &scope
	out.ScopeDigest = extractionDigest(scope)
	out.State = "awaiting_authorization"
	fixed := p.BlockedReason == "" && data.Current.ObjectiveDigest == p.ContentDigest
	for _, check := range data.Checks {
		if check.Code == "input_not_fixed" || check.Code == "unread_file" {
			fixed = false
		}
	}
	if !fixed {
		out.State = "inputs_unverified"
	}
	row, err := q.GetScopedTrainingApproval(ctx, db.GetScopedTrainingApprovalParams{WorkspaceID: ws, ProcessID: process, ScopeDigest: pgtype.Text{String: out.ScopeDigest, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		out.CanAuthorize = fixed && trainingAuthorizedRole(member.Role)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	approval, err := trainingAuthorizationDecision(row)
	if err != nil {
		return out, err
	}
	out.Approval = &approval
	if row.RevokedAt.Valid {
		out.State = "revoked"
		if !row.RevokedBy.Valid && row.RevocationReason.String == "authority_lost" {
			out.State = "invalidated"
		}
		out.CanAuthorize = fixed && trainingAuthorizedRole(member.Role)
		return out, nil
	}
	out.CanRevoke = trainingAuthorizedRole(member.Role)
	granter, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: row.ActorID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if err != nil || !trainingAuthorizedRole(granter.Role) || !fixed {
		out.State = "invalidated"
		return out, nil
	}
	out.State = "authorized"
	return out, nil
}

func (s *TrainingDatasetService) TrainingAuthorization(ctx context.Context, ws, process, actor pgtype.UUID) (TrainingAuthorization, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingAuthorization{}, err
	}
	defer tx.Rollback(ctx)
	out, err := s.trainingAuthorization(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) SetTrainingAuthorization(ctx context.Context, ws, process, actor pgtype.UUID, input TrainingAuthorizationInput) (TrainingAuthorization, error) {
	var out TrainingAuthorization
	op, err := util.ParseUUID(input.ClientToken)
	input.Reason = strings.TrimSpace(input.Reason)
	if err != nil || !assetSHA.MatchString(input.ScopeDigest) || !input.Confirmed || len(input.Reason) < 10 || len(input.Reason) > 2000 || (input.Action != "authorize" && input.Action != "revoke") {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil || !trainingAuthorizedRole(member.Role) {
		return out, ErrStageReviewForbidden
	}
	out, err = s.trainingAuthorization(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	retry, err := q.GetScopedTrainingApprovalOperation(ctx, db.GetScopedTrainingApprovalOperationParams{WorkspaceID: ws, ProcessID: process, AuthorizeOperationID: op})
	if err == nil {
		matches := input.Action == "authorize" && retry.AuthorizeOperationID == op && retry.ActorID == actor && retry.Rationale == input.Reason ||
			input.Action == "revoke" && retry.RevokeOperationID == op && retry.RevokedBy == actor && retry.RevocationReason.String == input.Reason
		if !matches || retry.ScopeDigest.String != input.ScopeDigest {
			return out, ErrOntologyExtractionConflict
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	digest := pgtype.Text{String: input.ScopeDigest, Valid: true}
	switch input.Action {
	case "authorize":
		if !out.CanAuthorize || input.ScopeDigest != out.ScopeDigest {
			return out, ErrOntologyExtractionConflict
		}
		dataset := out.Scope.Inputs[0]
		version, err := util.ParseUUID(dataset.VersionID)
		if err != nil {
			return out, ErrOntologyExtractionConflict
		}
		_, err = q.CreateScopedTrainingApproval(ctx, db.CreateScopedTrainingApprovalParams{ID: dbid.NewV7(), WorkspaceID: ws, VersionID: version, ManifestDigest: dataset.ManifestDigest, ActorID: actor, Rationale: input.Reason, ProcessID: process, ScopeDigest: digest, ScopeDocument: trainingJSON(out.Scope), AuthorizeOperationID: op})
		if err != nil {
			return out, err
		}
	case "revoke":
		row, err := q.GetScopedTrainingApproval(ctx, db.GetScopedTrainingApprovalParams{WorkspaceID: ws, ProcessID: process, ScopeDigest: digest})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && row.RevokedAt.Valid {
			return out, ErrOntologyExtractionConflict
		}
		if err != nil {
			return out, err
		}
		_, err = q.RevokeScopedTrainingApproval(ctx, db.RevokeScopedTrainingApprovalParams{WorkspaceID: ws, ID: row.ID, RevokedBy: actor, RevocationReason: pgtype.Text{String: input.Reason, Valid: true}, RevokeOperationID: op})
		if err != nil {
			return out, err
		}
	}
	out, err = s.trainingAuthorization(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
