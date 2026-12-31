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
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/modelprobe"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

// TestWorkspaceModel probes draft or saved model settings without persisting configuration.
// Saved models and channels resolve their current channel base_url and encrypted key.
func (h *Handler) TestWorkspaceModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	workspace := chi.URLParam(r, "id")
	if !h.requireModelWriter(w, r, workspace) {
		return
	}
	var req struct {
		ChannelID    string           `json:"channel_id"`
		BaseURL      string           `json:"base_url"`
		Model        string           `json:"model"`
		Purpose      string           `json:"purpose"`
		APIKey       *string          `json:"api_key"`
		Capabilities llm.Capabilities `json:"capabilities"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid model test configuration")
		return
	}
	req.ChannelID = strings.TrimSpace(req.ChannelID)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.Model = strings.TrimSpace(req.Model)

	var encryptedKey []byte
	var channelBaseURL string
	if selection := chi.URLParam(r, "modelId"); selection != "" {
		id, ok := parseUUIDOrBadRequest(w, selection, "model_id")
		if !ok {
			return
		}
		row, err := h.Queries.GetWorkspaceModel(r.Context(), db.GetWorkspaceModelParams{WorkspaceID: parseUUID(workspace), ID: id})
		if err != nil {
			writeError(w, 404, "model not found")
			return
		}
		if req.Purpose == "" {
			req.Purpose = row.Purpose
		}
		if req.Purpose != row.Purpose {
			writeError(w, 400, "model purpose cannot be changed")
			return
		}
		if req.Model == "" {
			req.Model = row.UpstreamModel
		}
		channelBaseURL = row.BaseUrl
		encryptedKey = row.ApiKeyEncrypted
		if req.ChannelID != "" && req.ChannelID != uuidToString(row.ChannelID) {
			writeError(w, 400, "model channel does not match")
			return
		}
		if req.Capabilities == (llm.Capabilities{}) && json.Unmarshal(row.Capabilities, &req.Capabilities) != nil {
			writeError(w, 500, "cannot read model capabilities")
			return
		}
	} else if req.ChannelID != "" {
		channelID, ok := parseUUIDOrBadRequest(w, req.ChannelID, "channel_id")
		if !ok {
			return
		}
		channel, err := h.Queries.GetWorkspaceModelChannel(r.Context(), db.GetWorkspaceModelChannelParams{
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
		channelBaseURL = channel.BaseUrl
		encryptedKey = channel.ApiKeyEncrypted
	}

	baseURL, key := req.BaseURL, ""
	if channelBaseURL != "" {
		if req.APIKey != nil || (req.BaseURL != "" && (llm.Config{BaseURL: req.BaseURL}).Validate() != nil) {
			writeError(w, 400, "edit credentials on the channel")
			return
		}
		baseURL = channelBaseURL
		var err error
		key, err = h.openModelKey(encryptedKey)
		if err != nil {
			writeError(w, 503, err.Error())
			return
		}
	} else if req.APIKey != nil {
		key = *req.APIKey
	}

	// A probe must be possible before tool support has been verified. This
	// temporary capability never changes the saved checkbox or model config.
	switch req.Purpose {
	case "", modelPurposeChat:
		req.Capabilities.StreamingToolCalls = true
	case modelPurposeEmbedding:
		req.Capabilities = llm.Capabilities{}
	default:
		writeError(w, 400, "invalid model purpose")
		return
	}
	retries, _ := llm.Retries(0)
	config := llm.Config{
		BaseURL:      baseURL,
		DefaultModel: req.Model,
		APIKey:       key,
		Capabilities: req.Capabilities,
		Admission:    h.ModelAdmission,
		MaxRetries:   retries,
	}
	if config.BaseURL == "" || len(config.BaseURL) > 2048 || config.DefaultModel == "" || len(config.DefaultModel) > 200 || len(key) > 8192 || config.Validate() != nil {
		writeError(w, 400, "invalid model endpoint or capabilities")
		return
	}
	ctx := llm.WithCallScope(r.Context(), llm.CallScope{WorkspaceID: workspace, Purpose: "connection_test"})
	if req.Purpose == modelPurposeEmbedding {
		started := time.Now()
		vectors, err := llm.New(config).Embed(ctx, []string{"Multica", "Workspace model connection test"}, 0)
		if ctx.Err() == context.Canceled {
			return
		}
		result := llm.ConnectionTest{Stage: "embedding", DurationMs: time.Since(started).Milliseconds()}
		if err != nil {
			result.Code = llm.FailureCode(err)
		} else {
			result.OK, result.Stage, result.Code = true, "complete", "ok"
			result.Dimensions = len(vectors[0])
		}
		writeJSON(w, 200, result)
		return
	}
	// All attempts share the workspace quota and ledger with real executions.
	check := h.ModelConnectionCheck
	if check == nil {
		check = modelprobe.Check
	}
	result := check(ctx, config)
	if ctx.Err() == context.Canceled {
		return
	}
	writeJSON(w, 200, result)
}
