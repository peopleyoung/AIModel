package service

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type TrainingMigrationRequest struct {
	ExpectedRevision int32  `json:"expected_revision"`
	TargetVersion    int32  `json:"target_version"`
	TargetDigest     string `json:"target_digest"`
}

type TrainingMigrationConfirmation struct {
	TrainingMigrationRequest
	PreviewDigest string `json:"preview_digest"`
	ClientToken   string `json:"client_token"`
	Reason        string `json:"reason"`
	Confirmed     bool   `json:"confirmed"`
}

type TrainingMigrationVersion struct {
	Version        int32  `json:"version"`
	ContentDigest  string `json:"content_digest"`
	ContractDigest string `json:"contract_digest"`
}

type TrainingMigrationRoleChange struct {
	BindingID         string                     `json:"binding_id"`
	AgentID           string                     `json:"agent_id"`
	Role              string                     `json:"role"`
	Revision          int32                      `json:"revision"`
	BeforeDigest      string                     `json:"before_digest"`
	DefinitionChanges []OntologyDefinitionChange `json:"definition_changes"`
	AfterDigest       string                     `json:"after_digest"`
	BeforeMappings    []OntologyBehaviorMapping  `json:"before_mappings"`
	AfterMappings     []OntologyBehaviorMapping  `json:"after_mappings"`
	Compatible        bool                       `json:"compatible"`
}

type trainingMigrationBasis struct {
	WorkspaceID  string                        `json:"workspace_id"`
	ProcessID    string                        `json:"process_id"`
	ExtractionID string                        `json:"extraction_id"`
	Revision     int32                         `json:"revision"`
	Source       TrainingMigrationVersion      `json:"source"`
	Target       TrainingMigrationVersion      `json:"target"`
	Changes      []OntologyDefinitionChange    `json:"changes"`
	Roles        []TrainingMigrationRoleChange `json:"roles"`
	Blockers     []string                      `json:"blockers"`
}

type TrainingMigrationPreview struct {
	trainingMigrationBasis
	Digest     string `json:"digest"`
	Compatible bool   `json:"compatible"`
	CanConfirm bool   `json:"can_confirm"`
}

type TrainingMigrationReceipt struct {
	SourceRevision int32                    `json:"source_revision"`
	Source         TrainingMigrationVersion `json:"source"`
	Target         TrainingMigrationVersion `json:"target"`
	PreviewDigest  string                   `json:"preview_digest"`
	OperationID    string                   `json:"operation_id"`
}

type trainingMigrationRole struct {
	current  OntologyRoleBinding
	input    OntologyRoleBindingInput
	consumer OntologyRoleConsumer
}

func validTrainingMigration(in TrainingMigrationRequest) bool {
	return in.ExpectedRevision > 0 && in.ExpectedRevision < math.MaxInt32 && in.TargetVersion > 0 && assetSHA.MatchString(in.TargetDigest)
}

func (s *TrainingProcessService) PreviewMigration(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingMigrationRequest) (TrainingMigrationPreview, error) {
	if !validTrainingMigration(in) {
		return TrainingMigrationPreview{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingMigrationPreview{}, err
	}
	defer tx.Rollback(ctx)
	preview, _, _, err := s.migrationPreview(ctx, q, ws, process, actor, in)
	if err != nil {
		return preview, err
	}
	return preview, tx.Commit(ctx)
}

func (s *TrainingProcessService) migrationPreview(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID, in TrainingMigrationRequest) (TrainingMigrationPreview, TrainingProcessRevision, []trainingMigrationRole, error) {
	preview := TrainingMigrationPreview{}
	row, err := q.LatestTrainingProcessRevision(ctx, db.LatestTrainingProcessRevisionParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return preview, TrainingProcessRevision{}, nil, err
	}
	p, err := trainingRevision(row)
	if err != nil {
		return preview, p, nil, err
	}
	if p.Revision != in.ExpectedRevision || in.TargetVersion <= p.Version {
		return preview, p, nil, ErrOntologyExtractionConflict
	}
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return preview, p, nil, err
	}
	extraction, err := util.ParseUUID(p.ExtractionID)
	if err != nil {
		return preview, p, nil, err
	}
	key := db.GetOntologyPublicationParams{WorkspaceID: ws, ExtractionID: extraction, Version: p.Version}
	prior, err := q.GetOntologyPublication(ctx, key)
	if err != nil {
		return preview, p, nil, err
	}
	before, err := s.publications().publicationView(ctx, q, prior, actor)
	if err != nil {
		return preview, p, nil, err
	}
	if before.ContentDigest != p.OntologyDigest || before.ConsumerContractDigest != p.ContractDigest {
		return preview, p, nil, ErrOntologyExtractionConflict
	}
	key.Version = in.TargetVersion
	target, err := q.GetOntologyPublication(ctx, key)
	if err != nil {
		return preview, p, nil, err
	}
	after, err := s.publications().publicationView(ctx, q, target, actor)
	if err != nil {
		return preview, p, nil, err
	}
	if after.ContentDigest != in.TargetDigest {
		return preview, p, nil, ErrOntologyExtractionConflict
	}
	preview.trainingMigrationBasis = trainingMigrationBasis{
		WorkspaceID: ws.String(), ProcessID: process.String(), ExtractionID: p.ExtractionID, Revision: p.Revision,
		Source:  TrainingMigrationVersion{before.Version, before.ContentDigest, before.ConsumerContractDigest},
		Target:  TrainingMigrationVersion{after.Version, after.ContentDigest, after.ConsumerContractDigest},
		Changes: publicationChanges(before.Elements, after.Elements), Roles: []TrainingMigrationRoleChange{}, Blockers: []string{},
	}
	if !after.Valid {
		preview.Blockers = append(preview.Blockers, "target_unavailable")
	}
	if before.ConsumerContract != after.ConsumerContract || before.ConsumerContractDigest != after.ConsumerContractDigest ||
		!slices.Equal(before.ConnectorVersions, after.ConnectorVersions) {
		preview.Blockers = append(preview.Blockers, "contract_changed")
	}

	pinned := make(map[string]OntologyRoleBinding, len(p.Roles))
	for _, role := range p.Roles {
		bindingID, err := util.ParseUUID(role.BindingID)
		if err != nil {
			return preview, p, nil, err
		}
		row, err := q.GetTrainingProcessRole(ctx, db.GetTrainingProcessRoleParams{WorkspaceID: ws, ID: bindingID})
		if err != nil {
			return preview, p, nil, err
		}
		binding, err := bindingFromRow(row)
		if err != nil {
			return preview, p, nil, err
		}
		if binding.State != "active" || binding.SquadID != p.SquadID || binding.AgentID != role.AgentID || binding.Revision != role.Revision ||
			binding.ConsumerDigest != role.ConsumerDigest || binding.Consumer.ContentDigest != before.ContentDigest {
			return preview, p, nil, ErrOntologyExtractionConflict
		}
		pinned[role.AgentID] = binding
	}
	bindings, err := q.ListOntologyRoleBindings(ctx, ws)
	if err != nil {
		return preview, p, nil, err
	}
	var roles []trainingMigrationRole
	for _, row := range bindings {
		if row.SquadID.String() != p.SquadID {
			continue
		}
		current, err := bindingFromRow(row)
		if err != nil {
			return preview, p, nil, err
		}
		previous, required := pinned[current.AgentID]
		if required {
			delete(pinned, current.AgentID)
			revoked, err := q.OntologyRoleBindingRevokedAfter(ctx, db.OntologyRoleBindingRevokedAfterParams{
				WorkspaceID: ws, SquadID: row.SquadID, AgentID: row.AgentID, Revision: previous.Revision,
			})
			if err != nil {
				return preview, p, nil, err
			}
			if revoked {
				preview.Blockers = append(preview.Blockers, "role_revoked")
			}
		} else {
			previous = current
		}
		if current.State != "active" {
			if required {
				preview.Blockers = append(preview.Blockers, "role_unavailable")
			}
			continue
		}
		move, compatible, err := s.migrationRole(ctx, q, ws, actor, previous, current, before, after)
		if err != nil {
			return preview, p, nil, err
		}
		if !compatible {
			preview.Blockers = append(preview.Blockers, "role_incompatible")
		}
		preview.Roles = append(preview.Roles, TrainingMigrationRoleChange{
			BindingID: current.ID, AgentID: current.AgentID, Role: current.Consumer.Role, Revision: current.Revision,
			BeforeDigest: previous.ConsumerDigest, AfterDigest: extractionDigest(move.consumer),
			DefinitionChanges: publicationChanges(previous.Consumer.Elements, move.consumer.Elements),
			BeforeMappings:    append([]OntologyBehaviorMapping{}, previous.Input.BehaviorMappings...),
			AfterMappings:     append([]OntologyBehaviorMapping{}, move.input.BehaviorMappings...), Compatible: compatible,
		})
		roles = append(roles, move)
	}
	if len(pinned) != 0 {
		preview.Blockers = append(preview.Blockers, "role_unavailable")
	}
	slices.Sort(preview.Blockers)
	preview.Blockers = slices.Compact(preview.Blockers)
	preview.Digest = extractionDigest(preview.trainingMigrationBasis)
	preview.Compatible = len(preview.Blockers) == 0
	preview.CanConfirm = preview.Compatible && (member.Role == "owner" || member.Role == "admin")
	return preview, p, roles, nil
}

func (s *TrainingProcessService) migrationRole(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, previous, current OntologyRoleBinding, before, after OntologyPublication) (trainingMigrationRole, bool, error) {
	move := trainingMigrationRole{current: current, input: current.Input}
	if current.Consumer.ExtractionID != before.ExtractionID ||
		(current.Consumer.ContentDigest != before.ContentDigest && current.Consumer.ContentDigest != after.ContentDigest) {
		return move, false, nil
	}
	move.input.Version, move.input.ContentDigest, move.input.ExpectedRevision = after.Version, after.ContentDigest, current.Revision
	if !after.Valid {
		return move, false, nil
	}
	consumer, err := (&OntologyBindingService{Queries: q}).preview(ctx, q, ws, actor, move.input)
	if OntologyBindingUnavailable(err) || errors.Is(err, ErrOntologyExtractionInvalid) {
		return move, false, nil
	}
	if err != nil {
		return move, false, err
	}
	move.consumer = consumer
	// A compatibility proof requires the same effective role, complete relation
	// closure and executable mappings. A different contract needs its own review.
	same := previous.Consumer
	same.Version, same.ContentDigest = consumer.Version, consumer.ContentDigest
	compatible := extractionDigest(same) == extractionDigest(consumer) &&
		slices.Equal(previous.Input.BehaviorMappings, move.input.BehaviorMappings) &&
		slices.Equal(previous.Input.ElementIDs, move.input.ElementIDs)
	if current.Consumer.ContentDigest == after.ContentDigest {
		compatible = compatible && current.ConsumerDigest == extractionDigest(consumer)
	}
	return move, compatible, nil
}

type TrainingMigrationResult struct {
	Process TrainingProcess          `json:"process"`
	Receipt TrainingMigrationReceipt `json:"receipt"`
}

func (s *TrainingProcessService) ConfirmMigration(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingMigrationConfirmation) (TrainingMigrationResult, error) {
	var out TrainingMigrationResult
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || !in.Confirmed || !validTrainingMigration(in.TrainingMigrationRequest) ||
		!assetSHA.MatchString(in.PreviewDigest) || !boundedEvaluationText(in.Reason, 4000) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return out, err
	}
	if member.Role != "owner" && member.Role != "admin" {
		return out, ErrStageReviewForbidden
	}
	inputDigest := extractionDigest(in)
	prior, err := q.FindTrainingProcessRevisionOperation(ctx, db.FindTrainingProcessRevisionOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.ProcessID != process || prior.ChangedBy != actor || prior.InputDigest != inputDigest {
			return out, ErrOntologyExtractionConflict
		}
		revision, err := trainingRevision(prior)
		if err != nil || revision.Migration == nil || revision.Migration.OperationID != op.String() {
			return out, ErrOntologyExtractionConflict
		}
		out.Receipt = *revision.Migration
		out.Process, err = s.view(ctx, q, ws, process, actor)
		if err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	preview, p, roles, err := s.migrationPreview(ctx, q, ws, process, actor, in.TrainingMigrationRequest)
	if err != nil {
		return out, err
	}
	if !preview.CanConfirm || preview.Digest != in.PreviewDigest {
		return out, ErrOntologyExtractionConflict
	}
	squad, err := util.ParseUUID(p.SquadID)
	if err != nil {
		return out, err
	}
	next := make(map[string]TrainingProcessRole, len(roles))
	for _, move := range roles {
		binding := move.current
		if binding.Consumer.ContentDigest != preview.Target.ContentDigest {
			agent, err := util.ParseUUID(binding.AgentID)
			if err != nil {
				return out, err
			}
			token := newReviewUUID()
			move.input.ClientToken = token.String()
			binding, err = insertOntologyRoleBinding(ctx, q, ws, squad, agent, actor, token,
				extractionDigest(move.input), move.input, move.consumer)
			if err != nil {
				return out, err
			}
		}
		next[binding.AgentID] = TrainingProcessRole{binding.ID, binding.Revision, binding.AgentID, binding.Consumer.Role, binding.ConsumerDigest}
	}
	for i, role := range p.Roles {
		replacement, ok := next[role.AgentID]
		if !ok {
			return out, ErrOntologyExtractionConflict
		}
		p.Roles[i] = replacement
	}
	p.Migration = &TrainingMigrationReceipt{p.Revision, preview.Source, preview.Target, in.PreviewDigest, op.String()}
	p.Revision++
	p.Version, p.OntologyDigest, p.ContractDigest = preview.Target.Version, preview.Target.ContentDigest, preview.Target.ContractDigest
	p.ChangedBy, p.CreatedAt, p.Reason = actor.String(), time.Now().UTC().Format(time.RFC3339Nano), strings.TrimSpace(in.Reason)
	p.ContentDigest = trainingObjectiveDigest(p)
	if _, err = q.CreateTrainingProcessRevision(ctx, db.CreateTrainingProcessRevisionParams{
		WorkspaceID: ws, ProcessID: process, Revision: p.Revision, OperationID: op, InputDigest: inputDigest,
		Document: trainingJSON(p), ChangedBy: actor,
	}); err != nil {
		return out, err
	}
	out.Receipt = *p.Migration
	out.Process, err = s.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
