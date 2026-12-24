package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
)

type workspaceCapabilityPolicyVersionResponse struct {
	ID             string             `json:"id"`
	PolicyID       string             `json:"policy_id"`
	VersionNum     int32              `json:"version_num"`
	SchemaVersion  int32              `json:"schema_version"`
	Title          string             `json:"title"`
	Description    string             `json:"description"`
	SourceFormat   string             `json:"source_format"`
	RawSource      string             `json:"raw_source"`
	CompiledPolicy agentpolicy.Policy `json:"compiled_policy"`
	ContentSHA256  string             `json:"content_sha256"`
	Status         string             `json:"status"`
	CreatedBy      string             `json:"created_by"`
	CreatedAt      string             `json:"created_at"`
}

type workspaceCapabilityPolicyGroupResponse struct {
	PolicyID        string                                     `json:"policy_id"`
	Title           string                                     `json:"title"`
	Description     string                                     `json:"description"`
	Domain          string                                     `json:"domain"`
	LatestVersion   int32                                      `json:"latest_version"`
	ActiveVersionID string                                     `json:"active_version_id"`
	Versions        []workspaceCapabilityPolicyVersionResponse `json:"versions"`
}

type workspaceCapabilityPolicySourceRequest struct {
	Source       string `json:"source"`
	SourceFormat string `json:"source_format"`
}

func toWorkspaceCapabilityPolicyVersionResponse(row db.WorkspaceCapabilityPolicy) workspaceCapabilityPolicyVersionResponse {
	var compiled agentpolicy.Policy
	_ = json.Unmarshal(row.CompiledPolicy, &compiled)
	compiled = compiled.Clone()
	compiled.ContentSHA256 = row.ContentSha256
	compiled.SourceFormat = row.SourceFormat
	return workspaceCapabilityPolicyVersionResponse{
		ID:             uuidToString(row.ID),
		PolicyID:       row.PolicyID,
		VersionNum:     row.VersionNum,
		SchemaVersion:  row.SchemaVersion,
		Title:          row.Title,
		Description:    row.Description,
		SourceFormat:   row.SourceFormat,
		RawSource:      row.RawSource,
		CompiledPolicy: compiled,
		ContentSHA256:  row.ContentSha256,
		Status:         row.Status,
		CreatedBy:      uuidToString(row.CreatedBy),
		CreatedAt:      row.CreatedAt.Time.UTC().Format(time.RFC3339),
	}
}

// requireWorkspaceCapabilityPolicyWriter ensures only a human workspace owner or
// admin can author, validate, or deprecate custom capability policies.
func (h *Handler) requireWorkspaceCapabilityPolicyWriter(w http.ResponseWriter, r *http.Request, workspaceID string) bool {
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return false
	}
	if actorType, _ := h.resolveActor(r, requestUserID(r), workspaceID); actorType == "agent" {
		writeError(w, http.StatusForbidden, "agents cannot modify workspace capability policies")
		return false
	}
	if !roleAllowed(member.Role, "owner", "admin") {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return false
	}
	return true
}

// validateCustomToolsAgainstWorkspace verifies that every custom MCP server
// referenced in allowed_custom_tools exists in the workspace, uses HTTP transport,
// and has every requested tool approved and schema-pinned in workspace_mcp_tool_pin.
func (h *Handler) validateCustomToolsAgainstWorkspace(ctx context.Context, workspaceID pgtype.UUID, policy agentpolicy.Policy) ([]agentpolicy.ValidationError, error) {
	if len(policy.AllowedCustomTools) == 0 {
		return nil, nil
	}
	servers, err := h.Queries.ListWorkspaceMcpServers(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]db.WorkspaceMcpServer, len(servers))
	for _, s := range servers {
		byName[s.Name] = s
	}
	allPins, err := h.Queries.ListApprovedWorkspaceMcpToolPins(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	approvedPins := make(map[string]db.WorkspaceMcpToolPin, len(allPins))
	for _, pin := range allPins {
		approvedPins[uuidToString(pin.ServerID)+"\x00"+pin.ToolName] = pin
	}

	var errs []agentpolicy.ValidationError
	for idx, grant := range policy.AllowedCustomTools {
		path := fmt.Sprintf("allowed_custom_tools[%d].server", idx)
		srv, ok := byName[grant.Server]
		if !ok {
			errs = append(errs, agentpolicy.ValidationError{
				Path:    path,
				Line:    1,
				Column:  1,
				Code:    "unknown_mcp_server",
				Message: fmt.Sprintf("MCP server %q does not exist in this workspace", grant.Server),
			})
			continue
		}
		transport := mcpTransportOf(srv.Config)
		if transport != "http" {
			errs = append(errs, agentpolicy.ValidationError{
				Path:    path,
				Line:    1,
				Column:  1,
				Code:    "unsupported_mcp_transport",
				Message: fmt.Sprintf("MCP server %q uses transport %q; strict capability policies only allow HTTP MCP servers", grant.Server, transport),
			})
			continue
		}
		srvID := uuidToString(srv.ID)
		for tIdx, tg := range grant.Tools {
			pin, pinned := approvedPins[srvID+"\x00"+tg.Name]
			if !pinned || !pin.Approved || pin.SchemaDigest == "" {
				errs = append(errs, agentpolicy.ValidationError{
					Path:    fmt.Sprintf("allowed_custom_tools[%d].tools[%d]", idx, tIdx),
					Line:    1,
					Column:  1,
					Code:    "unpinned_custom_tool",
					Message: fmt.Sprintf("tool %q on MCP server %q is not discovered and approved; discover and pin it in Workspace MCP settings first", tg.Name, grant.Server),
				})
			}
		}
	}
	return errs, nil
}

// ListCapabilityPolicies returns all built-in domain capability policy templates.
func (h *Handler) ListCapabilityPolicies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"policies": agentpolicy.Builtins(),
	})
}

// ListWorkspaceCapabilityPolicies returns built-in templates alongside immutable
// custom capability policy versions published in the workspace.
func (h *Handler) ListWorkspaceCapabilityPolicies(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	rows, err := h.Queries.ListWorkspaceCapabilityPolicies(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot list capability policies")
		return
	}
	groups := make([]workspaceCapabilityPolicyGroupResponse, 0)
	groupIndex := make(map[string]int)
	for _, row := range rows {
		ver := toWorkspaceCapabilityPolicyVersionResponse(row)
		idx, exists := groupIndex[row.PolicyID]
		if !exists {
			idx = len(groups)
			groupIndex[row.PolicyID] = idx
			groups = append(groups, workspaceCapabilityPolicyGroupResponse{
				PolicyID:      row.PolicyID,
				Title:         ver.Title,
				Description:   ver.Description,
				Domain:        ver.CompiledPolicy.Domain,
				LatestVersion: ver.VersionNum,
				Versions:      []workspaceCapabilityPolicyVersionResponse{},
			})
		}
		groups[idx].Versions = append(groups[idx].Versions, ver)
		if ver.Status == "active" && groups[idx].ActiveVersionID == "" {
			groups[idx].ActiveVersionID = ver.ID
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"builtins":             agentpolicy.Builtins(),
		"custom_policies":      groups,
		"strict_builtin_tools": agentpolicy.StrictBuiltinTools(),
	})
}

// ValidateWorkspaceCapabilityPolicy parses and validates a YAML/JSON capability
// policy without persisting it, returning exact line/column diagnostics.
func (h *Handler) ValidateWorkspaceCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireWorkspaceCapabilityPolicyWriter(w, r, workspaceID) {
		return
	}
	var req workspaceCapabilityPolicySourceRequest
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	res := agentpolicy.CompileSource(req.Source, req.SourceFormat, agentpolicy.CompileOptions{})
	if res.Valid() {
		wsErrs, err := h.validateCustomToolsAgainstWorkspace(r.Context(), wsUUID, res.Policy)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot validate custom MCP servers")
			return
		}
		if len(wsErrs) > 0 {
			res.Errors = append(res.Errors, wsErrs...)
		}
	}
	var compiled *agentpolicy.Policy
	if res.Valid() {
		p := res.Policy
		compiled = &p
	}
	errs := res.Errors
	if errs == nil {
		errs = []agentpolicy.ValidationError{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":          res.Valid(),
		"source_format":  res.SourceFormat,
		"content_sha256": res.ContentSHA256,
		"policy":         compiled,
		"errors":         errs,
	})
}

// CreateWorkspaceCapabilityPolicy validates and publishes a new immutable version
// of a custom capability policy in the workspace.
func (h *Handler) CreateWorkspaceCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireWorkspaceCapabilityPolicyWriter(w, r, workspaceID) {
		return
	}
	actorUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	var req workspaceCapabilityPolicySourceRequest
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	res := agentpolicy.CompileSource(req.Source, req.SourceFormat, agentpolicy.CompileOptions{})
	if res.Valid() {
		wsErrs, err := h.validateCustomToolsAgainstWorkspace(r.Context(), wsUUID, res.Policy)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot validate custom MCP servers")
			return
		}
		if len(wsErrs) > 0 {
			res.Errors = append(res.Errors, wsErrs...)
		}
	}
	if !res.Valid() {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  "capability policy validation failed",
			"errors": res.Errors,
		})
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.LockWorkspaceForChatSessionCreate(r.Context(), wsUUID); err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	nextVer, err := qtx.NextWorkspaceCapabilityPolicyVersion(r.Context(), db.NextWorkspaceCapabilityPolicyVersionParams{
		WorkspaceID: wsUUID,
		PolicyID:    res.Policy.PolicyID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot determine next policy version")
		return
	}
	row, err := qtx.CreateWorkspaceCapabilityPolicy(r.Context(), db.CreateWorkspaceCapabilityPolicyParams{
		ID:             pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:    wsUUID,
		PolicyID:       res.Policy.PolicyID,
		VersionNum:     nextVer,
		SchemaVersion:  int32(res.Policy.SchemaVersion),
		Title:          res.Policy.Title,
		Description:    res.Policy.Description,
		SourceFormat:   res.SourceFormat,
		RawSource:      req.Source,
		CompiledPolicy: res.CanonicalJSON,
		ContentSha256:  res.ContentSHA256,
		CreatedBy:      actorUUID,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "concurrent version publish conflict; please retry")
			return
		}
		writeError(w, http.StatusInternalServerError, "cannot publish capability policy")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot commit capability policy")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"version": toWorkspaceCapabilityPolicyVersionResponse(row),
	})
}

// DeprecateWorkspaceCapabilityPolicy marks an immutable policy version as deprecated
// without deleting it so historical task audit trails remain reproducible.
func (h *Handler) DeprecateWorkspaceCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireWorkspaceCapabilityPolicyWriter(w, r, workspaceID) {
		return
	}
	versionUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "policyVersionId"), "policy_version_id")
	if !ok {
		return
	}
	row, err := h.Queries.DeprecateWorkspaceCapabilityPolicy(r.Context(), db.DeprecateWorkspaceCapabilityPolicyParams{
		WorkspaceID: wsUUID,
		ID:          versionUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "capability policy version not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot deprecate capability policy")
		return
	}
	boundCount, _ := h.Queries.CountAgentsBoundToCapabilityPolicyVersion(r.Context(), db.CountAgentsBoundToCapabilityPolicyVersionParams{
		WorkspaceID:     wsUUID,
		PolicyVersionID: versionUUID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"version":           toWorkspaceCapabilityPolicyVersionResponse(row),
		"bound_agent_count": boundCount,
	})
}

// resolveBoundPolicy loads the compiled Policy referenced by an agent_capability_policy row.
// Checks agent-scoped immutable versions first, then falls back to legacy workspace versions or built-in templates.
func (h *Handler) resolveBoundPolicy(ctx context.Context, workspaceID pgtype.UUID, row db.AgentCapabilityPolicy) (agentpolicy.Policy, int32, string, error) {
	if row.PolicyVersionID.Valid {
		if agentVer, err := h.Queries.GetAgentCapabilityPolicyVersionByID(ctx, db.GetAgentCapabilityPolicyVersionByIDParams{
			WorkspaceID: workspaceID,
			AgentID:     row.AgentID,
			ID:          row.PolicyVersionID,
		}); err == nil {
			var compiled agentpolicy.Policy
			if err := json.Unmarshal(agentVer.CompiledPolicy, &compiled); err != nil {
				return agentpolicy.Policy{}, 0, "", errors.New("corrupt compiled capability policy")
			}
			compiled = compiled.Clone()
			compiled.ContentSHA256 = agentVer.ContentSha256
			compiled.SourceFormat = agentVer.SourceFormat
			return compiled, agentVer.VersionNum, agentVer.Status, nil
		}
		ver, err := h.Queries.GetWorkspaceCapabilityPolicyByID(ctx, db.GetWorkspaceCapabilityPolicyByIDParams{
			WorkspaceID: workspaceID,
			ID:          row.PolicyVersionID,
		})
		if err != nil {
			return agentpolicy.Policy{}, 0, "", errors.New("bound capability policy version not found")
		}
		var compiled agentpolicy.Policy
		if err := json.Unmarshal(ver.CompiledPolicy, &compiled); err != nil {
			return agentpolicy.Policy{}, 0, "", errors.New("corrupt compiled capability policy")
		}
		compiled = compiled.Clone()
		compiled.ContentSHA256 = ver.ContentSha256
		compiled.SourceFormat = ver.SourceFormat
		return compiled, ver.VersionNum, ver.Status, nil
	}
	p, ok := agentpolicy.Lookup(row.PolicyID)
	if !ok {
		return agentpolicy.Policy{}, 0, "", errors.New("bound capability policy template not found")
	}
	return p, 0, "active", nil
}

// GetAgentCapabilityPolicy returns an agent's current capability policy binding.
func (h *Handler) GetAgentCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	resp := map[string]any{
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
	row, err := h.Queries.GetAgentCapabilityPolicy(r.Context(), db.GetAgentCapabilityPolicyParams{
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
	})
	if err == nil {
		var overrides map[string]any
		_ = json.Unmarshal(row.Config, &overrides)
		if overrides == nil {
			overrides = map[string]any{}
		}
		var resolved *agentpolicy.Policy
		var versionNum int32
		var status string
		if row.Mode == agentpolicy.ModeStrictAllowlist && row.PolicyID != "" {
			if p, vNum, st, rErr := h.resolveBoundPolicy(r.Context(), agent.WorkspaceID, row); rErr == nil {
				if row.ProjectID.Valid {
					p.Scope.ProjectScope = "bound_project"
				}
				resolved = &p
				versionNum = vNum
				status = st
			}
		}
		resp["policy_id"] = row.PolicyID
		resp["policy_version_id"] = uuidToString(row.PolicyVersionID)
		resp["policy_version_num"] = versionNum
		resp["policy_status"] = status
		resp["mode"] = row.Mode
		resp["project_id"] = uuidToString(row.ProjectID)
		resp["config"] = overrides
		resp["revision"] = uuidToString(row.Revision)
		resp["policy"] = resolved
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "cannot read capability policy")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// SaveAgentCapabilityPolicy binds or clears a declarative capability policy on an agent.
func (h *Handler) SaveAgentCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.requireAgentConfigurationWriter(w, r)
	if !ok {
		return
	}
	var req agentpolicy.Config
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	if req.Mode == "" {
		req.Mode = agentpolicy.ModeStandard
	}

	var (
		policy          agentpolicy.Policy
		policyID        string
		policyVersionID pgtype.UUID
		versionNum      int32
		policyStatus    string
	)
	if req.Mode == agentpolicy.ModeStrictAllowlist && req.PolicyVersionID != "" {
		verUUID, ok := parseUUIDOrBadRequest(w, req.PolicyVersionID, "policy_version_id")
		if !ok {
			return
		}
		if agentVer, err := h.Queries.GetAgentCapabilityPolicyVersionByID(r.Context(), db.GetAgentCapabilityPolicyVersionByIDParams{
			WorkspaceID: agent.WorkspaceID,
			AgentID:     agent.ID,
			ID:          verUUID,
		}); err == nil {
			if agentVer.Status != "active" {
				writeError(w, http.StatusBadRequest, "cannot bind a deprecated capability policy version")
				return
			}
			if err := json.Unmarshal(agentVer.CompiledPolicy, &policy); err != nil {
				writeError(w, http.StatusInternalServerError, "corrupt compiled capability policy")
				return
			}
			policy = policy.Clone()
			policy.ContentSHA256 = agentVer.ContentSha256
			policy.SourceFormat = agentVer.SourceFormat
			if req.ProjectID != "" {
				policy.Scope.ProjectScope = "bound_project"
			}
			policyID = policy.PolicyID
			if policyID == "" {
				policyID = agentpolicy.PolicyAgentCustom
			}
			policyVersionID = agentVer.ID
			versionNum = agentVer.VersionNum
			policyStatus = agentVer.Status
		} else {
			verRow, err := h.Queries.GetWorkspaceCapabilityPolicyByID(r.Context(), db.GetWorkspaceCapabilityPolicyByIDParams{
				WorkspaceID: agent.WorkspaceID,
				ID:          verUUID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "capability policy version not found for this agent")
				return
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "cannot load capability policy version")
				return
			}
			if verRow.Status != "active" {
				writeError(w, http.StatusBadRequest, "cannot bind a deprecated capability policy version")
				return
			}
			if err := json.Unmarshal(verRow.CompiledPolicy, &policy); err != nil {
				writeError(w, http.StatusInternalServerError, "corrupt compiled capability policy")
				return
			}
			policy = policy.Clone()
			policy.ContentSHA256 = verRow.ContentSha256
			policy.SourceFormat = verRow.SourceFormat
			if req.ProjectID != "" {
				policy.Scope.ProjectScope = "bound_project"
			}
			policyID = verRow.PolicyID
			policyVersionID = verRow.ID
			versionNum = verRow.VersionNum
			policyStatus = verRow.Status
		}
	} else {
		var err error
		policy, err = agentpolicy.ValidateConfig(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		policyID = req.PolicyID
		if policy.Mode == agentpolicy.ModeStrictAllowlist {
			policyStatus = "active"
		}
	}

	var projectUUID pgtype.UUID
	if req.ProjectID != "" {
		pid, ok := parseUUIDOrBadRequest(w, req.ProjectID, "project_id")
		if !ok {
			return
		}
		proj, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: pid, WorkspaceID: agent.WorkspaceID})
		if err != nil || proj.WorkspaceID != agent.WorkspaceID {
			writeError(w, http.StatusBadRequest, "project not found in this workspace")
			return
		}
		projectUUID = pid
	}
	if req.Overrides == nil {
		req.Overrides = map[string]any{}
	}
	rawCfg, _ := json.Marshal(req.Overrides)
	actorUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	rev := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	row, err := h.Queries.PutAgentCapabilityPolicy(r.Context(), db.PutAgentCapabilityPolicyParams{
		WorkspaceID:     agent.WorkspaceID,
		AgentID:         agent.ID,
		PolicyID:        policyID,
		PolicyVersionID: policyVersionID,
		Mode:            policy.Mode,
		ProjectID:       projectUUID,
		Config:          rawCfg,
		Revision:        rev,
		UpdatedBy:       actorUUID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save capability policy")
		return
	}
	var resolved *agentpolicy.Policy
	if policy.Mode == agentpolicy.ModeStrictAllowlist {
		resolved = &policy
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy_id":          row.PolicyID,
		"policy_version_id":  uuidToString(row.PolicyVersionID),
		"policy_version_num": versionNum,
		"policy_status":      policyStatus,
		"mode":               row.Mode,
		"project_id":         uuidToString(row.ProjectID),
		"config":             req.Overrides,
		"revision":           uuidToString(row.Revision),
		"policy":             resolved,
	})
}

// pinTaskCapabilityPolicy snapshots the agent's active capability policy onto
// agent_task_queue when a task is claimed. Returns nil when standard mode.
func (h *Handler) pinTaskCapabilityPolicy(ctx context.Context, task *db.AgentTaskQueue, workspaceID pgtype.UUID) (*agentpolicy.Snapshot, error) {
	if len(task.CapabilityPolicySnapshot) > 0 {
		var existing agentpolicy.Snapshot
		if err := json.Unmarshal(task.CapabilityPolicySnapshot, &existing); err == nil {
			return &existing, nil
		}
	}
	row, err := h.Queries.GetAgentCapabilityPolicy(ctx, db.GetAgentCapabilityPolicyParams{
		WorkspaceID: workspaceID,
		AgentID:     task.AgentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Mode != agentpolicy.ModeStrictAllowlist || row.PolicyID == "" {
		return nil, nil
	}
	policy, _, _, err := h.resolveBoundPolicy(ctx, workspaceID, row)
	if err != nil {
		return nil, err
	}
	snap, err := agentpolicy.BuildVersionedSnapshot(policy, uuidToString(row.Revision), uuidToString(row.PolicyVersionID), uuidToString(row.ProjectID))
	if err != nil {
		return nil, err
	}
	if len(policy.AllowedCustomTools) > 0 {
		customConns, err := h.buildCustomMCPConnectionsForPolicy(ctx, workspaceID, task.AgentID, policy)
		if err != nil {
			return nil, err
		}
		snap.CustomConnections = customConns
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	pinned, err := h.Queries.PinTaskCapabilityPolicy(ctx, db.PinTaskCapabilityPolicyParams{
		ID:       task.ID,
		AgentID:  task.AgentID,
		Snapshot: raw,
	})
	if err != nil {
		return nil, err
	}
	var out agentpolicy.Snapshot
	if err := json.Unmarshal(pinned, &out); err != nil {
		return nil, err
	}
	task.CapabilityPolicySnapshot = pinned
	return &out, nil
}

// verifyHarnessCapabilityRun loads the active Harness run, checks its pinned
// capability policy, verifies the live policy revision has not drifted, and
// confirms the requested tool name is permitted by the policy.
func (h *Handler) verifyHarnessCapabilityRun(w http.ResponseWriter, r *http.Request, claim harness.Claim, toolName string) (db.AgentTaskQueue, db.Agent, *agentpolicy.Snapshot, bool) {
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), claim)
	if err != nil {
		writeError(w, http.StatusForbidden, "active Harness run required")
		return db.AgentTaskQueue{}, db.Agent{}, nil, false
	}
	agent, err := h.Queries.GetAgent(r.Context(), task.AgentID)
	if err != nil || agent.ArchivedAt.Valid {
		writeError(w, http.StatusForbidden, "bound agent is unavailable")
		return db.AgentTaskQueue{}, db.Agent{}, nil, false
	}
	var snap *agentpolicy.Snapshot
	if len(task.CapabilityPolicySnapshot) > 0 {
		var parsed agentpolicy.Snapshot
		if err := json.Unmarshal(task.CapabilityPolicySnapshot, &parsed); err != nil {
			writeError(w, http.StatusForbidden, "invalid capability policy snapshot")
			return db.AgentTaskQueue{}, db.Agent{}, nil, false
		}
		snap = &parsed
		if snap.IsStrict() {
			// Re-verify live policy revision so mid-run policy edits immediately revoke stale runs.
			live, err := h.Queries.GetAgentCapabilityPolicy(r.Context(), db.GetAgentCapabilityPolicyParams{
				WorkspaceID: agent.WorkspaceID,
				AgentID:     agent.ID,
			})
			if err != nil || uuidToString(live.Revision) != snap.Revision || live.Mode != agentpolicy.ModeStrictAllowlist {
				writeError(w, http.StatusForbidden, "capability policy changed; start a new run")
				return db.AgentTaskQueue{}, db.Agent{}, nil, false
			}
			if toolName != "" && !snap.AllowsTool(toolName) {
				writeError(w, http.StatusForbidden, "tool is not allowed by the agent's capability policy")
				return db.AgentTaskQueue{}, db.Agent{}, nil, false
			}
		}
	}
	return task, agent, snap, true
}

// HarnessCapabilityTools returns the annotation/domain MCP tool descriptors
// permitted for this run based on its pinned capability policy.
func (h *Handler) HarnessCapabilityTools(w http.ResponseWriter, r *http.Request) {
	var claim harness.Claim
	if !decodeNativeSessionRequest(w, r, &claim) {
		return
	}
	_, _, snap, ok := h.verifyHarnessCapabilityRun(w, r, claim, "")
	if !ok {
		return
	}
	catalog := builtinAnnotationToolCatalog()
	out := make([]agentpolicy.ToolDescriptor, 0, len(catalog))
	for _, tool := range catalog {
		if snap == nil || snap.AllowsTool(tool.Name) {
			out = append(out, tool)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy": snap,
		"tools":  out,
	})
}
