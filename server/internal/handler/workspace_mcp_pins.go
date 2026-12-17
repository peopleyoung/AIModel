package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

type httpMcpServerConfig struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// extractHTTPMcpServerConfig parses a write-only workspace_mcp_server.config
// JSONB blob on the server side only. Never serialize this into browser API responses.
func extractHTTPMcpServerConfig(raw json.RawMessage) (string, http.Header, map[string]string, error) {
	if mcpTransportOf(raw) != "http" {
		return "", nil, nil, errors.New("MCP server must use http transport")
	}
	var cfg httpMcpServerConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", nil, nil, errors.New("invalid MCP server configuration")
	}
	endpoint := strings.TrimSpace(cfg.URL)
	if endpoint == "" {
		return "", nil, nil, errors.New("HTTP MCP server has no configured url")
	}
	hdr := make(http.Header, len(cfg.Headers))
	hdrMap := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		hdr.Set(key, v)
		hdrMap[key] = v
	}
	return endpoint, hdr, hdrMap, nil
}

type workspaceMcpToolPinResponse struct {
	ID           string          `json:"id"`
	ServerID     string          `json:"server_id"`
	ToolName     string          `json:"tool_name"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"input_schema"`
	SchemaDigest string          `json:"schema_digest"`
	Risk         string          `json:"risk"`
	Approved     bool            `json:"approved"`
	PinnedBy     string          `json:"pinned_by"`
	PinnedAt     string          `json:"pinned_at"`
	UpdatedAt    string          `json:"updated_at"`
}

func toWorkspaceMcpToolPinResponse(row db.WorkspaceMcpToolPin) workspaceMcpToolPinResponse {
	return workspaceMcpToolPinResponse{
		ID:           uuidToString(row.ID),
		ServerID:     uuidToString(row.ServerID),
		ToolName:     row.ToolName,
		Description:  row.Description,
		InputSchema:  row.InputSchema,
		SchemaDigest: row.SchemaDigest,
		Risk:         row.Risk,
		Approved:     row.Approved,
		PinnedBy:     uuidToString(row.PinnedBy),
		PinnedAt:     row.PinnedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:    row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

type discoveredWorkspaceMcpTool struct {
	ToolName             string          `json:"tool_name"`
	Description          string          `json:"description"`
	InputSchema          json.RawMessage `json:"input_schema"`
	SchemaDigest         string          `json:"schema_digest"`
	Status               string          `json:"status"` // "new" | "unchanged" | "drifted"
	PreviouslyApproved   bool            `json:"previously_approved"`
	PreviousSchemaDigest string          `json:"previous_schema_digest,omitempty"`
	Risk                 string          `json:"risk"`
}

// DiscoverWorkspaceMcpServerTools connects to an HTTP MCP server from the
// backend using P3-D1 SSRF guards, runs initialize + tools/list, and diffs the
// result against existing pins without auto-approving any tool.
func (h *Handler) DiscoverWorkspaceMcpServerTools(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireWorkspaceMcpWriter(w, r, workspaceID) {
		return
	}
	serverUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "serverId"), "server id")
	if !ok {
		return
	}
	srv, err := h.Queries.GetWorkspaceMcpServer(r.Context(), db.GetWorkspaceMcpServerParams{
		ID:          serverUUID,
		WorkspaceID: wsUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load MCP server")
		return
	}
	endpoint, headers, _, err := extractHTTPMcpServerConfig(srv.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	discovered, protoVer, err := remotemcp.DiscoverCustomMCP(ctx, endpoint, headers)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("MCP discovery failed: %v", err))
		return
	}

	existingPins, err := h.Queries.ListWorkspaceMcpToolPinsByServer(r.Context(), db.ListWorkspaceMcpToolPinsByServerParams{
		WorkspaceID: wsUUID,
		ServerID:    serverUUID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot read existing tool pins")
		return
	}
	existingByName := make(map[string]db.WorkspaceMcpToolPin, len(existingPins))
	for _, p := range existingPins {
		existingByName[p.ToolName] = p
	}

	seen := make(map[string]bool, len(discovered))
	outTools := make([]discoveredWorkspaceMcpTool, 0, len(discovered))
	for _, t := range discovered {
		seen[t.Name] = true
		item := discoveredWorkspaceMcpTool{
			ToolName:     t.Name,
			Description:  t.Description,
			InputSchema:  t.InputSchema,
			SchemaDigest: t.SchemaDigest,
			Status:       "new",
			Risk:         "read",
		}
		if prev, ok := existingByName[t.Name]; ok {
			item.PreviouslyApproved = prev.Approved
			item.PreviousSchemaDigest = prev.SchemaDigest
			item.Risk = prev.Risk
			if prev.SchemaDigest == t.SchemaDigest {
				item.Status = "unchanged"
			} else {
				item.Status = "drifted"
			}
		}
		outTools = append(outTools, item)
	}

	removed := make([]workspaceMcpToolPinResponse, 0)
	for _, prev := range existingPins {
		if !seen[prev.ToolName] {
			removed = append(removed, toWorkspaceMcpToolPinResponse(prev))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"server_id":        uuidToString(srv.ID),
		"server_name":      srv.Name,
		"protocol_version": protoVer,
		"tools":            outTools,
		"removed_pins":     removed,
	})
}

// ListWorkspaceMcpServerPinnedTools lists all pinned tools for a workspace HTTP MCP server.
func (h *Handler) ListWorkspaceMcpServerPinnedTools(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	serverUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "serverId"), "server id")
	if !ok {
		return
	}
	if _, err := h.Queries.GetWorkspaceMcpServer(r.Context(), db.GetWorkspaceMcpServerParams{
		ID:          serverUUID,
		WorkspaceID: wsUUID,
	}); errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "MCP server not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load MCP server")
		return
	}
	pins, err := h.Queries.ListWorkspaceMcpToolPinsByServer(r.Context(), db.ListWorkspaceMcpToolPinsByServerParams{
		WorkspaceID: wsUUID,
		ServerID:    serverUUID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot list pinned tools")
		return
	}
	out := make([]workspaceMcpToolPinResponse, 0, len(pins))
	for _, p := range pins {
		out = append(out, toWorkspaceMcpToolPinResponse(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id": uuidToString(serverUUID),
		"tools":     out,
	})
}

type savePinnedToolInput struct {
	ToolName     string          `json:"tool_name"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"input_schema"`
	SchemaDigest string          `json:"schema_digest"`
	Risk         string          `json:"risk"`
	Approved     bool            `json:"approved"`
}

// SaveWorkspaceMcpServerPinnedTools atomically saves administrator-approved tool
// pins and schema digests for a workspace HTTP MCP server.
func (h *Handler) SaveWorkspaceMcpServerPinnedTools(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireWorkspaceMcpWriter(w, r, workspaceID) {
		return
	}
	actorUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	serverUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "serverId"), "server id")
	if !ok {
		return
	}

	var req struct {
		Tools []savePinnedToolInput `json:"tools"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}

	seen := make(map[string]bool, len(req.Tools))
	normalized := make([]savePinnedToolInput, 0, len(req.Tools))
	keepNames := make([]string, 0, len(req.Tools))
	for _, item := range req.Tools {
		name := strings.TrimSpace(item.ToolName)
		if name == "" || seen[name] {
			writeError(w, http.StatusBadRequest, "invalid or duplicate tool_name")
			return
		}
		seen[name] = true
		risk := strings.ToLower(strings.TrimSpace(item.Risk))
		if risk == "" {
			risk = "read"
		}
		if risk != "read" && risk != "write" && risk != "compute" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid risk %q for tool %q", risk, name))
			return
		}
		canonicalSchema, err := canonicalizeSchemaJSON(item.InputSchema)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid input_schema for tool %q: %v", name, err))
			return
		}
		// Ensure schema compiles cleanly before pinning.
		if _, err := remotemcp.CompileToolSchema(canonicalSchema); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported JSON schema for tool %q: %v", name, err))
			return
		}
		computedDigest := remotemcp.DigestBytes(canonicalSchema)
		if item.SchemaDigest != "" && item.SchemaDigest != computedDigest {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("schema_digest mismatch for tool %q", name))
			return
		}
		normalized = append(normalized, savePinnedToolInput{
			ToolName:     name,
			Description:  strings.TrimSpace(item.Description),
			InputSchema:  canonicalSchema,
			SchemaDigest: computedDigest,
			Risk:         risk,
			Approved:     item.Approved,
		})
		keepNames = append(keepNames, name)
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.LockWorkspaceMcpServerForShare(r.Context(), db.LockWorkspaceMcpServerForShareParams{
		ID:          serverUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		writeError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	srv, err := qtx.GetWorkspaceMcpServer(r.Context(), db.GetWorkspaceMcpServerParams{
		ID:          serverUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	if mcpTransportOf(srv.Config) != "http" {
		writeError(w, http.StatusBadRequest, "tool pinning is only supported for HTTP MCP servers")
		return
	}

	if len(keepNames) == 0 {
		if err := qtx.DeleteWorkspaceMcpToolPinsByServer(r.Context(), db.DeleteWorkspaceMcpToolPinsByServerParams{
			WorkspaceID: wsUUID,
			ServerID:    serverUUID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "cannot clear tool pins")
			return
		}
	} else {
		if err := qtx.DeleteUnlistedWorkspaceMcpToolPins(r.Context(), db.DeleteUnlistedWorkspaceMcpToolPinsParams{
			WorkspaceID: wsUUID,
			ServerID:    serverUUID,
			KeepTools:   keepNames,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "cannot prune unlisted tool pins")
			return
		}
	}

	out := make([]workspaceMcpToolPinResponse, 0, len(normalized))
	for _, item := range normalized {
		row, err := qtx.UpsertWorkspaceMcpToolPin(r.Context(), db.UpsertWorkspaceMcpToolPinParams{
			ID:           pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:  wsUUID,
			ServerID:     serverUUID,
			ToolName:     item.ToolName,
			Description:  item.Description,
			InputSchema:  item.InputSchema,
			SchemaDigest: item.SchemaDigest,
			Risk:         item.Risk,
			Approved:     item.Approved,
			PinnedBy:     actorUUID,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot save tool pin")
			return
		}
		out = append(out, toWorkspaceMcpToolPinResponse(row))
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot commit tool pins")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id": uuidToString(serverUUID),
		"tools":     out,
	})
}

func canonicalizeSchemaJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{"type":"object"}`), nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if _, ok := parsed.(map[string]any); !ok {
		return nil, errors.New("input_schema must be a JSON object")
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

// buildCustomMCPConnectionsForPolicy resolves allowed_custom_tools at task Claim
// time into secret-free remotemcp.Connection descriptors pinned onto the snapshot.
// When agentID is valid, each referenced server must also be assigned and enabled
// on that agent in agent_mcp_server (Agent -> Capabilities -> MCP single source of truth).
func (h *Handler) buildCustomMCPConnectionsForPolicy(ctx context.Context, workspaceID, agentID pgtype.UUID, policy agentpolicy.Policy) ([]remotemcp.Connection, error) {
	if len(policy.AllowedCustomTools) == 0 {
		return nil, nil
	}
	servers, err := h.Queries.ListWorkspaceMcpServers(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	serversByName := make(map[string]db.WorkspaceMcpServer, len(servers))
	for _, s := range servers {
		serversByName[s.Name] = s
	}
	var assignedEnabled map[string]bool
	if agentID.Valid {
		bound, err := h.Queries.ListEnabledAgentMcpServers(ctx, agentID)
		if err != nil {
			return nil, err
		}
		assignedEnabled = make(map[string]bool, len(bound))
		for _, b := range bound {
			assignedEnabled[b.Name] = true
		}
	}
	allPins, err := h.Queries.ListApprovedWorkspaceMcpToolPins(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	pinsByServerTool := make(map[string]db.WorkspaceMcpToolPin, len(allPins))
	for _, pin := range allPins {
		pinsByServerTool[uuidToString(pin.ServerID)+"\x00"+pin.ToolName] = pin
	}

	conns := make([]remotemcp.Connection, 0, len(policy.AllowedCustomTools))
	for _, grant := range policy.AllowedCustomTools {
		srv, ok := serversByName[grant.Server]
		if !ok {
			return nil, fmt.Errorf("custom MCP server %q is missing from workspace", grant.Server)
		}
		if assignedEnabled != nil && !assignedEnabled[srv.Name] {
			return nil, fmt.Errorf("custom MCP server %q is not assigned and enabled on this agent", grant.Server)
		}
		srvID := uuidToString(srv.ID)
		endpoint, _, _, err := extractHTTPMcpServerConfig(srv.Config)
		if err != nil {
			return nil, fmt.Errorf("custom MCP server %q: %w", grant.Server, err)
		}
		approvedTools := make([]remotemcp.Tool, 0, len(grant.Tools))
		for _, tg := range grant.Tools {
			pin, ok := pinsByServerTool[srvID+"\x00"+tg.Name]
			if !ok || !pin.Approved || pin.SchemaDigest == "" {
				return nil, fmt.Errorf("custom MCP tool %q on server %q is not approved/pinned", tg.Name, grant.Server)
			}
			approvedTools = append(approvedTools, remotemcp.Tool{
				Name:         pin.ToolName,
				Description:  pin.Description,
				InputSchema:  pin.InputSchema,
				SchemaDigest: pin.SchemaDigest,
				Risk:         pin.Risk,
				MaxCalls:     tg.MaxCalls,
			})
		}
		toolSetDigest, err := remotemcp.ToolSetDigest(approvedTools)
		if err != nil {
			return nil, fmt.Errorf("compute tool set digest for %q: %w", grant.Server, err)
		}
		conns = append(conns, remotemcp.Connection{
			ContributionID:   remotemcp.WorkspaceMCPContributionPrefix + srvID,
			ContributionKey:  srv.Name,
			ServerName:       srv.Name,
			Endpoint:         endpoint,
			Transport:        "http",
			ProtocolVersions: remotemcp.SupportedProtocolVersions(),
			ApprovedTools:    approvedTools,
			ToolSchemaDigest: toolSetDigest,
			FailurePolicy:    "fail_closed",
		})
	}
	return conns, nil
}

// ResolveCustomMCPCredentials resolves just-in-time upstream HTTP headers for a
// custom HTTP MCP server pinned onto an active task's capability policy snapshot.
// Never returns secrets unless the task is running, policy revision matches, and
// the server is present in the task's pinned snapshot.
func (h *Handler) ResolveCustomMCPCredentials(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	if task.Status != "running" && task.Status != "dispatched" {
		writeError(w, http.StatusForbidden, "task is no longer active")
		return
	}
	serverID := strings.TrimPrefix(strings.TrimSpace(chi.URLParam(r, "serverId")), remotemcp.WorkspaceMCPContributionPrefix)
	serverUUID, ok := parseUUIDOrBadRequest(w, serverID, "server_id")
	if !ok {
		return
	}

	if len(task.CapabilityPolicySnapshot) == 0 {
		writeError(w, http.StatusForbidden, "task has no strict capability policy snapshot")
		return
	}
	var snap agentpolicy.Snapshot
	if err := json.Unmarshal(task.CapabilityPolicySnapshot, &snap); err != nil || !snap.IsStrict() {
		writeError(w, http.StatusForbidden, "invalid capability policy snapshot")
		return
	}
	// Verify live policy revision hasn't drifted.
	live, err := h.Queries.GetAgentCapabilityPolicy(r.Context(), db.GetAgentCapabilityPolicyParams{
		WorkspaceID: parseUUID(workspaceID),
		AgentID:     task.AgentID,
	})
	if err != nil || uuidToString(live.Revision) != snap.Revision || live.Mode != agentpolicy.ModeStrictAllowlist {
		writeError(w, http.StatusForbidden, "capability policy changed; start a new run")
		return
	}

	wantContribution := remotemcp.WorkspaceMCPContributionPrefix + uuidToString(serverUUID)
	allowedServer := false
	for _, conn := range snap.CustomConnections {
		if conn.ContributionID == wantContribution {
			allowedServer = true
			break
		}
	}
	if !allowedServer {
		writeError(w, http.StatusForbidden, "custom MCP server is not allowed by the task policy snapshot")
		return
	}

	srv, err := h.Queries.GetWorkspaceMcpServer(r.Context(), db.GetWorkspaceMcpServerParams{
		ID:          serverUUID,
		WorkspaceID: parseUUID(workspaceID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusGone, "custom MCP server was deleted")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load custom MCP server")
		return
	}
	_, _, headerMap, err := extractHTTPMcpServerConfig(srv.Config)
	if err != nil {
		writeError(w, http.StatusGone, "custom MCP server configuration is no longer valid")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"headers": headerMap,
	})
}

type daemonCapabilityAuditEvent struct {
	ServerID         string `json:"server_id,omitempty"`
	ServerName       string `json:"server_name"`
	ToolName         string `json:"tool_name"`
	SchemaDigest     string `json:"schema_digest"`
	ArgumentsSHA256  string `json:"arguments_sha256"`
	ArgumentsPreview string `json:"arguments_preview"`
	Status           string `json:"status"`
	ErrorCode        string `json:"error_code"`
	DurationMs       int32  `json:"duration_ms"`
}

var validCapabilityAuditStatuses = map[string]struct{}{
	"allowed":            {},
	"denied_policy":      {},
	"denied_schema":      {},
	"denied_drift":       {},
	"denied_limit":       {},
	"denied_claim":       {},
	"credential_revoked": {},
	"upstream_error":     {},
}

// RecordCapabilityBrokerAudit ingests structured tool-call audit records reported
// by the daemon broker for BOTH custom HTTP MCP tools and built-in strict MCP tools.
func (h *Handler) RecordCapabilityBrokerAudit(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req struct {
		Events []daemonCapabilityAuditEvent `json:"events"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	if len(req.Events) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"recorded": 0})
		return
	}
	if len(req.Events) > 64 {
		writeError(w, http.StatusBadRequest, "too many audit events in one batch (max 64)")
		return
	}

	var policyID, policyDigest string
	var policyVersionUUID pgtype.UUID
	if len(task.CapabilityPolicySnapshot) > 0 {
		var snap agentpolicy.Snapshot
		if err := json.Unmarshal(task.CapabilityPolicySnapshot, &snap); err == nil {
			policyID = snap.Policy.PolicyID
			policyDigest = snap.Policy.ContentSHA256
			if policyDigest == "" {
				policyDigest = snap.Digest
			}
			if snap.PolicyVersionID != "" {
				if parsed, err := uuid.Parse(snap.PolicyVersionID); err == nil {
					policyVersionUUID = pgtype.UUID{Bytes: parsed, Valid: true}
				}
			}
		}
	}

	wsUUID := parseUUID(workspaceID)
	recorded := 0
	for _, ev := range req.Events {
		if _, ok := validCapabilityAuditStatuses[ev.Status]; !ok {
			continue
		}
		serverName := strings.TrimSpace(ev.ServerName)
		if serverName == "" || serverName == "multica-builtin" {
			serverName = agentpolicy.BuiltinMCPServerName
		}
		toolName := strings.TrimSpace(ev.ToolName)
		if toolName == "" {
			continue
		}
		preview := ev.ArgumentsPreview
		if len(preview) > 512 {
			preview = preview[:512]
		}
		var srvUUID pgtype.UUID
		if sid := strings.TrimPrefix(strings.TrimSpace(ev.ServerID), remotemcp.WorkspaceMCPContributionPrefix); sid != "" {
			if parsed, err := uuid.Parse(sid); err == nil {
				srvUUID = pgtype.UUID{Bytes: parsed, Valid: true}
			}
		}
		durationMs := ev.DurationMs
		if durationMs < 0 {
			durationMs = 0
		}
		if err := h.Queries.InsertCapabilityBrokerAudit(r.Context(), db.InsertCapabilityBrokerAuditParams{
			ID:               pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:      wsUUID,
			TaskID:           task.ID,
			AgentID:          task.AgentID,
			PolicyID:         policyID,
			PolicyVersionID:  policyVersionUUID,
			PolicyDigest:     policyDigest,
			ServerID:         srvUUID,
			ServerName:       serverName,
			ToolName:         toolName,
			SchemaDigest:     strings.TrimSpace(ev.SchemaDigest),
			ArgumentsSha256:  strings.TrimSpace(ev.ArgumentsSHA256),
			ArgumentsPreview: preview,
			Status:           ev.Status,
			ErrorCode:        strings.TrimSpace(ev.ErrorCode),
			DurationMs:       durationMs,
		}); err == nil {
			recorded++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recorded": recorded})
}

type capabilityBrokerAuditResponse struct {
	ID               string `json:"id"`
	TaskID           string `json:"task_id"`
	AgentID          string `json:"agent_id"`
	PolicyID         string `json:"policy_id"`
	PolicyVersionID  string `json:"policy_version_id,omitempty"`
	PolicyDigest     string `json:"policy_digest"`
	ServerID         string `json:"server_id,omitempty"`
	ServerName       string `json:"server_name"`
	ToolName         string `json:"tool_name"`
	SchemaDigest     string `json:"schema_digest"`
	ArgumentsSHA256  string `json:"arguments_sha256"`
	ArgumentsPreview string `json:"arguments_preview"`
	Status           string `json:"status"`
	ErrorCode        string `json:"error_code"`
	DurationMs       int32  `json:"duration_ms"`
	CreatedAt        string `json:"created_at"`
}

// ListWorkspaceCapabilityAudit queries structured capability broker tool call
// audit entries in the workspace with optional agent/task/status/server/tool filters.
func (h *Handler) ListWorkspaceCapabilityAudit(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := int32(50)
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = int32(n)
		}
	}
	params := db.ListCapabilityBrokerAuditParams{
		WorkspaceID: wsUUID,
		PageLimit:   limit,
	}
	if raw := strings.TrimSpace(q.Get("agent_id")); raw != "" {
		uid, ok := parseUUIDOrBadRequest(w, raw, "agent_id")
		if !ok {
			return
		}
		params.AgentID = uid
	}
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" {
		uid, ok := parseUUIDOrBadRequest(w, raw, "task_id")
		if !ok {
			return
		}
		params.TaskID = uid
	}
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		params.Status = pgtype.Text{String: raw, Valid: true}
	}
	if raw := strings.TrimSpace(q.Get("server_name")); raw != "" {
		params.ServerName = pgtype.Text{String: raw, Valid: true}
	}
	if raw := strings.TrimSpace(q.Get("tool_name")); raw != "" {
		params.ToolName = pgtype.Text{String: raw, Valid: true}
	}

	rows, err := h.Queries.ListCapabilityBrokerAudit(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot list capability broker audit")
		return
	}
	items := make([]capabilityBrokerAuditResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, capabilityBrokerAuditResponse{
			ID:               uuidToString(row.ID),
			TaskID:           uuidToString(row.TaskID),
			AgentID:          uuidToString(row.AgentID),
			PolicyID:         row.PolicyID,
			PolicyVersionID:  uuidToString(row.PolicyVersionID),
			PolicyDigest:     row.PolicyDigest,
			ServerID:         uuidToString(row.ServerID),
			ServerName:       row.ServerName,
			ToolName:         row.ToolName,
			SchemaDigest:     row.SchemaDigest,
			ArgumentsSHA256:  row.ArgumentsSha256,
			ArgumentsPreview: row.ArgumentsPreview,
			Status:           row.Status,
			ErrorCode:        row.ErrorCode,
			DurationMs:       row.DurationMs,
			CreatedAt:        row.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
	})
}
