package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) ontologyExtractions() *service.OntologyExtractionService {
	if h.OntologyExtractions != nil {
		return h.OntologyExtractions
	}
	return &service.OntologyExtractionService{Queries: h.Queries, TxStarter: h.TxStarter}
}

func (h *Handler) TickOntologyExtractions(ctx context.Context) (int, error) {
	if h.OntologyExtractions == nil {
		return 0, nil
	}
	return h.OntologyExtractions.Tick(ctx)
}
func (h *Handler) extractionActor(w http.ResponseWriter, r *http.Request) (pgtype.UUID, string, db.Member, db.AgentTaskQueue, bool) {
	ws, user, member, ok := h.ontologySourceMaterialAccess(w, r, false)
	var task db.AgentTaskQueue
	if !ok {
		return ws, user, member, task, false
	}
	actor, _ := h.resolveActor(r, user, ws.String())
	if r.Header.Get("X-Actor-Source") == "task_token" {
		taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task_id")
		if !ok {
			return ws, user, member, task, false
		}
		var err error
		task, err = h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{ID: taskID, WorkspaceID: ws})
		if err != nil {
			writeError(w, 403, "task is not authorized for this workspace")
			return ws, user, member, task, false
		}
	} else if actor != "member" || isMachineCredentialActor(r) {
		writeError(w, 403, "extraction requires a member or a bound task")
		return ws, user, member, task, false
	}
	return ws, user, member, task, true
}
func extractionCanMaintain(member db.Member, task db.AgentTaskQueue) bool {
	return !task.ID.Valid && roleAllowed(member.Role, "owner", "admin")
}
func decodeExtraction(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(v) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid extraction request")
		return false
	}
	return true
}
func (h *Handler) CreateOntologyExtraction(w http.ResponseWriter, r *http.Request) {
	ws, user, member, task, ok := h.extractionActor(w, r)
	if !ok {
		return
	}
	if chat, err := h.ontologyChatForTask(r, ws, task); err != nil || chat.OntologyMode {
		writeError(w, 403, "start ontology extractions from the chat composer")
		return
	}
	var input service.OntologyExtractionInput
	if !decodeExtraction(w, r, &input) {
		return
	}
	s := h.ontologyExtractions()
	// Retry comparison occurs in the service before changed source lookup. For a
	// valid retry the saved references are still re-authorized before disclosure.
	item, err := s.Create(r.Context(), ws, parseUUID(user), task.ID, extractionCanMaintain(member, task), input)
	if err != nil {
		extractionError(w, err)
		return
	}
	if _, err = s.SourcesForAccess(r.Context(), ws, item.Sources, extractionCanMaintain(member, task)); err != nil {
		extractionError(w, err)
		return
	}
	writeJSON(w, 201, item)
}
func (h *Handler) extractionTarget(w http.ResponseWriter, r *http.Request) (*service.OntologyExtractionService, service.OntologyExtraction, pgtype.UUID, string, bool, bool) {
	ws, user, member, task, ok := h.extractionActor(w, r)
	if !ok {
		return nil, service.OntologyExtraction{}, ws, user, false, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "extractionId"), "extraction_id")
	if !ok {
		return nil, service.OntologyExtraction{}, ws, user, false, false
	}
	s := h.ontologyExtractions()
	item, err := s.Get(r.Context(), ws, id)
	chat, chatErr := h.ontologyChatForTask(r, ws, task)
	if err == nil {
		switch {
		case chatErr != nil:
			err = chatErr
		case chat.OntologyMode && chat.OntologyExtractionID != id:
			err = pgx.ErrNoRows
		case task.ID.Valid && !chat.OntologyMode && item.TaskID != task.ID.String():
			err = pgx.ErrNoRows
		}
	}
	if err == nil {
		_, err = s.SourcesForAccess(r.Context(), ws, item.Sources, extractionCanMaintain(member, task))
	}
	if err != nil {
		extractionError(w, err)
		return nil, item, ws, user, false, false
	}
	return s, item, ws, user, chat.OntologyMode, true
}
func (h *Handler) GetOntologyExtraction(w http.ResponseWriter, r *http.Request) {
	_, item, _, _, chat, ok := h.extractionTarget(w, r)
	if ok {
		if chat {
			if len(item.Cards) > 1 {
				item.Cards = item.Cards[:1]
			}
			item.Artifacts = nil
			item.Decisions = nil
		}
		writeJSON(w, 200, item)
	}
}

// ReadOntologyChatSource returns a bounded piece of an exact registered snapshot.
func (h *Handler) ReadOntologyChatSource(w http.ResponseWriter, r *http.Request) {
	_, item, ws, _, chat, ok := h.extractionTarget(w, r)
	if !ok {
		return
	}
	if !chat {
		writeError(w, 403, "source reads require a bound ontology chat task")
		return
	}
	materialID := r.URL.Query().Get("material_id")
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		var err error
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			writeError(w, 400, "invalid source offset")
			return
		}
	}
	for _, source := range item.Sources {
		if source.MaterialID != materialID {
			continue
		}
		revision, err := h.ontologySourceMaterials().GetRevision(r.Context(), ws, parseUUID(source.MaterialID), source.Revision)
		if err != nil {
			extractionError(w, err)
			return
		}
		content := []rune(revision.Content)
		if offset > len(content) {
			writeError(w, 400, "invalid source offset")
			return
		}
		end := min(offset+8192, len(content))
		writeJSON(w, 200, map[string]any{
			"name": revision.Name, "content": string(content[offset:end]),
			"next_offset": end, "has_more": end < len(content),
		})
		return
	}
	writeError(w, 404, "source unavailable")
}

func (h *Handler) ListOntologyExtractions(w http.ResponseWriter, r *http.Request) {
	ws, _, member, task, ok := h.extractionActor(w, r)
	if !ok {
		return
	}
	s := h.ontologyExtractions()
	items, err := s.List(r.Context(), ws)
	if err != nil {
		extractionError(w, err)
		return
	}
	chat, err := h.ontologyChatForTask(r, ws, task)
	if err != nil {
		extractionError(w, err)
		return
	}
	visible := make([]service.OntologyExtraction, 0, len(items))
	for _, item := range items {
		if chat.OntologyMode && item.ID != chat.OntologyExtractionID.String() || task.ID.Valid && !chat.OntologyMode && item.TaskID != task.ID.String() {
			continue
		}
		if _, err = s.SourcesForAccess(r.Context(), ws, item.Sources, extractionCanMaintain(member, task)); err == nil {
			visible = append(visible, item)
		}
	}
	writeJSON(w, 200, map[string]any{"items": visible})
}
func (h *Handler) OntologyExtractionCommand(w http.ResponseWriter, r *http.Request) {
	s, item, ws, user, chat, ok := h.extractionTarget(w, r)
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	if action == "claim" {
		action = "resume"
	}
	machine := r.Header.Get("X-Actor-Source") == "task_token"
	if action == "confirm-review" {
		if machine {
			writeError(w, 403, "an authenticated member must confirm this extraction step")
			return
		}
		var input struct {
			ProposalID string `json:"proposal_id"`
		}
		if !decodeExtraction(w, r, &input) {
			return
		}
		if _, ok := parseUUIDOrBadRequest(w, input.ProposalID, "proposal_id"); !ok {
			return
		}
		out, err := s.ConfirmReview(r.Context(), ws, parseUUID(item.ID), input.ProposalID, service.OntologyDecision{
			ActorKind: "member", ActorID: user, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			extractionError(w, err)
			return
		}
		writeJSON(w, 202, out)
		return
	}
	if action == "propose" && !chat {
		writeError(w, 403, "review proposals require a bound ontology chat task")
		return
	}
	var answer *service.OntologyDecision
	if action == "answer" || action == "propose" {
		var input struct {
			CardID      string          `json:"card_id"`
			Revision    int             `json:"revision"`
			InputDigest string          `json:"input_digest"`
			Answer      json.RawMessage `json:"answer"`
			Reason      string          `json:"reason"`
			Evidence    []string        `json:"evidence"`
		}
		if !decodeExtraction(w, r, &input) {
			return
		}
		actorKind := "member"
		if machine {
			actorKind = "task"
		}
		answer = &service.OntologyDecision{ActorKind: actorKind, CardID: input.CardID, Revision: input.Revision, InputDigest: input.InputDigest, Answer: input.Answer, Reason: input.Reason, Evidence: input.Evidence, ActorID: user, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	} else {
		var empty struct{}
		if !decodeExtraction(w, r, &empty) {
			return
		}
	}
	out, err := s.Command(r.Context(), ws, parseUUID(item.ID), action, answer)
	if err != nil {
		extractionError(w, err)
		return
	}
	if chat {
		writeJSON(w, 202, map[string]string{"id": out.ID, "state": out.State})
		return
	}
	writeJSON(w, 202, out)
}
func extractionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrOntologyExtractionHumanRequired):
		writeError(w, 403, "an authenticated member must confirm this extraction step")
	case errors.Is(err, service.ErrOntologyExtractionInvalid):
		writeError(w, 400, "invalid extraction request")
	case errors.Is(err, service.ErrOntologyExtractionConflict):
		writeError(w, 409, "extraction or card changed; reload before retrying")
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, 404, "extraction or source unavailable")
	default:
		writeError(w, 500, "extraction operation failed")
	}
}
