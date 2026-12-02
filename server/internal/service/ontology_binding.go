package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const OntologyRoleContract = "multica-ontology-role/v1"

type OntologyRoleModule struct {
	Name       string   `json:"name"`
	ElementIDs []string `json:"element_ids"`
}

type OntologyRoleBindingInput struct {
	BehaviorMappings []OntologyBehaviorMapping `json:"behavior_mappings,omitempty"`
	SquadID          string                    `json:"squad_id"`
	AgentID          string                    `json:"agent_id"`
	ExtractionID     string                    `json:"extraction_id"`
	Version          int32                     `json:"version"`
	ContentDigest    string                    `json:"content_digest"`
	Role             string                    `json:"role"`
	ElementIDs       []string                  `json:"element_ids"`
	Modules          []OntologyRoleModule      `json:"modules"`
	State            string                    `json:"state"`
	ExpectedRevision int32                     `json:"expected_revision"`
	ClientToken      string                    `json:"client_token"`
}

// A role consumer contains only published definitions, never candidate review
// notes, source bytes, credentials, executable files or an authority claim.
type OntologyRoleConsumer struct {
	Contract          string                     `json:"contract"`
	WorkspaceID       string                     `json:"workspace_id"`
	SquadID           string                     `json:"squad_id"`
	AgentID           string                     `json:"agent_id"`
	ExtractionID      string                     `json:"extraction_id"`
	Version           int32                      `json:"version"`
	ContentDigest     string                     `json:"content_digest"`
	ContractDigest    string                     `json:"contract_digest"`
	Role              string                     `json:"role"`
	Modules           []OntologyRoleModule       `json:"modules"`
	Elements          []OntologyCandidateElement `json:"elements"`
	ConnectorVersions []string                   `json:"connector_versions"`
	ExecutionEnabled  bool                       `json:"execution_enabled"`
}

type OntologyRoleBinding struct {
	Execution      *OntologyExecutionPolicy `json:"execution,omitempty"`
	ID             string                   `json:"id"`
	WorkspaceID    string                   `json:"workspace_id"`
	SquadID        string                   `json:"squad_id"`
	AgentID        string                   `json:"agent_id"`
	Revision       int32                    `json:"revision"`
	State          string                   `json:"state"`
	Input          OntologyRoleBindingInput `json:"input"`
	Consumer       OntologyRoleConsumer     `json:"consumer"`
	ConsumerDigest string                   `json:"consumer_digest"`
	CreatedBy      string                   `json:"created_by"`
	CreatedAt      string                   `json:"created_at"`
	Usable         bool                     `json:"usable"`
	BlockedReason  string                   `json:"blocked_reason"`
}

type OntologyRunBinding struct {
	TrainingProcess *TrainingProcessContext  `json:"training_process,omitempty"`
	Execution       *OntologyExecutionPolicy `json:"execution,omitempty"`
	TaskID          string                   `json:"task_id"`
	Attempt         int32                    `json:"attempt"`
	DispatchedAt    string                   `json:"dispatched_at"`
	BindingID       string                   `json:"binding_id"`
	Revision        int32                    `json:"revision"`
	ConsumerDigest  string                   `json:"consumer_digest"`
	Consumer        OntologyRoleConsumer     `json:"consumer"`
}

type OntologyBindingService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

func OntologyConsumerDigest(c OntologyRoleConsumer) string { return extractionDigest(c) }

func (s *OntologyBindingService) publications() *OntologyPublicationService {
	return &OntologyPublicationService{Queries: s.Queries, TxStarter: s.TxStarter}
}

func buildOntologyRoleConsumer(ws string, input OntologyRoleBindingInput, publication OntologyPublication) (OntologyRoleConsumer, error) {
	c := OntologyRoleConsumer{Contract: OntologyRoleContract, WorkspaceID: ws, SquadID: input.SquadID, AgentID: input.AgentID,
		ExtractionID: input.ExtractionID, Version: input.Version, ContentDigest: input.ContentDigest,
		ContractDigest: publication.ConsumerContractDigest, Role: input.Role, Modules: input.Modules,
		Elements: []OntologyCandidateElement{}, ConnectorVersions: publication.ConnectorVersions}
	if publication.ConsumerContract != "multica-ontology-definitions/v1" || input.State != "active" ||
		len(strings.TrimSpace(input.Role)) == 0 || len(input.Role) > 80 || len(input.ElementIDs) == 0 || len(input.ElementIDs) > 2000 || len(input.Modules) > 32 {
		return c, ErrOntologyExtractionInvalid
	}
	selected := map[string]bool{}
	for _, id := range input.ElementIDs {
		selected[id] = true
	}
	names := map[string]bool{}
	for _, module := range input.Modules {
		if len(strings.TrimSpace(module.Name)) == 0 || len(module.Name) > 80 || names[module.Name] || len(module.ElementIDs) == 0 || len(module.ElementIDs) > 2000 {
			return c, ErrOntologyExtractionInvalid
		}
		names[module.Name] = true
		for _, id := range module.ElementIDs {
			selected[id] = true
		}
	}
	known := map[string]OntologyCandidateElement{}
	for _, e := range publication.Elements {
		known[e.ID] = e
		// All common object/state and rule definitions remain authoritative.
		if candidateKind(e.Section) == "object" || e.Section == "rules" {
			selected[e.ID] = true
		}
	}
	// Resolve the published relation closure without copying or overriding any
	// definition. IDs and digests retain their identity in the common version.
	for changed := true; changed; {
		changed = false
		for id := range selected {
			e, ok := known[id]
			if !ok {
				return c, ErrOntologyExtractionInvalid
			}
			for _, ref := range e.Relations {
				if !selected[ref.Target] {
					selected[ref.Target] = true
					changed = true
				}
			}
		}
	}
	for _, e := range publication.Elements {
		if selected[e.ID] {
			c.Elements = append(c.Elements, e)
		}
	}
	if c.Modules == nil {
		c.Modules = []OntologyRoleModule{}
	}
	if c.ConnectorVersions == nil {
		c.ConnectorVersions = []string{}
	}
	if err := validateOntologyMappings(input.BehaviorMappings, c); err != nil {
		return c, err
	}
	return c, nil
}

func bindingFromRow(row db.OntologyRoleBinding) (OntologyRoleBinding, error) {
	var b OntologyRoleBinding
	if err := json.Unmarshal(row.Document, &b); err != nil || b.ID != row.ID.String() || b.Revision != row.Revision || b.WorkspaceID != row.WorkspaceID.String() || b.SquadID != row.SquadID.String() || b.AgentID != row.AgentID.String() || b.ConsumerDigest != extractionDigest(b.Consumer) ||
		b.Consumer.Contract != OntologyRoleContract || b.Consumer.ExecutionEnabled ||
		b.Consumer.WorkspaceID != b.WorkspaceID || b.Consumer.SquadID != b.SquadID || b.Consumer.AgentID != b.AgentID ||
		b.Input.SquadID != b.SquadID || b.Input.AgentID != b.AgentID || b.Input.ExtractionID != b.Consumer.ExtractionID ||
		b.Input.Version != b.Consumer.Version || b.Input.ContentDigest != b.Consumer.ContentDigest || b.Input.Role != b.Consumer.Role ||
		b.Input.State != b.State || (b.State != "active" && b.State != "revoked") || b.Input.ExpectedRevision != b.Revision-1 ||
		extractionDigest(b.Input.Modules) != extractionDigest(b.Consumer.Modules) {
		return b, ErrOntologyExtractionConflict
	}
	b.Execution = ontologyExecutionPolicy(b)
	return b, nil
}

func (s *OntologyBindingService) preview(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, input OntologyRoleBindingInput) (OntologyRoleConsumer, error) {
	agent, e1 := util.ParseUUID(input.AgentID)
	squad, e2 := util.ParseUUID(input.SquadID)
	extraction, e3 := util.ParseUUID(input.ExtractionID)
	if e1 != nil || e2 != nil || e3 != nil || input.AgentID != agent.String() || input.SquadID != squad.String() || input.ExtractionID != extraction.String() || input.Version < 1 {
		return OntologyRoleConsumer{}, ErrOntologyExtractionInvalid
	}
	if _, err := q.OntologyBindingAgentInSquad(ctx, db.OntologyBindingAgentInSquadParams{WorkspaceID: ws, AgentID: agent, SquadID: squad}); err != nil {
		return OntologyRoleConsumer{}, err
	}
	publication, err := s.publications().RequirePublished(ctx, q, ws, extraction, actor, input.Version, input.ContentDigest)
	if err != nil {
		return OntologyRoleConsumer{}, err
	}
	return buildOntologyRoleConsumer(ws.String(), input, publication)
}

func (s *OntologyBindingService) Preview(ctx context.Context, ws, actor pgtype.UUID, input OntologyRoleBindingInput) (OntologyRoleConsumer, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return OntologyRoleConsumer{}, err
	}
	defer tx.Rollback(ctx)
	c, err := s.preview(ctx, q, ws, actor, input)
	if err != nil {
		return c, err
	}
	return c, tx.Commit(ctx)
}

func (s *OntologyBindingService) Save(ctx context.Context, ws, actor pgtype.UUID, input OntologyRoleBindingInput) (OntologyRoleBinding, error) {
	var b OntologyRoleBinding
	squad, e1 := util.ParseUUID(input.SquadID)
	agent, e2 := util.ParseUUID(input.AgentID)
	token, e3 := util.ParseUUID(input.ClientToken)
	if e1 != nil || e2 != nil || e3 != nil || input.SquadID != squad.String() || input.AgentID != agent.String() || input.ClientToken != token.String() || input.ExpectedRevision < 0 || (input.State != "active" && input.State != "revoked") {
		return b, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return b, err
	}
	defer tx.Rollback(ctx)
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil || (member.Role != "owner" && member.Role != "admin") {
		return b, ErrStageReviewForbidden
	}
	inputDigest := extractionDigest(input)
	previous, err := q.GetOntologyRoleBindingOperation(ctx, db.GetOntologyRoleBindingOperationParams{WorkspaceID: ws, ClientToken: token})
	if err == nil {
		if previous.InputDigest != inputDigest {
			return b, ErrOntologyExtractionConflict
		}
		b, err = bindingFromRow(previous)
		if err != nil {
			return b, err
		}
		latest, err := q.GetOntologyRoleBinding(ctx, db.GetOntologyRoleBindingParams{WorkspaceID: ws, SquadID: squad, AgentID: agent})
		if err != nil {
			return b, err
		}
		if latest.ID == previous.ID {
			if err := s.availability(ctx, q, ws, actor, &b); err != nil {
				return b, err
			}
		} else {
			b.BlockedReason = "binding_superseded"
		}
		return b, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return b, err
	}
	current, err := q.GetOntologyRoleBinding(ctx, db.GetOntologyRoleBindingParams{WorkspaceID: ws, SquadID: squad, AgentID: agent})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return b, err
	}
	if current.Revision != input.ExpectedRevision {
		return b, ErrOntologyExtractionConflict
	}
	if input.Modules == nil {
		input.Modules = []OntologyRoleModule{}
	}
	var consumer OntologyRoleConsumer
	if input.State == "revoked" {
		if current.Revision == 0 {
			return b, ErrOntologyExtractionConflict
		}
		old, err := bindingFromRow(current)
		if err != nil {
			return b, err
		}
		consumer = old.Consumer
		input = old.Input
		input.ExpectedRevision, input.ClientToken, input.State = current.Revision, token.String(), "revoked"
	} else {
		consumer, err = s.preview(ctx, q, ws, actor, input)
		if err != nil {
			return b, err
		}
		all, err := q.ListOntologyRoleBindings(ctx, ws)
		if err != nil {
			return b, err
		}
		for _, row := range all {
			other, err := bindingFromRow(row)
			if err != nil {
				return b, err
			}
			if other.SquadID == input.SquadID && other.AgentID != input.AgentID && other.State == "active" && (other.Consumer.ContentDigest != consumer.ContentDigest || other.Consumer.ExtractionID != consumer.ExtractionID || other.Consumer.Version != consumer.Version) {
				return b, ErrOntologyExtractionConflict
			}
		}
	}
	b, err = insertOntologyRoleBinding(ctx, q, ws, squad, agent, actor, token, inputDigest, input, consumer)
	if err != nil {
		return b, err
	}
	return b, tx.Commit(ctx)
}

func insertOntologyRoleBinding(ctx context.Context, q *db.Queries, ws, squad, agent, actor, token pgtype.UUID, inputDigest string, input OntologyRoleBindingInput, consumer OntologyRoleConsumer) (OntologyRoleBinding, error) {
	id := newReviewUUID()
	b := OntologyRoleBinding{ID: id.String(), WorkspaceID: ws.String(), SquadID: squad.String(), AgentID: agent.String(),
		Revision: input.ExpectedRevision + 1, State: input.State, Input: input, Consumer: consumer,
		ConsumerDigest: extractionDigest(consumer), CreatedBy: actor.String(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	b.Execution = ontologyExecutionPolicy(b)
	if _, err := q.InsertOntologyRoleBinding(ctx, db.InsertOntologyRoleBindingParams{
		ID: id, WorkspaceID: ws, SquadID: squad, AgentID: agent, Revision: b.Revision, ClientToken: token,
		InputDigest: inputDigest, Document: trainingJSON(b), CreatedBy: actor,
	}); err != nil {
		return b, err
	}
	b.Usable = input.State == "active"
	return b, nil
}

func (s *OntologyBindingService) List(ctx context.Context, ws, actor pgtype.UUID) ([]OntologyRoleBinding, error) {
	tx, q, err := s.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := q.ListOntologyRoleBindings(ctx, ws)
	if err != nil {
		return nil, err
	}
	result := []OntologyRoleBinding{}
	for _, row := range rows {
		b, err := bindingFromRow(row)
		if err != nil {
			return nil, err
		}
		if err := s.availability(ctx, q, ws, actor, &b); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, tx.Commit(ctx)
}

func (s *OntologyBindingService) availability(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, b *OntologyRoleBinding) error {
	b.Usable = false
	if b.State == "active" {
		_, err := s.preview(ctx, q, ws, actor, b.Input)
		if err != nil && !OntologyBindingUnavailable(err) {
			return err
		}
		b.Usable = err == nil
	}
	if !b.Usable {
		b.BlockedReason = "binding_or_publication_unavailable"
	}
	return nil
}

func OntologyBindingUnavailable(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrOntologyExtractionConflict) || errors.Is(err, ErrStageReviewForbidden) || errors.Is(err, ErrOntologyExtractionInvalid)
}

// Quick-create runs carry their authenticated enqueue context in JSON rather
// than the issue-task squad column. Both paths resolve through the same gate.
func ontologyTaskSquad(task db.AgentTaskQueue) (pgtype.UUID, error) {
	if task.SquadID.Valid {
		return task.SquadID, nil
	}
	if task.IssueID.Valid || task.ChatSessionID.Valid || task.AutopilotRunID.Valid {
		return pgtype.UUID{}, nil
	}
	var context QuickCreateContext
	if json.Unmarshal(task.Context, &context) != nil || context.Type != QuickCreateContextType || context.SquadID == "" {
		return pgtype.UUID{}, nil
	}
	id, err := util.ParseUUID(context.SquadID)
	if err != nil {
		return id, ErrOntologyExtractionInvalid
	}
	return id, nil
}

// ResolveRun is called with trusted task/workspace identity. A squad opts into
// required binding by its first persisted binding. No global agent fallback is
// used. Each dispatch pins its own immutable consumer and audit identity.
func (s *OntologyBindingService) ResolveRun(ctx context.Context, ws, actor pgtype.UUID, task db.AgentTaskQueue, pin bool) (*OntologyRunBinding, error) {
	squad, err := ontologyTaskSquad(task)
	if err != nil {
		return nil, err
	}
	task.SquadID = squad
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	if _, err := q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return nil, err
	}
	run, err := s.resolveRun(ctx, q, ws, actor, task, pin)
	if err != nil {
		return nil, err
	}
	return run, tx.Commit(ctx)
}

// The caller holds the workspace lock through task start when using this
// variant, so revocation and transition to running cannot pass each other.
func (s *OntologyBindingService) resolveRun(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, task db.AgentTaskQueue, pin bool) (*OntologyRunBinding, error) {
	squad, err := ontologyTaskSquad(task)
	if err != nil {
		return nil, err
	}
	pinned, process, err := (&TrainingProcessService{Queries: q, TxStarter: s.TxStarter}).resolveTask(ctx, q, ws, actor, task)
	if err != nil {
		return nil, err
	}
	if !squad.Valid {
		return nil, nil
	}
	task.SquadID = squad
	required, err := q.OntologySquadRequiresBinding(ctx, db.OntologySquadRequiresBindingParams{WorkspaceID: ws, SquadID: task.SquadID})
	if err != nil || !required {
		return nil, err
	}
	row, err := q.GetOntologyRoleBinding(ctx, db.GetOntologyRoleBindingParams{WorkspaceID: ws, SquadID: task.SquadID, AgentID: task.AgentID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOntologyExtractionConflict
	}
	if err != nil {
		return nil, err
	}
	b, err := bindingFromRow(row)
	if err != nil || b.State != "active" {
		return nil, ErrOntologyExtractionConflict
	}
	if pinned != nil {
		b = *pinned
	}
	if _, err = s.preview(ctx, q, ws, actor, b.Input); err != nil {
		return nil, err
	}
	if !task.DispatchedAt.Valid || !slices.Contains([]string{"dispatched", "waiting_local_directory", "running"}, task.Status) {
		return nil, ErrOntologyExtractionConflict
	}
	run := OntologyRunBinding{TaskID: task.ID.String(), Attempt: task.Attempt, DispatchedAt: task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano), BindingID: b.ID, Revision: b.Revision, ConsumerDigest: b.ConsumerDigest, Consumer: b.Consumer}
	run.TrainingProcess = process
	run.Execution = ontologyExecutionPolicy(b)
	old, err := q.GetOntologyRunBinding(ctx, db.GetOntologyRunBindingParams{WorkspaceID: ws, TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt})
	if err == nil {
		var previous OntologyRunBinding
		if json.Unmarshal(old.Document, &previous) != nil || previous.ConsumerDigest != extractionDigest(previous.Consumer) || extractionDigest(previous) != extractionDigest(run) {
			return nil, ErrOntologyExtractionConflict
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	} else if !pin {
		return nil, ErrOntologyExtractionConflict
	} else {
		encoded, err := json.Marshal(run)
		if err != nil {
			return nil, err
		}
		if err := q.InsertOntologyRunBinding(ctx, db.InsertOntologyRunBindingParams{WorkspaceID: ws, TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt, Document: encoded}); err != nil {
			return nil, err
		}
	}
	if pin && process != nil && process.Handoff != nil {
		id, err := util.ParseUUID(process.Handoff.ID)
		if err != nil {
			return nil, err
		}
		if err := q.ClaimTrainingHandoff(ctx, db.ClaimTrainingHandoffParams{
			WorkspaceID: ws, ID: id, ClaimAttempt: pgtype.Int4{Int32: task.Attempt, Valid: true}, ClaimDispatchedAt: task.DispatchedAt,
		}); err != nil {
			return nil, err
		}
	}
	return &run, nil
}

func (b OntologyRunBinding) Skill() AgentSkillData {
	content, _ := json.MarshalIndent(b, "", "  ")
	name := "ontology-role-" + b.ConsumerDigest[:12]
	skills, _ := BuildAgentSkillBundles([]AgentSkillData{{ID: b.BindingID, Source: "ontology", Name: name,
		Description: "Fixed business definitions for this run. Guidance and capability gaps do not grant tool or data permissions.",
		Content:     fmt.Sprintf("---\nname: %s\ndescription: Fixed business definitions for this run\n---\n\nUse the immutable role definitions in role.json. Rules are guidance; behavior execution requires separately authorized mappings. Never execute implementation declarations.\n", name),
		Files:       []AgentSkillFileData{{Path: "role.json", Content: string(content)}}}})
	return skills[0]
}
