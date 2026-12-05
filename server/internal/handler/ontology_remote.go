package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

type ontologyRemoteTool struct {
	ServerID     string          `json:"server_id"`
	Name         string          `json:"name"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	SchemaDigest string          `json:"schema_digest,omitempty"`
	ServerDigest string          `json:"server_digest,omitempty"`
}

type ontologyMCPEndpoint struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

func loadOntologyMCPEndpoint(ctx context.Context, q *db.Queries, agent db.Agent, serverID string) (ontologyMCPEndpoint, string, error) {
	id, err := util.ParseUUID(serverID)
	if err != nil {
		return ontologyMCPEndpoint{}, "", err
	}
	config, err := q.GetEnabledOntologyMcpServer(ctx, db.GetEnabledOntologyMcpServerParams{
		WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, ID: id,
	})
	if err != nil {
		return ontologyMCPEndpoint{}, "", errors.New("MCP server is not enabled for this agent")
	}
	var endpoint ontologyMCPEndpoint
	if mcpTransportOf(config) != "http" || json.Unmarshal(config, &endpoint) != nil || endpoint.URL == "" {
		return ontologyMCPEndpoint{}, "", errors.New("select an enabled HTTP MCP server")
	}
	return endpoint, remotemcp.DigestBytes(config), nil
}

func (e ontologyMCPEndpoint) headers() http.Header {
	headers := make(http.Header, len(e.Headers))
	for key, value := range e.Headers {
		headers.Set(key, value)
	}
	return headers
}

func (h *Handler) resolveOntologyRemoteTool(ctx context.Context, agent db.Agent, tool ontologyRemoteTool) (ontologyRemoteTool, error) {
	serverID, err := util.ParseUUID(tool.ServerID)
	if err != nil || strings.TrimSpace(tool.Name) != tool.Name || tool.Name == "" || len(tool.Name) > 128 {
		return ontologyRemoteTool{}, errors.New("provide an MCP server and tool name")
	}
	tool.ServerID = uuidToString(serverID)
	endpoint, serverDigest, err := loadOntologyMCPEndpoint(ctx, h.Queries, agent, tool.ServerID)
	if err != nil {
		return ontologyRemoteTool{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tools, _, err := remotemcp.Discover(ctx, endpoint.URL, nil, nil, endpoint.headers())
	if err != nil {
		return ontologyRemoteTool{}, errors.New("cannot discover tools on the selected MCP server")
	}
	for _, available := range tools {
		if available.Name != tool.Name {
			continue
		}
		if _, err := resolveOntologyToolSchema(available.InputSchema); err != nil {
			return ontologyRemoteTool{}, errors.New("the selected tool has an invalid input schema")
		}
		return ontologyRemoteTool{
			ServerID: tool.ServerID, Name: tool.Name, ServerDigest: serverDigest,
			InputSchema: available.InputSchema, SchemaDigest: available.SchemaDigest,
		}, nil
	}
	return ontologyRemoteTool{}, errors.New("the selected tool is absent from the MCP server")
}

func resolveOntologyToolSchema(raw json.RawMessage) (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, err
	}
	return schema.Resolve(nil)
}

func ontologyRemoteToolName(behavior string) string {
	return nuwa.RemoteToolPrefix + remotemcp.DigestBytes([]byte(behavior))[7:27]
}

func remoteOntologyToolInventory(binding ontologyBinding) []nuwa.Tool {
	tools := make([]nuwa.Tool, 0, len(binding.RemoteTools))
	for behavior, tool := range binding.RemoteTools {
		// English ontology identifiers are independent of the external tool name.
		// Hash to keep MCP names stable within Harness's identifier length limit.
		tools = append(tools, nuwa.Tool{
			Name: ontologyRemoteToolName(behavior), InputSchema: tool.InputSchema,
			Description: behavior + ". Calls the configured " + tool.Name + " operation for this ontology.",
		})
	}
	return tools
}

func (h *Handler) HarnessOntologyRemoteTool(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim     harness.Claim  `json:"claim"`
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	chat, snapshot, ok := h.harnessOntologyBinding(w, r, req.Claim)
	if !ok {
		return
	}
	var tool ontologyRemoteTool
	for behavior, candidate := range snapshot.Binding.RemoteTools {
		if ontologyRemoteToolName(behavior) == req.Tool {
			tool = candidate
			break
		}
	}
	if tool.ServerID == "" {
		writeError(w, 403, "tool is unavailable in the pinned ontology")
		return
	}
	schema, err := resolveOntologyToolSchema(tool.InputSchema)
	if err != nil || req.Arguments == nil || schema.Validate(req.Arguments) != nil {
		writeError(w, 400, "tool arguments do not match the pinned input schema")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot open ontology binding")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	if !h.currentOntologyBinding(w, ctx, q, chat, snapshot) {
		return
	}
	agent := db.Agent{ID: chat.AgentID, WorkspaceID: chat.WorkspaceID}
	endpoint, digest, err := loadOntologyMCPEndpoint(ctx, q, agent, tool.ServerID)
	if err != nil || digest != tool.ServerDigest {
		writeError(w, 409, "MCP configuration changed. Rebind the tool before running it.")
		return
	}
	result, err := remotemcp.CallPinnedTool(ctx, endpoint.URL, endpoint.headers(), tool.Name, tool.SchemaDigest, req.Arguments)
	if err != nil {
		writeError(w, 502, "MCP call failed or its contract changed. Check business state before retrying.")
		return
	}
	writeJSON(w, 200, result)
}
