package handler

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) prepareOntologyChat(w http.ResponseWriter, r *http.Request, session db.ChatSession, agent db.Agent, attachments []pgtype.UUID, actorType string) (service.OntologyChatStart, bool) {
	var start service.OntologyChatStart
	if actorType != "member" || isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "ontology chat requires a member")
		return start, false
	}
	if !h.requireOntologyChatRuntime(w, r, agent) {
		return start, false
	}
	start.Extractions = h.ontologyExtractions()
	if session.OntologyExtractionID.Valid {
		item, err := start.Extractions.Get(r.Context(), session.WorkspaceID, session.OntologyExtractionID)
		if err == nil {
			_, err = start.Extractions.SourcesForAccess(r.Context(), session.WorkspaceID, item.Sources, false)
		}
		if err != nil {
			extractionError(w, err)
			return start, false
		}
		return start, true
	}

	var err error
	start.Materials, err = h.readOntologyChatSources(r, session, attachments)
	if err != nil {
		if errors.Is(err, service.ErrOntologyChatSources) {
			writeErrorCode(w, http.StatusBadRequest, "ontology_chat_sources", "attach UTF-8 documents in the first message")
		} else {
			writeError(w, http.StatusServiceUnavailable, "could not read the uploaded documents")
		}
		return start, false
	}
	return start, true
}

func (h *Handler) requireOntologyChatRuntime(w http.ResponseWriter, r *http.Request, agent db.Agent) bool {
	runtime, err := h.Queries.GetAgentRuntime(r.Context(), agent.RuntimeID)
	if err != nil || runtime.Provider != "native" {
		writeErrorCode(w, http.StatusConflict, "ontology_chat_native_required", "ontology chat requires a built-in runtime")
		return false
	}
	return true
}

func (h *Handler) readOntologyChatSources(r *http.Request, session db.ChatSession, ids []pgtype.UUID) ([]service.OntologySourceMaterialInput, error) {
	if len(ids) == 0 || len(ids) > 16 {
		return nil, service.ErrOntologyChatSources
	}
	if h.Storage == nil {
		return nil, errors.New("attachment storage unavailable")
	}
	var total int
	seen := make(map[pgtype.UUID]bool, len(ids))
	sources := make([]service.OntologySourceMaterialInput, 0, len(ids))
	for _, id := range ids {
		att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{ID: id, WorkspaceID: session.WorkspaceID})
		if err != nil || seen[id] || att.UploaderType != "member" || att.UploaderID != session.CreatorID ||
			att.IssueID.Valid || att.CommentID.Valid || att.ChatMessageID.Valid || att.SourceContextID.Valid ||
			att.ChatSessionID.Valid && att.ChatSessionID != session.ID {
			return nil, service.ErrOntologyChatSources
		}
		if !ontologyChatSourceExtension(att.Filename) || att.SizeBytes > service.OntologyMaterialMaxContentBytes || len(att.Filename) > 200 {
			return nil, service.ErrOntologyChatSources
		}
		reader, err := h.Storage.GetReader(r.Context(), h.Storage.KeyFromURL(att.Url))
		if err != nil {
			return nil, fmt.Errorf("open ontology chat source: %w", err)
		}
		data, err := readNativeAttachmentData(reader, service.OntologyMaterialMaxContentBytes)
		reader.Close()
		if err != nil || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || strings.TrimSpace(string(data)) == "" {
			return nil, service.ErrOntologyChatSources
		}
		total += len(data)
		if total > 4<<20 {
			return nil, service.ErrOntologyChatSources
		}
		seen[id] = true
		sources = append(sources, service.OntologySourceMaterialInput{
			Name: att.Filename, OriginalSource: "chat attachment " + id.String(), MaterialType: "other",
			CodeNature: "not_code", AccessScope: "workspace", Content: string(data),
		})
	}
	return sources, nil
}

func ontologyChatSourceExtension(filename string) bool {
	switch strings.ToLower(path.Ext(filename)) {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".json", ".yaml", ".yml", ".xml", ".sql":
		return true
	default:
		return false
	}
}

// Resolve the conversation from the authenticated task, never from tool arguments.
func (h *Handler) ontologyChatForTask(r *http.Request, ws pgtype.UUID, task db.AgentTaskQueue) (db.ChatSession, error) {
	if !task.ChatSessionID.Valid {
		return db.ChatSession{}, nil
	}
	session, err := h.Queries.GetChatSessionInWorkspace(r.Context(), db.GetChatSessionInWorkspaceParams{
		ID: task.ChatSessionID, WorkspaceID: ws,
	})
	if err == nil && session.OntologyMode && (session.AgentID != task.AgentID || session.CreatorID != task.InitiatorUserID) {
		return db.ChatSession{}, pgx.ErrNoRows
	}
	return session, err
}
