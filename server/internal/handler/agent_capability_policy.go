package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type agentCapabilityPolicyVersionResponse struct {
	ID            string             `json:"id"`
	WorkspaceID   string             `json:"workspace_id"`
	AgentID       string             `json:"agent_id"`
	VersionNum    int32              `json:"version_num"`
	SchemaVersion int32              `json:"schema_version"`
	Title         string             `json:"title"`
	Description   string             `json:"description"`
	SourceFormat  string             `json:"source_format"`
	RawSource     string             `json:"raw_source"`
	ContentSHA256 string             `json:"content_sha256"`
	Status        string             `json:"status"`
	CreatedBy     string             `json:"created_by,omitempty"`
	CreatedAt     string             `json:"created_at"`
	Compiled      agentpolicy.Policy `json:"compiled"`
}

type agentAssignedMCPToolResponse struct {
	ToolName     string `json:"tool_name"`
	Description  string `json:"description"`
	Risk         string `json:"risk"`
	SchemaDigest string `json:"schema_digest"`
}

type agentAssignedMCPServerResponse struct {
	ID            string                         `json:"id"`
	Name          string                         `json:"name"`
	Transport     string                         `json:"transport"`
	Enabled       bool                           `json:"enabled"`
	ApprovedTools []agentAssignedMCPToolResponse `json:"approved_tools"`
}

func toAgentCapabilityPolicyVersionResponse(row db.AgentCapabilityPolicyVersion) agentCapabilityPolicyVersionResponse {
	var compiled agentpolicy.Policy
	_ = json.Unmarshal(row.CompiledPolicy, &compiled)
	compiled = compiled.Clone()
	compiled.ContentSHA256 = row.ContentSha256
	compiled.SourceFormat = row.SourceFormat
	return agentCapabilityPolicyVersionResponse{
		ID:            uuidToString(row.ID),
		WorkspaceID:   uuidToString(row.WorkspaceID),
		AgentID:       uuidToString(row.AgentID),
		VersionNum:    row.VersionNum,
		SchemaVersion: row.SchemaVersion,
		Title:         row.Title,
		Description:   row.Description,
		SourceFormat:  row.SourceFormat,
		RawSource:     row.RawSource,
		ContentSHA256: row.ContentSha256,
		Status:        row.Status,
		CreatedBy:     uuidToString(row.CreatedBy),
		CreatedAt:     timestampToString(row.CreatedAt),
		Compiled:      compiled,
	}
}

// GetAgentCapabilityPolicyWorkspace returns everything needed for Agent -> Settings ->
// Capability Boundary Policy in one secret-free payload: current binding, agent-scoped
// immutable versions, always-on universal read-only tools, and the shared MCP servers
// assigned to this agent (from Agent -> Capabilities -> MCP) with their approved tool pins.
func (h *Handler) GetAgentCapabilityPolicyWorkspace(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	ctx := r.Context()

	current := map[string]any{
		"policy_id":          "",
		"policy_version_id":  "",
		"policy_version_num": 0,
		"policy_status":      "",
		"mode":               agentpolicy.ModeStandard,
		"project_id":         "",
		"config":             map[string]any{},
		"revision":           "",
		"policy":             nil,
	}
	if row, err := h.Queries.GetAgentCapabilityPolicy(ctx, db.GetAgentCapabilityPolicyParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
	}); err == nil {
		var overrides map[string]any
		_ = json.Unmarshal(row.Config, &overrides)
		if overrides == nil {
			overrides = map[string]any{}
		}
		var resolved *agentpolicy.Policy
		var versionNum int32
		var status string
		if row.Mode == agentpolicy.ModeStrictAllowlist && row.PolicyID != "" {
			if p, vNum, st, rErr := h.resolveBoundPolicy(ctx, agent.WorkspaceID, row); rErr == nil {
				if row.ProjectID.Valid {
					p.Scope.ProjectScope = "bound_project"
				}
				resolved = &p
				versionNum = vNum
				status = st
			}
		}
		current["policy_id"] = row.PolicyID
		current["policy_version_id"] = uuidToString(row.PolicyVersionID)
		current["policy_version_num"] = versionNum
		current["policy_status"] = status
		current["mode"] = row.Mode
		current["project_id"] = uuidToString(row.ProjectID)
		current["config"] = overrides
		current["revision"] = uuidToString(row.Revision)
		current["policy"] = resolved
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "cannot load agent capability policy")
		return
	}

	versionRows, err := h.Queries.ListAgentCapabilityPolicyVersions(ctx, db.ListAgentCapabilityPolicyVersionsParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot list agent capability policy versions")
		return
	}
	versions := make([]agentCapabilityPolicyVersionResponse, 0, len(versionRows))
	for _, vr := range versionRows {
		versions = append(versions, toAgentCapabilityPolicyVersionResponse(vr))
	}

	boundRows, err := h.Queries.ListAgentMcpServers(ctx, agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load agent MCP servers")
		return
	}
	allPins, err := h.Queries.ListApprovedWorkspaceMcpToolPins(ctx, agent.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load approved MCP tool pins")
		return
	}
	pinsByServer := make(map[string][]agentAssignedMCPToolResponse)
	for _, pin := range allPins {
		if !pin.Approved || pin.SchemaDigest == "" {
			continue
		}
		sid := uuidToString(pin.ServerID)
		pinsByServer[sid] = append(pinsByServer[sid], agentAssignedMCPToolResponse{
			ToolName:     pin.ToolName,
			Description:  pin.Description,
			Risk:         pin.Risk,
			SchemaDigest: pin.SchemaDigest,
		})
	}

	assignedServers := make([]agentAssignedMCPServerResponse, 0, len(boundRows))
	for _, srv := range boundRows {
		sid := uuidToString(srv.ID)
		tools := pinsByServer[sid]
		if tools == nil {
			tools = []agentAssignedMCPToolResponse{}
		}
		assignedServers = append(assignedServers, agentAssignedMCPServerResponse{
			ID:            sid,
			Name:          srv.Name,
			Transport:     mcpTransportOf(srv.Config),
			Enabled:       srv.Enabled,
			ApprovedTools: tools,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"current":              current,
		"versions":             versions,
		"universal_tools":      agentpolicy.UniversalPlatformTools(),
		"assigned_mcp_servers": assignedServers,
	})
}

// validateAgentCustomMCPGrants checks that every allowed_custom_tools entry references
// a shared HTTP MCP server assigned AND enabled on this agent in agent_mcp_server,
// and that every granted tool is approved in workspace_mcp_tool_pin.
func (h *Handler) validateAgentCustomMCPGrants(ctx context.Context, workspaceID, agentID pgtype.UUID, grants []agentpolicy.CustomServerGrant) ([]agentpolicy.ValidationError, error) {
	if len(grants) == 0 {
		return nil, nil
	}
	boundRows, err := h.Queries.ListAgentMcpServers(ctx, agentID)
	if err != nil {
		return nil, err
	}
	boundByName := make(map[string]db.ListAgentMcpServersRow, len(boundRows))
	for _, b := range boundRows {
		boundByName[b.Name] = b
	}
	pins, err := h.Queries.ListApprovedWorkspaceMcpToolPins(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	approvedByServerTool := make(map[string]db.WorkspaceMcpToolPin, len(pins))
	for _, pin := range pins {
		if pin.Approved && pin.SchemaDigest != "" {
			approvedByServerTool[uuidToString(pin.ServerID)+"\x00"+pin.ToolName] = pin
		}
	}

	var errs []agentpolicy.ValidationError
	for i, grant := range grants {
		path := fmt.Sprintf("allowed_custom_tools[%d]", i)
		srv, ok := boundByName[grant.Server]
		if !ok {
			errs = append(errs, agentpolicy.ValidationError{
				Path:    path + ".server",
				Code:    "mcp_server_not_assigned",
				Message: fmt.Sprintf("MCP server %q is not assigned to this agent; add it in Capabilities -> MCP first", grant.Server),
			})
			continue
		}
		if !srv.Enabled {
			errs = append(errs, agentpolicy.ValidationError{
				Path:    path + ".server",
				Code:    "mcp_server_disabled",
				Message: fmt.Sprintf("MCP server %q is currently disabled on this agent; enable it in Capabilities -> MCP first", grant.Server),
			})
			continue
		}
		if mcpTransportOf(srv.Config) != "http" {
			errs = append(errs, agentpolicy.ValidationError{
				Path:    path + ".server",
				Code:    "unsupported_mcp_transport",
				Message: fmt.Sprintf("MCP server %q uses transport %q; strict capability policies only allow HTTP MCP servers", grant.Server, mcpTransportOf(srv.Config)),
			})
			continue
		}
		srvID := uuidToString(srv.ID)
		for j, tg := range grant.Tools {
			if _, ok := approvedByServerTool[srvID+"\x00"+tg.Name]; !ok {
				errs = append(errs, agentpolicy.ValidationError{
					Path:    fmt.Sprintf("%s.tools[%d]", path, j),
					Code:    "unpinned_custom_tool",
					Message: fmt.Sprintf("tool %q on MCP server %q is not approved/pinned in Workspace Settings -> MCP Servers", tg.Name, grant.Server),
				})
			}
		}
	}
	return errs, nil
}

// ValidateAgentCapabilityPolicy validates a Schema v2 YAML/JSON capability policy
// against AST rules, this agent's assigned MCP servers, and workspace tool pins.
func (h *Handler) ValidateAgentCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var req struct {
		SourceFormat string `json:"source_format"`
		RawSource    string `json:"raw_source"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	compiled := agentpolicy.CompileSource(req.RawSource, req.SourceFormat, agentpolicy.CompileOptions{})
	allErrors := append([]agentpolicy.ValidationError(nil), compiled.Errors...)
	if compiled.Valid() && len(compiled.Policy.AllowedCustomTools) > 0 {
		refErrs, err := h.validateAgentCustomMCPGrants(r.Context(), agent.WorkspaceID, agent.ID, compiled.Policy.AllowedCustomTools)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot verify assigned MCP servers")
			return
		}
		allErrors = append(allErrors, refErrs...)
	}
	if len(allErrors) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid":         false,
			"source_format": compiled.SourceFormat,
			"errors":        allErrors,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":          true,
		"source_format":  compiled.SourceFormat,
		"content_sha256": compiled.ContentSHA256,
		"policy":         compiled.Policy,
		"errors":         []agentpolicy.ValidationError{},
	})
}

// CreateAgentCapabilityPolicyVersion creates a new immutable capability policy version
// scoped to this agent — either from visual server/tool checkboxes (`selected_servers`)
// or from raw Schema v2 YAML/JSON (`raw_source`) — and optionally activates it.
func (h *Handler) CreateAgentCapabilityPolicyVersion(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.requireAgentConfigurationWriter(w, r)
	if !ok {
		return
	}
	var req struct {
		SourceFormat    string                                 `json:"source_format"`
		RawSource       string                                 `json:"raw_source"`
		Title           string                                 `json:"title"`
		Description     string                                 `json:"description"`
		ProjectID       string                                 `json:"project_id"`
		SelectedServers []agentpolicy.SelectedCapabilityServer `json:"selected_servers"`
		Activate        *bool                                  `json:"activate"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}

	ctx := r.Context()
	rawSource := req.RawSource
	sourceFormat := req.SourceFormat

	// Visual mode: resolve selected_servers into canonical Schema v2 YAML.
	if strings.TrimSpace(rawSource) == "" && len(req.SelectedServers) > 0 {
		boundRows, err := h.Queries.ListAgentMcpServers(ctx, agent.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot load agent MCP servers")
			return
		}
		boundByID := make(map[string]db.ListAgentMcpServersRow, len(boundRows))
		for _, b := range boundRows {
			boundByID[uuidToString(b.ID)] = b
		}
		customGrants := make([]agentpolicy.CustomServerGrant, 0, len(req.SelectedServers))
		for _, sel := range req.SelectedServers {
			srv, exists := boundByID[strings.TrimSpace(sel.ServerID)]
			if !exists {
				writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
					"error": "policy validation failed",
					"errors": []agentpolicy.ValidationError{{
						Path:    "selected_servers",
						Code:    "mcp_server_not_assigned",
						Message: fmt.Sprintf("MCP server %q is not assigned to this agent", sel.ServerID),
					}},
				})
				return
			}
			if len(sel.Tools) == 0 {
				continue
			}
			customGrants = append(customGrants, agentpolicy.CustomServerGrant{
				Server: srv.Name,
				Tools:  sel.Tools,
			})
		}
		if len(customGrants) == 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error": "policy validation failed",
				"errors": []agentpolicy.ValidationError{{
					Path:    "selected_servers",
					Code:    "empty_tool_allowlist",
					Message: "select at least one approved MCP tool before saving strict capability policy",
				}},
			})
			return
		}
		yamlSrc, err := agentpolicy.ComposeAgentPolicyYAML(
			agentpolicy.PolicyAgentCustom,
			req.Title,
			req.Description,
			req.ProjectID,
			customGrants,
		)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot compose capability policy YAML")
			return
		}
		rawSource = yamlSrc
		sourceFormat = "yaml"
	}

	compiled := agentpolicy.CompileSource(rawSource, sourceFormat, agentpolicy.CompileOptions{})
	allErrors := append([]agentpolicy.ValidationError(nil), compiled.Errors...)
	if compiled.Valid() && len(compiled.Policy.AllowedCustomTools) > 0 {
		refErrs, err := h.validateAgentCustomMCPGrants(ctx, agent.WorkspaceID, agent.ID, compiled.Policy.AllowedCustomTools)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot verify assigned MCP servers")
			return
		}
		allErrors = append(allErrors, refErrs...)
	}
	if len(allErrors) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  "policy validation failed",
			"errors": allErrors,
		})
		return
	}

	var projectUUID pgtype.UUID
	if req.ProjectID != "" {
		pid, ok := parseUUIDOrBadRequest(w, req.ProjectID, "project_id")
		if !ok {
			return
		}
		proj, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: pid, WorkspaceID: agent.WorkspaceID})
		if err != nil || proj.WorkspaceID != agent.WorkspaceID {
			writeError(w, http.StatusBadRequest, "project not found in this workspace")
			return
		}
		projectUUID = pid
	}

	actorUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot start transaction")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	nextVer, err := qtx.NextAgentCapabilityPolicyVersionNum(ctx, db.NextAgentCapabilityPolicyVersionNumParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot allocate policy version number")
		return
	}
	compiledJSON, err := json.Marshal(compiled.Policy)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot serialize compiled policy")
		return
	}
	verRow, err := qtx.CreateAgentCapabilityPolicyVersion(ctx, db.CreateAgentCapabilityPolicyVersionParams{
		ID:             pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:    agent.WorkspaceID,
		AgentID:        agent.ID,
		VersionNum:     nextVer,
		SchemaVersion:  int32(compiled.Policy.SchemaVersion),
		Title:          compiled.Policy.Title,
		Description:    compiled.Policy.Description,
		SourceFormat:   compiled.SourceFormat,
		RawSource:      rawSource,
		CompiledPolicy: compiledJSON,
		ContentSha256:  compiled.ContentSHA256,
		CreatedBy:      actorUUID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot persist agent capability policy version")
		return
	}

	var current map[string]any
	if activate {
		rev := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		policyID := compiled.Policy.PolicyID
		if policyID == "" {
			policyID = agentpolicy.PolicyAgentCustom
		}
		boundRow, err := qtx.PutAgentCapabilityPolicy(ctx, db.PutAgentCapabilityPolicyParams{
			WorkspaceID:     agent.WorkspaceID,
			AgentID:         agent.ID,
			PolicyID:        policyID,
			PolicyVersionID: verRow.ID,
			Mode:            agentpolicy.ModeStrictAllowlist,
			ProjectID:       projectUUID,
			Config:          []byte(`{}`),
			Revision:        rev,
			UpdatedBy:       actorUUID,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot activate agent capability policy version")
			return
		}
		resolved := compiled.Policy
		if projectUUID.Valid {
			resolved.Scope.ProjectScope = "bound_project"
		}
		current = map[string]any{
			"policy_id":          boundRow.PolicyID,
			"policy_version_id":  uuidToString(boundRow.PolicyVersionID),
			"policy_version_num": verRow.VersionNum,
			"policy_status":      verRow.Status,
			"mode":               boundRow.Mode,
			"project_id":         uuidToString(boundRow.ProjectID),
			"config":             map[string]any{},
			"revision":           uuidToString(boundRow.Revision),
			"policy":             &resolved,
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot commit agent capability policy version")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"version": toAgentCapabilityPolicyVersionResponse(verRow),
		"current": current,
	})
}

// DeprecateAgentCapabilityPolicyVersion marks an agent's immutable policy version as deprecated.
func (h *Handler) DeprecateAgentCapabilityPolicyVersion(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.requireAgentConfigurationWriter(w, r)
	if !ok {
		return
	}
	versionUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	row, err := h.Queries.DeprecateAgentCapabilityPolicyVersion(r.Context(), db.DeprecateAgentCapabilityPolicyVersionParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
		ID:          versionUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "agent capability policy version not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot deprecate agent capability policy version")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": toAgentCapabilityPolicyVersionResponse(row),
	})
}

// ListAgentCapabilityAudit returns broker enforcement audit entries scoped strictly to this agent.
func (h *Handler) ListAgentCapabilityAudit(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	q := r.URL.Query()
	params := db.ListCapabilityBrokerAuditParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
		PageLimit:   100,
	}
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" {
		id, ok := parseUUIDOrBadRequest(w, raw, "task_id")
		if !ok {
			return
		}
		params.TaskID = id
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
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			params.PageLimit = int32(n)
		}
	}
	rows, err := h.Queries.ListCapabilityBrokerAudit(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot list capability audit log")
		return
	}
	out := make([]capabilityBrokerAuditResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, capabilityBrokerAuditResponse{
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
			CreatedAt:        timestampToString(row.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
