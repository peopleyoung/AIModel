package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

const (
	modelPurposeChat      = "chat"
	modelPurposeEmbedding = "embedding"
	maxBatchCreateModels  = 100
)

func fromModelAndChannel(m db.WorkspaceModel, c db.WorkspaceModelChannel) db.GetWorkspaceModelRow {
	return db.GetWorkspaceModelRow{
		ID:              m.ID,
		WorkspaceID:     m.WorkspaceID,
		ChannelID:       m.ChannelID,
		ChannelName:     c.Name,
		Name:            m.Name,
		BaseUrl:         c.BaseUrl,
		UpstreamModel:   m.UpstreamModel,
		ApiKeyEncrypted: c.ApiKeyEncrypted,
		Capabilities:    m.Capabilities,
		IsDefault:       m.IsDefault,
		Enabled:         m.Enabled,
		Purpose:         m.Purpose,
	}
}

func defaultBatchChatCapabilities() llm.Capabilities {
	return llm.Capabilities{
		API:                  "chat_completions",
		StreamingToolCalls:   true,
		JSONObject:           false,
		ContextTokens:        1_000_000,
		MaxOutputTokens:      256_000,
		MaxToolArgumentBytes: 65536,
		MaxTools:             128,
		ImageInput:           false,
	}
}

// Model IDs are workspace-owned configuration identities, not upstream names.
// Only this resolver decrypts API keys for authorized server-side calls.
func (h *Handler) workspaceModelRow(ctx context.Context, workspace pgtype.UUID, selection string) (*db.GetWorkspaceModelRow, error) {
	var row db.GetWorkspaceModelRow
	var err error
	if selection == "" {
		r, getErr := h.Queries.GetDefaultWorkspaceModel(ctx, db.GetDefaultWorkspaceModelParams{WorkspaceID: workspace, Purpose: modelPurposeChat})
		if errors.Is(getErr, pgx.ErrNoRows) {
			return nil, nil
		}
		err = getErr
		if err == nil {
			row = db.GetWorkspaceModelRow(r)
		}
	} else if selection == h.LLM.DefaultModel() {
		return nil, nil
	} else {
		id, parseErr := uuid.Parse(selection)
		if parseErr != nil {
			return nil, errors.New("selected model is unavailable")
		}
		r, getErr := h.Queries.GetWorkspaceModel(ctx, db.GetWorkspaceModelParams{WorkspaceID: workspace, ID: pgtype.UUID{Bytes: id, Valid: true}})
		err = getErr
		if err == nil {
			row = r
		}
	}
	if err != nil || !row.Enabled || row.Purpose != modelPurposeChat {
		return nil, errors.New("selected model is unavailable")
	}
	return &row, nil
}

func (h *Handler) workspaceModelClient(ctx context.Context, workspace pgtype.UUID, selection string) (*llm.Client, error) {
	row, err := h.workspaceModelRow(ctx, workspace, selection)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return h.LLM, nil
	}
	return h.modelRowClient(*row)
}

func (h *Handler) openModelKey(encrypted []byte) (string, error) {
	key := ""
	if len(encrypted) > 0 {
		if h.ModelSecretBox == nil {
			return "", errors.New("model encryption is not configured")
		}
		raw, err := h.ModelSecretBox.Open(encrypted)
		if err != nil {
			return "", errors.New("cannot read model API key")
		}
		key = string(raw)
	}
	return key, nil
}

func (h *Handler) modelRowClient(row db.GetWorkspaceModelRow) (*llm.Client, error) {
	var caps llm.Capabilities
	if json.Unmarshal(row.Capabilities, &caps) != nil {
		return nil, errors.New("invalid model capabilities")
	}
	key, err := h.openModelKey(row.ApiKeyEncrypted)
	if err != nil {
		return nil, err
	}
	return llm.New(llm.Config{
		BaseURL:       row.BaseUrl,
		APIKey:        key,
		DefaultModel:  row.UpstreamModel,
		Capabilities:  caps,
		Admission:     h.ModelAdmission,
		MaxRetries:    h.ModelMaxRetries,
		UploadTimeout: h.cfg.LLMUploadTimeout,
	}), nil
}

// The task snapshot contains ciphertext only. It never appears in task DTOs.
// Concurrent initial requests all use the first snapshot committed by SQL.
type taskModelSnapshot struct {
	Model      db.GetWorkspaceModelRow `json:"model"`
	Credential []byte                  `json:"credential"`
}

func (h *Handler) nativeTaskModel(ctx context.Context, task db.AgentTaskQueue) (*llm.Client, error) {
	current, err := h.Queries.GetAgentTask(ctx, task.ID)
	if err != nil {
		return nil, errors.New("run is unavailable")
	}
	raw := current.NativeModelConfig
	if len(raw) == 0 {
		agent, err := h.Queries.GetAgent(ctx, current.AgentID)
		if err != nil {
			return nil, errors.New("agent is unavailable")
		}
		row, err := h.workspaceModelRow(ctx, agent.WorkspaceID, agent.Model.String)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return h.LLM, nil
		}
		raw, err = json.Marshal(taskModelSnapshot{Model: *row, Credential: row.ApiKeyEncrypted})
		if err != nil {
			return nil, err
		}
		raw, err = h.Queries.PinTaskNativeModel(ctx, db.PinTaskNativeModelParams{ID: current.ID, AgentID: current.AgentID, Config: raw})
		if err != nil {
			return nil, errors.New("cannot pin run model")
		}
	}
	var snapshot taskModelSnapshot
	if json.Unmarshal(raw, &snapshot) != nil {
		return nil, errors.New("invalid run model")
	}
	snapshot.Model.ApiKeyEncrypted = snapshot.Credential
	return h.modelRowClient(snapshot.Model)
}

type workspaceModelResponse struct {
	ID           string           `json:"id"`
	ChannelID    string           `json:"channel_id"`
	ChannelName  string           `json:"channel_name"`
	Name         string           `json:"name"`
	BaseURL      string           `json:"base_url"`
	Model        string           `json:"model"`
	Purpose      string           `json:"purpose"`
	HasAPIKey    bool             `json:"has_api_key"`
	Capabilities llm.Capabilities `json:"capabilities"`
	Default      bool             `json:"is_default"`
	Enabled      bool             `json:"enabled"`
}

func modelResponse(row db.GetWorkspaceModelRow) workspaceModelResponse {
	var caps llm.Capabilities
	_ = json.Unmarshal(row.Capabilities, &caps)
	return workspaceModelResponse{
		ID:           uuidToString(row.ID),
		ChannelID:    uuidToString(row.ChannelID),
		ChannelName:  row.ChannelName,
		Name:         row.Name,
		BaseURL:      row.BaseUrl,
		Model:        row.UpstreamModel,
		Purpose:      row.Purpose,
		HasAPIKey:    len(row.ApiKeyEncrypted) > 0,
		Capabilities: caps,
		Default:      row.IsDefault,
		Enabled:      row.Enabled,
	}
}

func (h *Handler) ListWorkspaceModels(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if _, ok := h.workspaceMember(w, r, workspace); !ok {
		return
	}
	var out []workspaceModelResponse
	if r.URL.Query().Get("include_embeddings") == "true" {
		rows, err := h.Queries.ListWorkspaceModels(r.Context(), parseUUID(workspace))
		if err != nil {
			writeError(w, 500, "cannot list models")
			return
		}
		out = make([]workspaceModelResponse, 0, len(rows))
		for _, row := range rows {
			out = append(out, modelResponse(db.GetWorkspaceModelRow(row)))
		}
	} else {
		rows, err := h.Queries.ListWorkspaceChatModels(r.Context(), parseUUID(workspace))
		if err != nil {
			writeError(w, 500, "cannot list models")
			return
		}
		out = make([]workspaceModelResponse, 0, len(rows))
		for _, row := range rows {
			out = append(out, modelResponse(db.GetWorkspaceModelRow(row)))
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}

// Human administrators alone manage channels and models; agent actors cannot
// turn workspace configuration into an arbitrary outbound authenticated request.
func (h *Handler) requireModelWriter(w http.ResponseWriter, r *http.Request, workspace string) bool {
	member, ok := h.workspaceMember(w, r, workspace)
	if !ok {
		return false
	}
	actor, _ := h.resolveActor(r, requestUserID(r), workspace)
	if actor == "agent" || !roleAllowed(member.Role, "owner", "admin") {
		writeError(w, 403, "only workspace administrators can manage models")
		return false
	}
	return true
}

func (h *Handler) SaveWorkspaceModel(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	var req struct {
		ChannelID    string           `json:"channel_id"`
		Name         string           `json:"name"`
		Model        string           `json:"model"`
		Purpose      string           `json:"purpose"`
		Capabilities llm.Capabilities `json:"capabilities"`
		Default      bool             `json:"is_default"`
		Enabled      bool             `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid model configuration")
		return
	}
	req.ChannelID = strings.TrimSpace(req.ChannelID)
	req.Name = strings.TrimSpace(req.Name)
	req.Model = strings.TrimSpace(req.Model)
	if req.Name == "" || len(req.Name) > 100 || req.Model == "" || len(req.Model) > 200 {
		writeError(w, 400, "name and model are required")
		return
	}
	if req.Default && !req.Enabled {
		writeError(w, 400, "the default model must be enabled")
		return
	}
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	existingID := chi.URLParam(r, "modelId")
	if existingID != "" {
		var ok bool
		id, ok = parseUUIDOrBadRequest(w, existingID, "model_id")
		if !ok {
			return
		}
	}
	var requestedChannelID pgtype.UUID
	if req.ChannelID != "" {
		var ok bool
		requestedChannelID, ok = parseUUIDOrBadRequest(w, req.ChannelID, "channel_id")
		if !ok {
			return
		}
	} else if existingID == "" {
		writeError(w, 400, "channel_id is required")
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "cannot save model")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	// Serialize changes to the default and assignment/deletion decisions.
	var locked string
	if tx.QueryRow(r.Context(), `SELECT id::text FROM workspace WHERE id=$1 FOR UPDATE`, parseUUID(workspace)).Scan(&locked) != nil {
		writeError(w, 404, "workspace not found")
		return
	}
	channelID := requestedChannelID
	if existingID != "" {
		old, err := q.GetWorkspaceModel(r.Context(), db.GetWorkspaceModelParams{WorkspaceID: parseUUID(workspace), ID: id})
		if err != nil {
			writeError(w, 404, "model not found")
			return
		}
		if !channelID.Valid {
			channelID = old.ChannelID
		}
		if req.Purpose == "" {
			req.Purpose = old.Purpose
		}
		if req.Purpose != old.Purpose {
			writeError(w, 400, "model purpose cannot be changed")
			return
		}
		// Installed clients may not know the model's API selector. Omission
		// preserves it; selecting chat_completions explicitly resets it.
		if req.Purpose == modelPurposeChat && req.Capabilities.API == "" {
			var previous llm.Capabilities
			if json.Unmarshal(old.Capabilities, &previous) != nil {
				writeError(w, 500, "cannot read model capabilities")
				return
			}
			req.Capabilities.API = previous.API
		}
		if old.IsDefault && !req.Default {
			writeError(w, 409, "select another default model first")
			return
		}
		assigned, err := q.WorkspaceModelAssigned(r.Context(), db.WorkspaceModelAssignedParams{WorkspaceID: parseUUID(workspace), Model: pgtype.Text{String: uuidToString(id), Valid: true}})
		if err != nil {
			writeError(w, 500, "cannot validate model assignments")
			return
		}
		if assigned && !req.Enabled {
			writeError(w, 409, "reassign agents before disabling this model")
			return
		}
	}
	channel, err := q.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(workspace),
		ID:          channelID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "channel not found")
			return
		}
		writeError(w, 500, "cannot load channel")
		return
	}
	if req.Purpose == "" {
		req.Purpose = modelPurposeChat
	}
	switch req.Purpose {
	case modelPurposeEmbedding:
		req.Capabilities = llm.Capabilities{}
	case modelPurposeChat:
		if req.Capabilities.Validate() != nil {
			writeError(w, 400, "invalid model capabilities")
			return
		}
	default:
		writeError(w, 400, "invalid model purpose")
		return
	}
	exists, err := q.WorkspaceModelPurposeExists(r.Context(), db.WorkspaceModelPurposeExistsParams{WorkspaceID: parseUUID(workspace), Purpose: req.Purpose})
	if err != nil {
		writeError(w, 500, "cannot save model")
		return
	}
	if !exists {
		req.Default = true
		if !req.Enabled {
			writeError(w, 400, "the first model must be enabled")
			return
		}
	}
	if req.Default {
		if q.ClearDefaultWorkspaceModel(r.Context(), db.ClearDefaultWorkspaceModelParams{WorkspaceID: parseUUID(workspace), Purpose: req.Purpose}) != nil {
			writeError(w, 500, "cannot save default model")
			return
		}
	}
	caps, _ := json.Marshal(req.Capabilities)
	row, err := q.PutWorkspaceModel(r.Context(), db.PutWorkspaceModelParams{
		ID:            id,
		WorkspaceID:   parseUUID(workspace),
		ChannelID:     channel.ID,
		Name:          req.Name,
		UpstreamModel: req.Model,
		Capabilities:  caps,
		IsDefault:     req.Default,
		Enabled:       req.Enabled,
		Purpose:       req.Purpose,
	})
	if err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, "cannot save model")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if existingID == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, modelResponse(fromModelAndChannel(row, channel)))
}

func (h *Handler) BatchCreateWorkspaceModels(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	var req struct {
		ChannelID    string            `json:"channel_id"`
		Purpose      string            `json:"purpose"`
		ModelIDs     []string          `json:"model_ids"`
		Capabilities *llm.Capabilities `json:"capabilities"`
		Enabled      *bool             `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid batch model request")
		return
	}
	channelID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(req.ChannelID), "channel_id")
	if !ok {
		return
	}
	var capabilities llm.Capabilities
	switch req.Purpose {
	case modelPurposeEmbedding:
		capabilities = llm.Capabilities{}
	case modelPurposeChat:
		capabilities = defaultBatchChatCapabilities()
		if req.Capabilities != nil {
			capabilities = *req.Capabilities
		}
		if capabilities.Validate() != nil {
			writeError(w, 400, "invalid model capabilities")
			return
		}
	default:
		writeError(w, 400, "invalid model purpose")
		return
	}
	if len(req.ModelIDs) == 0 || len(req.ModelIDs) > maxBatchCreateModels {
		writeError(w, 400, "select between 1 and 100 models")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "cannot save models")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	var locked string
	if tx.QueryRow(r.Context(), `SELECT id::text FROM workspace WHERE id=$1 FOR UPDATE`, parseUUID(workspace)).Scan(&locked) != nil {
		writeError(w, 404, "workspace not found")
		return
	}
	channel, err := q.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(workspace),
		ID:          channelID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "channel not found")
			return
		}
		writeError(w, 500, "cannot load channel")
		return
	}
	exists, err := q.WorkspaceModelPurposeExists(r.Context(), db.WorkspaceModelPurposeExistsParams{
		WorkspaceID: parseUUID(workspace),
		Purpose:     req.Purpose,
	})
	if err != nil {
		writeError(w, 500, "cannot save models")
		return
	}
	if !exists && !enabled {
		writeError(w, 400, "the first model must be enabled")
		return
	}

	caps, _ := json.Marshal(capabilities)
	seen := make(map[string]struct{}, len(req.ModelIDs))
	created := make([]workspaceModelResponse, 0, len(req.ModelIDs))
	for i, rawModelID := range req.ModelIDs {
		modelID := strings.TrimSpace(rawModelID)
		if modelID == "" || len(modelID) > 200 || strings.ContainsRune(modelID, 0) {
			writeError(w, 400, "each model_id must be non-empty and at most 200 characters")
			return
		}
		if _, dup := seen[modelID]; dup {
			writeError(w, 400, "duplicate model_id in batch")
			return
		}
		seen[modelID] = struct{}{}
		name := modelID
		if len(name) > 100 {
			name = strings.ToValidUTF8(name[:100], "")
		}
		isDefault := !exists && i == 0
		row, err := q.PutWorkspaceModel(r.Context(), db.PutWorkspaceModelParams{
			ID:            pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:   parseUUID(workspace),
			ChannelID:     channel.ID,
			Name:          name,
			UpstreamModel: modelID,
			Capabilities:  caps,
			IsDefault:     isDefault,
			Enabled:       enabled,
			Purpose:       req.Purpose,
		})
		if err != nil {
			writeError(w, 500, "cannot save models")
			return
		}
		created = append(created, modelResponse(fromModelAndChannel(row, channel)))
	}
	if tx.Commit(r.Context()) != nil {
		writeError(w, 500, "cannot save models")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) DeleteWorkspaceModel(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "modelId"), "model_id")
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "cannot delete model")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	var locked string
	if tx.QueryRow(r.Context(), `SELECT id::text FROM workspace WHERE id=$1 FOR UPDATE`, parseUUID(workspace)).Scan(&locked) != nil {
		writeError(w, 404, "workspace not found")
		return
	}
	row, err := q.GetWorkspaceModel(r.Context(), db.GetWorkspaceModelParams{WorkspaceID: parseUUID(workspace), ID: id})
	if err != nil {
		writeError(w, 404, "model not found")
		return
	}
	assigned, err := q.WorkspaceModelAssigned(r.Context(), db.WorkspaceModelAssignedParams{WorkspaceID: parseUUID(workspace), Model: pgtype.Text{String: uuidToString(id), Valid: true}})
	if err != nil {
		writeError(w, 500, "cannot validate model assignments")
		return
	}
	if assigned || row.IsDefault {
		writeError(w, 409, "reassign agents and select another default model before deleting")
		return
	}
	if _, err = q.DeleteWorkspaceModel(r.Context(), db.DeleteWorkspaceModelParams{WorkspaceID: parseUUID(workspace), ID: id}); err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, "cannot delete model")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
