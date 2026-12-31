package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

const (
	channelDiscoverTimeout  = 15 * time.Second
	channelDiscoverMaxBytes = 4 << 20
)

type workspaceModelChannelResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	HasAPIKey bool   `json:"has_api_key"`
}

func channelResponse(row db.WorkspaceModelChannel) workspaceModelChannelResponse {
	return workspaceModelChannelResponse{
		ID:        uuidToString(row.ID),
		Name:      row.Name,
		BaseURL:   row.BaseUrl,
		HasAPIKey: len(row.ApiKeyEncrypted) > 0,
	}
}

func (h *Handler) ListWorkspaceModelChannels(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if _, ok := h.workspaceMember(w, r, workspace); !ok {
		return
	}
	rows, err := h.Queries.ListWorkspaceModelChannels(r.Context(), parseUUID(workspace))
	if err != nil {
		writeError(w, 500, "cannot list model channels")
		return
	}
	out := make([]workspaceModelChannelResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, channelResponse(row))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}

func (h *Handler) SaveWorkspaceModelChannel(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	if h.ModelSecretBox == nil {
		writeError(w, 503, "model API key encryption is not configured")
		return
	}
	var req struct {
		Name    string  `json:"name"`
		BaseURL string  `json:"base_url"`
		APIKey  *string `json:"api_key"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid channel configuration")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if req.Name == "" || len(req.Name) > 100 || req.BaseURL == "" || len(req.BaseURL) > 2048 {
		writeError(w, 400, "channel name and API base URL are required")
		return
	}
	cfg := llm.Config{BaseURL: req.BaseURL}
	if req.APIKey != nil {
		if len(*req.APIKey) > 8192 {
			writeError(w, 400, "API key is too long")
			return
		}
		cfg.APIKey = *req.APIKey
	}
	if cfg.Validate() != nil {
		writeError(w, 400, "invalid channel endpoint or API key")
		return
	}
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	existingID := chi.URLParam(r, "channelId")
	if existingID != "" {
		var ok bool
		id, ok = parseUUIDOrBadRequest(w, existingID, "channel_id")
		if !ok {
			return
		}
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "cannot save channel")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	var locked string
	if tx.QueryRow(r.Context(), `SELECT id::text FROM workspace WHERE id=$1 FOR UPDATE`, parseUUID(workspace)).Scan(&locked) != nil {
		writeError(w, 404, "workspace not found")
		return
	}
	var encrypted []byte
	if existingID != "" {
		old, err := q.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{
			WorkspaceID: parseUUID(workspace),
			ID:          id,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, 404, "channel not found")
				return
			}
			writeError(w, 500, "cannot load channel")
			return
		}
		encrypted = old.ApiKeyEncrypted
	}
	if req.APIKey != nil {
		encrypted = []byte{}
		if *req.APIKey != "" {
			encrypted, err = h.ModelSecretBox.Seal([]byte(*req.APIKey))
			if err != nil {
				writeError(w, 500, "cannot encrypt channel API key")
				return
			}
		}
	}
	if encrypted == nil {
		encrypted = []byte{}
	}
	row, err := q.PutWorkspaceModelChannel(r.Context(), db.PutWorkspaceModelChannelParams{
		ID:              id,
		WorkspaceID:     parseUUID(workspace),
		Name:            req.Name,
		BaseUrl:         req.BaseURL,
		ApiKeyEncrypted: encrypted,
	})
	if err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, "cannot save channel")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if existingID == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, channelResponse(row))
}

func (h *Handler) DeleteWorkspaceModelChannel(w http.ResponseWriter, r *http.Request) {
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "channelId"), "channel_id")
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "cannot delete channel")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	var locked string
	if tx.QueryRow(r.Context(), `SELECT id::text FROM workspace WHERE id=$1 FOR UPDATE`, parseUUID(workspace)).Scan(&locked) != nil {
		writeError(w, 404, "workspace not found")
		return
	}
	if _, err := q.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(workspace),
		ID:          id,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "channel not found")
			return
		}
		writeError(w, 500, "cannot load channel")
		return
	}
	hasModels, err := q.WorkspaceModelChannelHasModels(r.Context(), db.WorkspaceModelChannelHasModelsParams{
		WorkspaceID: parseUUID(workspace),
		ChannelID:   id,
	})
	if err != nil {
		writeError(w, 500, "cannot validate channel models")
		return
	}
	if hasModels {
		writeError(w, 409, "delete all models in this channel before deleting the channel")
		return
	}
	if _, err := q.DeleteWorkspaceModelChannel(r.Context(), db.DeleteWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(workspace),
		ID:          id,
	}); err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, "cannot delete channel")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type channelModelDiscoveryResponse struct {
	OK        bool     `json:"ok"`
	Models    []string `json:"models"`
	ErrorCode string   `json:"error_code,omitempty"`
}

func channelModelsEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed + "/models"
	}
	return trimmed + "/v1/models"
}

func (h *Handler) DiscoverWorkspaceModelChannelModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "channelId"), "channel_id")
	if !ok {
		return
	}
	channel, err := h.Queries.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{WorkspaceID: parseUUID(workspace), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "channel not found")
		return
	}
	if err != nil {
		writeError(w, 500, "cannot load channel")
		return
	}
	baseURL := channel.BaseUrl
	key, err := h.openModelKey(channel.ApiKeyEncrypted)
	if err != nil {
		writeError(w, 503, err.Error())
		return
	}
	cfg := llm.Config{BaseURL: baseURL, APIKey: key}
	if baseURL == "" || len(baseURL) > 2048 || len(key) > 8192 || cfg.Validate() != nil {
		writeError(w, 400, "invalid channel endpoint or API key")
		return
	}

	fail := func(code string) {
		writeJSON(w, 200, channelModelDiscoveryResponse{Models: []string{}, ErrorCode: code})
	}
	ctx, cancel := context.WithTimeout(r.Context(), channelDiscoverTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, channelModelsEndpoint(baseURL), nil)
	if err != nil {
		writeError(w, 400, "invalid channel endpoint")
		return
	}
	httpReq.Header.Set("Accept", "application/json")
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(httpReq)
	if err != nil {
		if r.Context().Err() == context.Canceled {
			return
		}
		fail("network_error")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		fail("auth_failed")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail("invalid_response")
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, channelDiscoverMaxBytes+1))
	if err != nil {
		fail("network_error")
		return
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if len(body) > channelDiscoverMaxBytes || json.Unmarshal(body, &payload) != nil || payload.Data == nil {
		fail("invalid_response")
		return
	}
	seen := make(map[string]struct{}, len(payload.Data))
	models := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || len(id) > 200 || strings.ContainsRune(id, 0) || (key != "" && id == key) {
			fail("invalid_response")
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	writeJSON(w, 200, channelModelDiscoveryResponse{
		OK:     true,
		Models: models,
	})
}
