package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

var ErrOntologyExtractionInvalid = errors.New("invalid extraction input")
var ErrOntologyExtractionConflict = errors.New("extraction changed")
var ErrOntologyExtractionHumanRequired = errors.New("human extraction review required")

type OntologySourceReference struct {
	MaterialID string `json:"material_id"`
	Revision   int32  `json:"revision"`
	SHA256     string `json:"sha256,omitempty"`
}
type OntologyExtractionInput struct {
	ClientToken string                    `json:"client_token"`
	Sources     []OntologySourceReference `json:"sources"`
}
type OntologyDecision struct {
	ActorKind   string          `json:"actor_kind,omitempty"`
	CardID      string          `json:"card_id"`
	Revision    int             `json:"revision"`
	InputDigest string          `json:"input_digest"`
	Answer      json.RawMessage `json:"answer"`
	Reason      string          `json:"reason"`
	Evidence    []string        `json:"evidence"`
	ActorID     string          `json:"actor_id"`
	CreatedAt   string          `json:"created_at"`
}
type OntologyReviewProposal struct {
	ID       string           `json:"id"`
	Decision OntologyDecision `json:"decision"`
}
type OntologyExtractionDocument struct {
	nuwa.ExtractionReport
	Decisions      []OntologyDecision      `json:"decisions"`
	PendingAnswer  *OntologyDecision       `json:"-"`
	ReviewProposal *OntologyReviewProposal `json:"review_proposal,omitempty"`
}

// Pending commands are stored separately from the public response, so a retry
// never depends on the lifetime of the HTTP request or the owning agent run.
type ontologyExtractionStored struct {
	Document      OntologyExtractionDocument `json:"document"`
	PendingAnswer *OntologyDecision          `json:"pending_answer,omitempty"`
}
type OntologyExtraction struct {
	ID          string                    `json:"id"`
	WorkspaceID string                    `json:"workspace_id"`
	TaskID      string                    `json:"task_id"`
	BuildID     string                    `json:"build_id"`
	InputDigest string                    `json:"input_digest"`
	Sources     []OntologySourceReference `json:"sources"`
	State       string                    `json:"state"`
	CreatedAt   string                    `json:"created_at"`
	OntologyExtractionDocument
}
type OntologyExtractionService struct {
	Queries   *db.Queries
	TxStarter TxStarter
	Engine    nuwa.ExtractionEngine
}

func extractionDigest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// JSONB can reorder nested object keys. Compare decoded answers so an exact
// retry remains idempotent after persistence without rounding large numbers.
func extractionAnswerDigest(raw json.RawMessage) string {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return ""
	}
	return extractionDigest(value)
}
func extractionDocument(row db.OntologyExtraction) (ontologyExtractionStored, error) {
	var d ontologyExtractionStored
	err := json.Unmarshal(row.Document, &d)
	return d, err
}
func extractionDTO(row db.OntologyExtraction) (OntologyExtraction, error) {
	d, err := extractionDocument(row)
	if err != nil {
		return OntologyExtraction{}, err
	}
	var sources []OntologySourceReference
	if err = json.Unmarshal(row.Sources, &sources); err != nil {
		return OntologyExtraction{}, err
	}
	if d.Document.Cards == nil {
		d.Document.Cards = []nuwa.ExtractionCard{}
	}
	if d.Document.Stages == nil {
		d.Document.Stages = []nuwa.ExtractionStage{}
	}
	if d.Document.Decisions == nil {
		d.Document.Decisions = []OntologyDecision{}
	}
	if d.Document.Artifacts == nil {
		d.Document.Artifacts = []nuwa.ExtractionArtifact{}
	}
	if d.Document.Gaps == nil {
		d.Document.Gaps = []string{}
	}
	return OntologyExtraction{ID: row.ID.String(), WorkspaceID: row.WorkspaceID.String(), TaskID: uuidOrEmpty(row.TaskID), BuildID: row.BuildID.String(), InputDigest: row.InputDigest, Sources: sources, State: row.State, CreatedAt: row.CreatedAt.Time.Format(time.RFC3339Nano), OntologyExtractionDocument: d.Document}, nil
}
func uuidOrEmpty(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return id.String()
}

func (s *OntologyExtractionService) Create(ctx context.Context, ws, actor, task pgtype.UUID, canMaintain bool, input OntologyExtractionInput) (OntologyExtraction, error) {
	token, err := util.ParseUUID(input.ClientToken)
	if err != nil || len(input.Sources) == 0 || len(input.Sources) > 16 {
		return OntologyExtraction{}, ErrOntologyExtractionInvalid
	}
	refs := append([]OntologySourceReference(nil), input.Sources...)
	for i := range refs {
		id, err := util.ParseUUID(refs[i].MaterialID)
		if err != nil || refs[i].Revision < 1 || refs[i].SHA256 != "" {
			return OntologyExtraction{}, ErrOntologyExtractionInvalid
		}
		refs[i].MaterialID = util.UUIDToString(id)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].MaterialID < refs[j].MaterialID })
	for i := 1; i < len(refs); i++ {
		if refs[i].MaterialID == refs[i-1].MaterialID {
			return OntologyExtraction{}, ErrOntologyExtractionInvalid
		}
	}
	// Check retries before looking up new revisions: changed retry payloads cannot
	// turn an unavailable new source into an apparently fresh submission.
	existing, err := s.Queries.FindOntologyExtractionRetry(ctx, db.FindOntologyExtractionRetryParams{WorkspaceID: ws, CreatedBy: actor, ClientToken: token})
	if err == nil {
		var old []OntologySourceReference
		if json.Unmarshal(existing.Sources, &old) != nil {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		for i := range old {
			old[i].SHA256 = ""
		}
		if extractionDigest(old) != extractionDigest(refs) || existing.TaskID != task {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		return extractionDTO(existing)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return OntologyExtraction{}, err
	}
	sources, err := s.SourcesForAccess(ctx, ws, refs, canMaintain)
	if err != nil {
		return OntologyExtraction{}, err
	}
	for i := range refs {
		refs[i].SHA256 = sources[i].SHA256
	}
	digest := extractionDigest(refs)
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	buildID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	state, operation := "queued", "submit"
	report := nuwa.ExtractionReport{EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1", Cards: []nuwa.ExtractionCard{}, Stages: []nuwa.ExtractionStage{}}
	if s.Engine == nil {
		state, operation = "blocked", ""
		report.ErrorCode = "managed_component_not_configured"
	}
	document, _ := json.Marshal(ontologyExtractionStored{Document: OntologyExtractionDocument{ExtractionReport: report, Decisions: []OntologyDecision{}}})
	sourcesJSON, _ := json.Marshal(refs)
	row, err := s.Queries.CreateOntologyExtraction(ctx, db.CreateOntologyExtractionParams{ID: id, BuildID: buildID, WorkspaceID: ws, CreatedBy: actor, TaskID: task, ClientToken: token, InputDigest: digest, Sources: sourcesJSON, State: state, Document: document, Operation: operation, OperationID: pgtype.UUID{Bytes: uuid.New(), Valid: true}})
	if err != nil {
		return OntologyExtraction{}, err
	}
	if row.InputDigest != digest || row.TaskID != task {
		return OntologyExtraction{}, ErrOntologyExtractionConflict
	}
	return extractionDTO(row)
}
func (s *OntologyExtractionService) Get(ctx context.Context, ws, id pgtype.UUID) (OntologyExtraction, error) {
	row, err := s.Queries.GetOntologyExtraction(ctx, db.GetOntologyExtractionParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return OntologyExtraction{}, err
	}
	return extractionDTO(row)
}
func (s *OntologyExtractionService) List(ctx context.Context, ws pgtype.UUID) ([]OntologyExtraction, error) {
	rows, err := s.Queries.ListOntologyExtractions(ctx, ws)
	if err != nil {
		return nil, err
	}
	out := make([]OntologyExtraction, 0, len(rows))
	for _, row := range rows {
		item, err := extractionDTO(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}
func (s *OntologyExtractionService) Command(ctx context.Context, ws, id pgtype.UUID, action string, answer *OntologyDecision) (OntologyExtraction, error) {
	return s.command(ctx, ws, id, action, answer, "")
}

func (s *OntologyExtractionService) ConfirmReview(ctx context.Context, ws, id pgtype.UUID, proposalID string, actor OntologyDecision) (OntologyExtraction, error) {
	return s.command(ctx, ws, id, "answer", &actor, proposalID)
}

func (s *OntologyExtractionService) command(ctx context.Context, ws, id pgtype.UUID, action string, answer *OntologyDecision, proposalID string) (OntologyExtraction, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return OntologyExtraction{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	row, err := q.LockOntologyExtraction(ctx, db.LockOntologyExtractionParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return OntologyExtraction{}, err
	}
	stored, err := extractionDocument(row)
	if err != nil {
		return OntologyExtraction{}, err
	}
	d := &stored.Document
	state, op := row.State, action
	if proposalID != "" {
		proposal := d.ReviewProposal
		if proposal == nil || proposal.ID != proposalID || answer == nil || answer.ActorKind != "member" {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		decision := proposal.Decision
		decision.ActorKind, decision.ActorID, decision.CreatedAt = answer.ActorKind, answer.ActorID, answer.CreatedAt
		answer = &decision
	}
	switch action {
	case "answer", "propose":
		if answer == nil || answer.InputDigest != row.InputDigest || !validStructuredAnswer(answer.Answer) || len(answer.Answer) > 128<<10 || strings.TrimSpace(answer.Reason) == "" || len(answer.Reason) > 4000 || len(answer.Evidence) == 0 || len(answer.Evidence) > 16 {
			return OntologyExtraction{}, ErrOntologyExtractionInvalid
		}
		for _, e := range answer.Evidence {
			if len(e) > 200 || !validExtractionEvidence(row.Sources, e) {
				return OntologyExtraction{}, ErrOntologyExtractionInvalid
			}
		}
		for _, old := range d.Decisions {
			if old.CardID == answer.CardID && old.Revision == answer.Revision {
				if extractionAnswerDigest(old.Answer) == extractionAnswerDigest(answer.Answer) && old.Reason == answer.Reason && extractionDigest(old.Evidence) == extractionDigest(answer.Evidence) {
					return extractionDTO(row)
				}
				return OntologyExtraction{}, ErrOntologyExtractionConflict
			}
		}
		if stored.PendingAnswer != nil {
			pending := stored.PendingAnswer
			if pending.CardID == answer.CardID && pending.Revision == answer.Revision && extractionAnswerDigest(pending.Answer) == extractionAnswerDigest(answer.Answer) && pending.Reason == answer.Reason && extractionDigest(pending.Evidence) == extractionDigest(answer.Evidence) {
				return extractionDTO(row)
			}
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		if row.State != "waiting_for_answer" || row.Operation != "" {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		found := false
		for _, card := range d.Cards {
			if card.ID == answer.CardID && card.Revision == answer.Revision && card.InputDigest == answer.InputDigest {
				if action == "answer" && card.Kind == "human_review" && answer.ActorKind != "member" {
					return OntologyExtraction{}, ErrOntologyExtractionHumanRequired
				}
				if action == "propose" {
					if card.Kind != "human_review" || answer.ActorKind != "task" || !validOntologyReviewProposal(card.Expect, answer.Answer) {
						return OntologyExtraction{}, ErrOntologyExtractionInvalid
					}
				}
				found = true
			}
		}
		if !found {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		if action == "propose" {
			d.ReviewProposal = &OntologyReviewProposal{ID: uuid.NewString(), Decision: *answer}
			op = ""
		} else {
			stored.PendingAnswer = answer
			state = "queued"
		}
	case "cancel":
		if row.State == "cancelled" {
			return extractionDTO(row)
		}
		if row.State == "candidate_ready" {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		state = "cancel_requested"
		if s.Engine == nil && row.Operation == "" {
			state = "cancelled"
			op = ""
		}
	case "resume":
		if row.State == "candidate_ready" || row.State == "cancelled" || row.State == "cancel_requested" {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		if row.LeaseUntil.Valid && row.LeaseUntil.Time.After(time.Now()) {
			return extractionDTO(row)
		}
		// Always reconcile the existing engine job first. Never start another job.
		op = "query"
		state = "queued"
	case "build":
		if (row.State != "answered" && row.State != "blocked") || row.Operation != "" || len(d.Cards) > 0 || stored.PendingAnswer != nil {
			return OntologyExtraction{}, ErrOntologyExtractionConflict
		}
		state = "queued"
	default:
		return OntologyExtraction{}, ErrOntologyExtractionInvalid
	}
	d.ErrorCode = ""
	if s.Engine == nil && op != "" {
		state = "blocked"
		op = ""
		d.ErrorCode = "managed_component_not_configured"
	}
	raw, _ := json.Marshal(stored)
	row, err = q.SaveOntologyExtraction(ctx, db.SaveOntologyExtractionParams{WorkspaceID: ws, ID: id, State: state, Document: raw, Operation: op, OperationID: pgtype.UUID{Bytes: uuid.New(), Valid: true}})
	if err != nil {
		return OntologyExtraction{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return OntologyExtraction{}, err
	}
	return extractionDTO(row)
}
func validOntologyReviewProposal(expect, answer json.RawMessage) bool {
	var schema jsonschema.Schema
	var value any
	if json.Unmarshal(expect, &schema) != nil || json.Unmarshal(answer, &value) != nil {
		return false
	}
	resolved, err := schema.Resolve(nil)
	return err == nil && resolved.Validate(value) == nil
}

func validExtractionEvidence(raw []byte, evidence string) bool {
	var refs []OntologySourceReference
	if json.Unmarshal(raw, &refs) != nil {
		return false
	}
	for _, ref := range refs {
		if evidence == ref.MaterialID+"@"+intString(ref.Revision)+"#"+ref.SHA256 {
			return true
		}
	}
	return false
}

func validStructuredAnswer(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &object) == nil && object != nil
}

// SourcesForAccess checks the current head and the exact historical revision on
// every read, answer and worker dispatch. Sharing a result never shares sources.
func (s *OntologyExtractionService) SourcesForAccess(ctx context.Context, ws pgtype.UUID, refs []OntologySourceReference, canMaintain bool) ([]nuwa.ExtractionSource, error) {
	materials := OntologySourceMaterialService{Queries: s.Queries, TxStarter: s.TxStarter}
	result := make([]nuwa.ExtractionSource, 0, len(refs))
	total := 0
	for _, ref := range refs {
		id, err := util.ParseUUID(ref.MaterialID)
		if err != nil || ref.Revision < 1 {
			return nil, ErrOntologyExtractionInvalid
		}
		head, err := materials.Get(ctx, ws, id)
		if err != nil {
			return nil, err
		}
		revision, err := materials.GetRevision(ctx, ws, id, ref.Revision)
		if err != nil {
			return nil, err
		}
		allowed := func(scope string) bool { return scope == "workspace" || canMaintain && scope == "maintainers" }
		if !allowed(head.AccessScope) || !allowed(revision.AccessScope) {
			return nil, pgx.ErrNoRows
		}
		if ref.SHA256 != "" && revision.SHA256 != ref.SHA256 {
			return nil, ErrOntologyExtractionConflict
		}
		total += len(revision.Content)
		if total > 4<<20 {
			return nil, ErrOntologyExtractionInvalid
		}
		result = append(result, nuwa.ExtractionSource{
			ID:   ref.MaterialID + "@" + intString(ref.Revision) + "#" + revision.SHA256,
			Name: revision.Name, Content: revision.Content, SHA256: revision.SHA256,
			MaterialType: revision.MaterialType, CodeNature: revision.CodeNature,
			OriginalSource: revision.OriginalSource, SourceVersion: revision.SourceVersion,
		})
	}
	return result, nil
}

// Tick claims one persisted command. Process timeouts leave the same job unknown;
// only a query may decide whether it is safe to resume that job.
func (s *OntologyExtractionService) Tick(ctx context.Context) (int, error) {
	if s.Engine == nil {
		return 0, nil
	}
	row, err := s.Queries.ClaimOntologyExtraction(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	stored, err := extractionDocument(row)
	if err != nil {
		return 0, err
	}
	finish := func(state, op, code string) (int, error) {
		stored.Document.ErrorCode = code
		raw, _ := json.Marshal(stored)
		n, err := s.Queries.FinishOntologyExtractionOperation(ctx, db.FinishOntologyExtractionOperationParams{WorkspaceID: row.WorkspaceID, ID: row.ID, OperationID: row.OperationID, State: state, Document: raw, Operation: op})
		return int(n), err
	}
	member, err := s.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: row.WorkspaceID, UserID: row.CreatedBy})
	if err != nil {
		return finish("blocked", "", "source_access_revoked")
	}
	var refs []OntologySourceReference
	if json.Unmarshal(row.Sources, &refs) != nil {
		return finish("blocked", "", "invalid_saved_input")
	}
	sources, err := s.SourcesForAccess(ctx, row.WorkspaceID, refs, !row.TaskID.Valid && (member.Role == "owner" || member.Role == "admin"))
	if err != nil {
		return finish("blocked", "", "source_access_revoked")
	}
	if row.TaskID.Valid {
		task, e := s.Queries.GetAgentTaskStatus(ctx, row.TaskID)
		if e != nil || task.WorkspaceID != row.WorkspaceID {
			return finish("blocked", "", "task_access_revoked")
		}
	}
	if pending := stored.PendingAnswer; row.Operation != "cancel" && pending != nil && pending.ActorKind == "member" {
		actor, parseErr := util.ParseUUID(pending.ActorID)
		if parseErr != nil {
			return finish("blocked", "", "reviewer_access_revoked")
		}
		reviewer, memberErr := s.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: row.WorkspaceID, UserID: actor})
		if memberErr != nil {
			return finish("blocked", "", "reviewer_access_revoked")
		}
		if _, accessErr := s.SourcesForAccess(ctx, row.WorkspaceID, refs, reviewer.Role == "owner" || reviewer.Role == "admin"); accessErr != nil {
			return finish("blocked", "", "reviewer_access_revoked")
		}
	}
	input := nuwa.ExtractionRequest{Action: row.Operation, ID: row.ID.String(), WorkspaceID: row.WorkspaceID.String(), BuildID: row.BuildID.String(), OperationID: row.OperationID.String(), InputDigest: row.InputDigest, Sources: sources}
	if stored.PendingAnswer != nil && row.Operation != "cancel" {
		input.Answer, _ = json.Marshal(stored.PendingAnswer)
	}
	report, err := s.Engine.Call(ctx, input)
	if err != nil {
		return finish("unknown", "", "external_state_unknown")
	}
	if !validExtractionReport(report, row.InputDigest) {
		return finish("unknown", "", "invalid_engine_response")
	}
	// A query after a lost response may confirm that a pending answer was already
	// accepted, or safely retry that exact command when the engine still waits.
	if report.AnsweredCardID != "" && (stored.PendingAnswer == nil ||
		stored.PendingAnswer.CardID != report.AnsweredCardID ||
		(row.Operation != "answer" && row.Operation != "query")) {
		return finish("unknown", "", "invalid_engine_response")
	}
	if stored.PendingAnswer != nil && report.ErrorCode == "answer_rejected" {
		stored.PendingAnswer = nil
		stored.Document.ReviewProposal = nil
	} else if stored.PendingAnswer != nil && report.AnsweredCardID == stored.PendingAnswer.CardID {
		stored.Document.Decisions = append(stored.Document.Decisions, *stored.PendingAnswer)
		stored.PendingAnswer = nil
		stored.Document.ReviewProposal = nil
	}
	if proposal := stored.Document.ReviewProposal; proposal != nil {
		current := false
		for _, card := range report.Cards {
			if card.ID == proposal.Decision.CardID && card.Revision == proposal.Decision.Revision && card.InputDigest == proposal.Decision.InputDigest {
				current = true
				break
			}
		}
		if !current {
			stored.Document.ReviewProposal = nil
		}
	}
	report.AnsweredCardID = ""
	stored.Document.ExtractionReport = report
	state, op := report.State, ""
	if row.State == "cancel_requested" && state != "cancelled" && state != "candidate_ready" {
		state = "cancel_requested"
		op = "cancel"
	}
	if state == "running" || state == "queued" {
		op = "query"
	}
	return finish(state, op, report.ErrorCode)
}
func validExtractionReport(report nuwa.ExtractionReport, digest string) bool {
	if report.Embedding != nil && !report.Embedding.Valid() {
		return false
	}
	switch report.State {
	case "queued", "running", "waiting_for_answer", "answered", "candidate_ready", "blocked", "failed", "cancelled", "unknown":
	default:
		return false
	}
	if report.EngineVersion != "0.9.8.4" || report.Metamodel != "nuwa-six-model-v1" || len(report.AnsweredCardID) > 200 || len(report.Cards) > 100 || len(report.Stages) > 17 || len(report.Artifacts) > 32 || len(report.Gaps) > 32 || len(report.ErrorCode) > 200 {
		return false
	}
	stages := map[string]bool{}
	for _, stage := range report.Stages {
		if stages[stage.Code] {
			return false
		}
		stages[stage.Code] = true
		code := stage.Code
		valid := false
		for i := 1; i <= 6; i++ {
			if code == "B"+strconv.Itoa(i) {
				valid = true
			}
		}
		for i := 1; i <= 11; i++ {
			if code == "C"+strconv.Itoa(i) {
				valid = true
			}
		}
		if !valid {
			return false
		}
		switch stage.State {
		case "pending", "running", "completed", "blocked", "skipped":
		default:
			return false
		}
	}
	cards := map[string]bool{}
	cardBytes := 0
	for _, card := range report.Cards {
		if card.Kind != "" && card.Kind != "semantic" && card.Kind != "human_review" {
			return false
		}
		if card.ID == "" || len(card.ID) > 200 || cards[card.ID] || card.Revision < 1 || card.InputDigest != digest || len(card.Prompt) > 1<<20 || !json.Valid(card.Expect) || len(card.Expect) > 64<<10 {
			return false
		}
		cards[card.ID] = true
		cardBytes += len(card.Prompt) + len(card.Expect)
		if cardBytes > 2<<20 {
			return false
		}
	}
	artifacts := map[string]bool{}
	artifactBytes := 0
	for _, artifact := range report.Artifacts {
		if artifact.Name == "" || len(artifact.Name) > 200 || artifacts[artifact.Name] || !validSHA256(artifact.SHA256) || !utf8.ValidString(artifact.Content) || strings.ContainsRune(artifact.Content, '\x00') {
			return false
		}
		hash := sha256.Sum256([]byte(artifact.Content))
		if hex.EncodeToString(hash[:]) != artifact.SHA256 {
			return false
		}
		artifactBytes += len(artifact.Content)
		if artifactBytes > 4<<20 {
			return false
		}
		artifacts[artifact.Name] = true
	}
	if (report.State == "answered" || report.State == "candidate_ready") && len(report.Cards) > 0 {
		return false
	}
	if report.State == "waiting_for_answer" && len(report.Cards) == 0 {
		return false
	}
	for _, gap := range report.Gaps {
		if len(gap) == 0 || len(gap) > 500 {
			return false
		}
	}
	return true
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}
func intString(n int32) string { return strconv.FormatInt(int64(n), 10) }
