package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

type ontologyBehavior struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ontologyBinding struct {
	VersionID   string                        `json:"version_id,omitempty"`
	ProjectID   string                        `json:"project_id,omitempty"`
	Tools       map[string]string             `json:"tools"`
	RemoteTools map[string]ontologyRemoteTool `json:"remote_tools,omitempty"`
}

type ontologyAgentConfig struct {
	ExtractionEnabled bool            `json:"extraction_enabled"`
	Binding           ontologyBinding `json:"binding"`
}

type pinnedOntology struct {
	Revision string          `json:"revision"`
	Binding  ontologyBinding `json:"binding"`
}

func (h *Handler) GetAgentOntology(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	data := ontologyAgentConfig{Binding: ontologyBinding{Tools: map[string]string{}}}
	row, err := h.Queries.GetAgentOntologyConfig(r.Context(), db.GetAgentOntologyConfigParams{
		WorkspaceID: agent.WorkspaceID, AgentID: agent.ID,
	})
	if err == nil {
		data.ExtractionEnabled = row.ExtractionEnabled
		err = json.Unmarshal(row.Binding, &data.Binding)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "cannot read ontology configuration")
		return
	}
	writeJSON(w, 200, data)
}

func (h *Handler) SaveAgentOntology(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.requireAgentConfigurationWriter(w, r)
	if !ok {
		return
	}
	var req ontologyAgentConfig
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	ctx := r.Context()
	if req.Binding.VersionID != "" {
		versionID, ok := parseUUIDOrBadRequest(w, req.Binding.VersionID, "version_id")
		if !ok {
			return
		}
		row, err := h.Queries.GetPublishedOntology(ctx, db.GetPublishedOntologyParams{WorkspaceID: agent.WorkspaceID, ID: versionID})
		if err != nil || uuidToString(row.ProjectID) != req.Binding.ProjectID || !row.ProjectID.Valid {
			writeError(w, 400, "select a published ontology from this project")
			return
		}
		var catalog struct {
			Behaviors []ontologyBehavior `json:"behaviors"`
		}
		if json.Unmarshal(row.PublishedCatalog, &catalog) != nil {
			writeError(w, 500, "cannot read the published ontology")
			return
		}
		names := make(map[string]bool, len(catalog.Behaviors))
		for _, behavior := range catalog.Behaviors {
			names[behavior.Name] = true
		}
		used := map[string]bool{}
		for name, tool := range req.Binding.Tools {
			if !names[name] || !isAnnotationTool(tool) || used[tool] {
				writeError(w, 400, "each behavior requires a distinct registered tool")
				return
			}
			used[tool] = true
		}
		for name, tool := range req.Binding.RemoteTools {
			if !names[name] || req.Binding.Tools[name] != "" {
				writeError(w, 400, "select one implementation for each published behavior")
				return
			}
			pinned, err := h.resolveOntologyRemoteTool(ctx, agent, tool)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			req.Binding.RemoteTools[name] = pinned
		}
	} else if req.Binding.ProjectID != "" || len(req.Binding.Tools) > 0 || len(req.Binding.RemoteTools) > 0 {
		writeError(w, 400, "select an ontology before configuring tools")
		return
	}
	if req.Binding.Tools == nil {
		req.Binding.Tools = map[string]string{}
	}
	binding, _ := json.Marshal(req.Binding)
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot open agent ontology configuration")
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, agent.WorkspaceID); err != nil {
		writeError(w, 404, "workspace is unavailable")
		return
	}
	_, err = q.PutAgentOntologyConfig(ctx, db.PutAgentOntologyConfigParams{
		WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, ExtractionEnabled: req.ExtractionEnabled,
		Binding: binding, Revision: pgtype.UUID{Bytes: uuid.New(), Valid: true},
	})
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot save ontology configuration")
		return
	}
	writeJSON(w, 200, req)
}

func (h *Handler) ListPublishedOntologies(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if _, ok := h.workspaceMember(w, r, workspace); !ok {
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("project_id"), "project_id")
	if !ok {
		return
	}
	rows, err := h.Queries.ListPublishedOntologies(r.Context(), db.ListPublishedOntologiesParams{
		WorkspaceID: parseUUID(workspace), ProjectID: projectID,
	})
	if err != nil {
		writeError(w, 500, "cannot list published ontologies")
		return
	}
	writeJSON(w, 200, rows)
}

func (h *Handler) GetPublishedOntology(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if _, ok := h.workspaceMember(w, r, workspace); !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	row, err := h.Queries.GetPublishedOntology(r.Context(), db.GetPublishedOntologyParams{WorkspaceID: parseUUID(workspace), ID: id})
	if err != nil {
		writeError(w, 404, "published ontology is unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"ontology": summarizeOntology(row), "catalog": json.RawMessage(row.PublishedCatalog)})
}

func (h *Handler) HarnessOntologyTools(w http.ResponseWriter, r *http.Request) {
	var claim harness.Claim
	if !decodeNativeSessionRequest(w, r, &claim) {
		return
	}
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), claim)
	if err != nil {
		writeError(w, 403, "active run required")
		return
	}
	tools := make([]nuwa.Tool, 0)
	if !task.ChatSessionID.Valid {
		writeJSON(w, 200, tools)
		return
	}
	ctx := r.Context()
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		writeError(w, 403, "agent is unavailable")
		return
	}
	config, err := h.Queries.GetAgentOntologyConfig(ctx, db.GetAgentOntologyConfigParams{WorkspaceID: agent.WorkspaceID, AgentID: agent.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, tools)
		return
	}
	if err != nil {
		writeError(w, 500, "cannot load ontology tools")
		return
	}
	if config.ExtractionEnabled {
		tools = append(tools, nuwa.Extraction)
	}
	chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{
		WorkspaceID: agent.WorkspaceID, ID: task.ChatSessionID,
	})
	if err != nil || chat.AgentID != agent.ID {
		writeError(w, 403, "chat session is unavailable")
		return
	}
	var binding ontologyBinding
	if json.Unmarshal(config.Binding, &binding) != nil {
		writeError(w, 500, "cannot read the ontology binding")
		return
	}
	if binding.VersionID != "" && binding.ProjectID == uuidToString(chat.ProjectID) {
		pinned, _ := json.Marshal(pinnedOntology{Revision: uuidToString(config.Revision), Binding: binding})
		raw, err := h.Queries.PinTaskOntologyBinding(ctx, db.PinTaskOntologyBindingParams{
			ID: task.ID, AgentID: task.AgentID, Binding: pinned,
		})
		var snapshot pinnedOntology
		if err != nil || json.Unmarshal(raw, &snapshot) != nil {
			writeError(w, 500, "cannot pin ontology binding")
			return
		}
		if snapshot.Revision == uuidToString(config.Revision) {
			tools = append(tools, nuwa.PublishedOntology)
			tools = append(tools, annotationToolInventory(snapshot.Binding)...)
			tools = append(tools, remoteOntologyToolInventory(snapshot.Binding)...)
		}
	}
	writeJSON(w, 200, tools)
}

func (h *Handler) currentOntologyBinding(w http.ResponseWriter, ctx context.Context, q *db.Queries, chat db.ChatSession, snapshot pinnedOntology) bool {
	revision, err := q.LockAgentOntologyRevision(ctx, db.LockAgentOntologyRevisionParams{WorkspaceID: chat.WorkspaceID, AgentID: chat.AgentID})
	if err != nil || uuidToString(revision) != snapshot.Revision {
		writeError(w, 403, "ontology binding changed. Start a new run.")
		return false
	}
	return true
}

func (h *Handler) HarnessReadOntology(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim     harness.Claim `json:"claim"`
		Arguments struct {
			File string `json:"file"`
		} `json:"arguments"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	chat, snapshot, ok := h.harnessOntologyBinding(w, r, req.Claim)
	if !ok {
		return
	}
	ctx := r.Context()
	config, err := h.Queries.GetAgentOntologyConfig(ctx, db.GetAgentOntologyConfigParams{WorkspaceID: chat.WorkspaceID, AgentID: chat.AgentID})
	if err != nil || uuidToString(config.Revision) != snapshot.Revision {
		writeError(w, 403, "ontology binding changed. Start a new run.")
		return
	}
	row, err := h.Queries.GetPublishedOntology(ctx, db.GetPublishedOntologyParams{WorkspaceID: chat.WorkspaceID, ID: parseUUID(snapshot.Binding.VersionID)})
	var files map[string]string
	if err != nil || row.ProjectID != chat.ProjectID || json.Unmarshal(row.Candidate, &files) != nil {
		writeError(w, 404, "the bound ontology version is unavailable")
		return
	}
	content, exists := files[req.Arguments.File]
	if !exists {
		writeError(w, 404, "ontology model file is unavailable")
		return
	}
	tools := make(map[string]string, len(snapshot.Binding.Tools)+len(snapshot.Binding.RemoteTools))
	for behavior, tool := range snapshot.Binding.Tools {
		tools[behavior] = tool
	}
	for behavior := range snapshot.Binding.RemoteTools {
		tools[behavior] = ontologyRemoteToolName(behavior)
	}
	writeJSON(w, 200, map[string]any{"file": req.Arguments.File, "content": content, "version_id": snapshot.Binding.VersionID, "tools": tools})
}
