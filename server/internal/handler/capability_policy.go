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
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
)

// ListCapabilityPolicies returns all built-in domain capability policy templates.
func (h *Handler) ListCapabilityPolicies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"policies": agentpolicy.Builtins(),
	})
}

// GetAgentCapabilityPolicy returns an agent's current capability policy binding.
func (h *Handler) GetAgentCapabilityPolicy(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	resp := map[string]any{
		"policy_id":  "",
		"mode":       agentpolicy.ModeStandard,
		"project_id": "",
		"config":     map[string]any{},
		"revision":   "",
		"policy":     nil,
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
		if p, ok := agentpolicy.Lookup(row.PolicyID); ok {
			if row.ProjectID.Valid {
				p.Scope.ProjectScope = "bound_project"
			}
			resolved = &p
		}
		resp["policy_id"] = row.PolicyID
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
	policy, err := agentpolicy.ValidateConfig(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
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
		WorkspaceID: agent.WorkspaceID,
		AgentID:     agent.ID,
		PolicyID:    req.PolicyID,
		Mode:        policy.Mode,
		ProjectID:   projectUUID,
		Config:      rawCfg,
		Revision:    rev,
		UpdatedBy:   actorUUID,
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
		"policy_id":  row.PolicyID,
		"mode":       row.Mode,
		"project_id": uuidToString(row.ProjectID),
		"config":     req.Overrides,
		"revision":   uuidToString(row.Revision),
		"policy":     resolved,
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
	policy, ok := agentpolicy.Lookup(row.PolicyID)
	if !ok {
		return nil, errors.New("bound capability policy template not found")
	}
	snap, err := agentpolicy.BuildSnapshot(policy, uuidToString(row.Revision), uuidToString(row.ProjectID))
	if err != nil {
		return nil, err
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
