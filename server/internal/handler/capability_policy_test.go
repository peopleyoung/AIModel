package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func newFakeCustomMCPServer(t *testing.T, expectedHeaderKey, expectedHeaderVal string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expectedHeaderKey != "" && r.Header.Get(expectedHeaderKey) != expectedHeaderVal {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "pcb-vision-mcp", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "detect_defects",
							"description": "Detect PCB copper defects",
							"inputSchema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"image_id": map[string]any{"type": "string", "minLength": 1},
								},
								"required":             []string{"image_id"},
								"additionalProperties": false,
							},
						},
						{
							"name":        "secret_admin_tool",
							"description": "Should never be exposed",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestWorkspaceCapabilityPolicyLifecycleAndAgentBinding(t *testing.T) {
	t.Setenv(remotemcp.CustomMCPAllowedHostsEnv, "127.0.0.1")
	fakeMCP := newFakeCustomMCPServer(t, "X-Vision-Key", "secret-vision-token")
	defer fakeMCP.Close()

	suffix := uuid.NewString()
	ws := dbfx.Workspace(t, "Policy tests", "policy-"+suffix)
	owner := dbfx.User(t, "Policy owner", suffix+"-owner@example.test")
	member := dbfx.User(t, "Policy member", suffix+"-member@example.test")
	dbfx.Member(t, ws, owner, "owner")
	dbfx.Member(t, ws, member, "member")
	rtID := dbfx.Runtime(t, "Policy Runtime "+suffix[:8], testutil.Cols{"workspace_id": ws, "owner_id": owner})
	agentID := dbfx.Agent(t, "Policy Agent "+suffix[:8], rtID, testutil.Cols{"workspace_id": ws, "owner_id": owner})
	dbfx.Cleanup(t, "DELETE FROM capability_broker_audit WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_tool_pin WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM agent_capability_policy WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM workspace_capability_policy WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_server WHERE workspace_id=$1", ws)

	wsReq := func(method, path, user string, body any, ids ...string) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", user, "X-Workspace-ID", ws)
		params := append([]string{"id", ws}, ids...)
		return testutil.WithURLParams(req, params...)
	}

	// Register one HTTP MCP server (pointing at local fakeMCP with secret header) and one stdio MCP server.
	var createdHTTP WorkspaceMcpServerResponse
	testutil.Call(t, testHandler.CreateWorkspaceMcpServer, wsReq("POST", "/mcp-servers", owner, map[string]any{
		"name": "pcb-vision-mcp",
		"config": map[string]any{
			"type":    "http",
			"url":     fakeMCP.URL,
			"headers": map[string]string{"X-Vision-Key": "secret-vision-token"},
		},
	})).Want(http.StatusCreated).JSON(&createdHTTP)
	testutil.Call(t, testHandler.CreateWorkspaceMcpServer, wsReq("POST", "/mcp-servers", owner, map[string]any{
		"name":   "local-shell-mcp",
		"config": map[string]any{"type": "stdio", "command": "/bin/sh"},
	})).Want(http.StatusCreated)

	// 1. Validate rejects stdio MCP server with structured error.
	stdioPolicy := `schema_version: 2
policy_id: bad-stdio-policy
domain: data_annotation
mode: strict_allowlist
title: Bad Stdio
allowed_custom_tools:
  - server: local-shell-mcp
    tools:
      - run_cmd
`
	var valOut struct {
		Valid  bool                          `json:"valid"`
		Errors []agentpolicy.ValidationError `json:"errors"`
	}
	testutil.Call(t, testHandler.ValidateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies/validate", owner, map[string]any{
		"source":        stdioPolicy,
		"source_format": "yaml",
	})).Want(http.StatusOK).JSON(&valOut)
	if valOut.Valid || len(valOut.Errors) == 0 || valOut.Errors[0].Code != "unsupported_mcp_transport" {
		t.Fatalf("expected unsupported_mcp_transport error, got %+v", valOut)
	}

	// 2. Policy referencing an unpinned HTTP MCP tool is rejected until admin discovers & approves it.
	validV1 := `schema_version: 2
policy_id: pcb-qc-annotation
domain: data_annotation
mode: strict_allowlist
title: PCB QC Annotation v1
description: Custom annotation policy with HTTP vision MCP
sandbox:
  shell: false
  write_files: false
  read_files: false
  skills: false
  generic_multica_request: false
scope:
  workspace_bound: true
  project_scope: all
  asset_kinds:
    - dataset
allowed_builtin_tools:
  - multica_search_assets
  - annotation_read_image
  - name: annotation_save_ai_draft
    max_calls: 80
allowed_custom_tools:
  - server: pcb-vision-mcp
    tools:
      - name: detect_defects
        max_calls: 40
`
	testutil.Call(t, testHandler.ValidateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies/validate", owner, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusOK).JSON(&valOut)
	if valOut.Valid || len(valOut.Errors) == 0 || valOut.Errors[0].Code != "unpinned_custom_tool" {
		t.Fatalf("expected unpinned_custom_tool before pinning, got %+v", valOut)
	}

	// 3. Discover HTTP MCP tools -> returns tools without leaking secrets, and does not auto-approve.
	var discOut struct {
		ServerID string                       `json:"server_id"`
		Tools    []discoveredWorkspaceMcpTool `json:"tools"`
	}
	discRes := testutil.Call(t, testHandler.DiscoverWorkspaceMcpServerTools, wsReq("POST", "/mcp-servers/"+createdHTTP.ID+"/discover", owner, nil, "serverId", createdHTTP.ID)).Want(http.StatusOK)
	if strings.Contains(discRes.Body.String(), "secret-vision-token") {
		t.Fatal("discovery response must never echo MCP credentials")
	}
	discRes.JSON(&discOut)
	if len(discOut.Tools) != 2 || discOut.Tools[0].Status != "new" {
		t.Fatalf("unexpected discovery output: %+v", discOut)
	}
	var detectTool discoveredWorkspaceMcpTool
	for _, dt := range discOut.Tools {
		if dt.ToolName == "detect_defects" {
			detectTool = dt
		}
	}
	if detectTool.ToolName == "" || detectTool.SchemaDigest == "" {
		t.Fatalf("missing detect_defects in discovery: %+v", discOut.Tools)
	}

	// Pin and approve ONLY detect_defects (leave secret_admin_tool unpinned).
	testutil.Call(t, testHandler.SaveWorkspaceMcpServerPinnedTools, wsReq("PUT", "/mcp-servers/"+createdHTTP.ID+"/pinned-tools", owner, map[string]any{
		"tools": []map[string]any{
			{
				"tool_name":     detectTool.ToolName,
				"description":   detectTool.Description,
				"input_schema":  detectTool.InputSchema,
				"schema_digest": detectTool.SchemaDigest,
				"risk":          "compute",
				"approved":      true,
			},
		},
	}, "serverId", createdHTTP.ID)).Want(http.StatusOK)

	// Re-discover verifies status == "unchanged" and previously_approved == true.
	testutil.Call(t, testHandler.DiscoverWorkspaceMcpServerTools, wsReq("POST", "/mcp-servers/"+createdHTTP.ID+"/discover", owner, nil, "serverId", createdHTTP.ID)).Want(http.StatusOK).JSON(&discOut)
	for _, dt := range discOut.Tools {
		if dt.ToolName == "detect_defects" && (dt.Status != "unchanged" || !dt.PreviouslyApproved) {
			t.Fatalf("expected detect_defects unchanged & previously approved, got %+v", dt)
		}
	}

	// 4. Non-admin member cannot validate or publish custom policies.
	testutil.Call(t, testHandler.ValidateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies/validate", member, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusForbidden)
	testutil.Call(t, testHandler.CreateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies", member, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusForbidden)

	// 5. Admin validates and publishes v1 and v2 (immutable auto-incremented versions).
	testutil.Call(t, testHandler.ValidateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies/validate", owner, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusOK).JSON(&valOut)
	if !valOut.Valid {
		t.Fatalf("expected valid policy after tool pinning, got errors: %+v", valOut.Errors)
	}

	var pubV1 struct {
		Version workspaceCapabilityPolicyVersionResponse `json:"version"`
	}
	testutil.Call(t, testHandler.CreateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies", owner, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusCreated).JSON(&pubV1)
	if pubV1.Version.VersionNum != 1 || pubV1.Version.PolicyID != "pcb-qc-annotation" || pubV1.Version.Status != "active" {
		t.Fatalf("unexpected v1 publish response: %+v", pubV1.Version)
	}

	var pubV2 struct {
		Version workspaceCapabilityPolicyVersionResponse `json:"version"`
	}
	testutil.Call(t, testHandler.CreateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies", owner, map[string]any{
		"source":        validV1,
		"source_format": "yaml",
	})).Want(http.StatusCreated).JSON(&pubV2)
	if pubV2.Version.VersionNum != 2 || pubV2.Version.ID == pubV1.Version.ID {
		t.Fatalf("expected immutable v2 with distinct ID, got v1=%+v v2=%+v", pubV1.Version, pubV2.Version)
	}
	if pubV2.Version.ContentSHA256 != pubV1.Version.ContentSHA256 {
		t.Fatalf("expected identical content_sha256 for identical source, got %s vs %s", pubV1.Version.ContentSHA256, pubV2.Version.ContentSHA256)
	}

	// 6. Member can list builtins (Schema v2 data-annotation-v1) and published custom versions.
	var listOut struct {
		Builtins       []agentpolicy.Policy                     `json:"builtins"`
		CustomPolicies []workspaceCapabilityPolicyGroupResponse `json:"custom_policies"`
	}
	testutil.Call(t, testHandler.ListWorkspaceCapabilityPolicies, wsReq("GET", "/capability-policies", member, nil)).Want(http.StatusOK).JSON(&listOut)
	if len(listOut.Builtins) == 0 || listOut.Builtins[0].SchemaVersion != 2 {
		t.Fatalf("expected Schema v2 builtin data-annotation-v1, got %+v", listOut.Builtins)
	}
	if len(listOut.CustomPolicies) != 1 || len(listOut.CustomPolicies[0].Versions) != 2 {
		t.Fatalf("expected 1 custom policy group with 2 versions, got %+v", listOut.CustomPolicies)
	}

	// 7. Bind agent to v1 and verify Claim snapshot pinning resolves custom connections WITHOUT plaintext headers.
	agentReq := func(method, path, user string, body any) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", user, "X-Workspace-ID", ws)
		return testutil.WithURLParams(req, "id", agentID)
	}
	var bound struct {
		PolicyID        string              `json:"policy_id"`
		PolicyVersionID string              `json:"policy_version_id"`
		PolicyVersionNo int32               `json:"policy_version_num"`
		Mode            string              `json:"mode"`
		Policy          *agentpolicy.Policy `json:"policy"`
	}
	testutil.Call(t, testHandler.AddAgentMcpServer, agentReq("POST", "/mcp-servers", owner, map[string]any{
		"server_id": createdHTTP.ID,
	})).Want(http.StatusOK)
	dbfx.Cleanup(t, "DELETE FROM agent_mcp_server WHERE agent_id=$1", agentID)

	testutil.Call(t, testHandler.SaveAgentCapabilityPolicy, agentReq("PUT", "/capability-policy", owner, map[string]any{
		"mode":              agentpolicy.ModeStrictAllowlist,
		"policy_version_id": pubV1.Version.ID,
	})).Want(http.StatusOK).JSON(&bound)
	if bound.PolicyID != "pcb-qc-annotation" || bound.PolicyVersionID != pubV1.Version.ID || bound.PolicyVersionNo != 1 {
		t.Fatalf("unexpected bound agent policy: %+v", bound)
	}

	issueID := dbfx.Issue(t, "Policy Test Issue", testutil.Cols{"workspace_id": ws, "creator_id": owner})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": rtID, "issue_id": issueID, "status": "running"})
	taskRow := db.AgentTaskQueue{ID: parseUUID(taskID), AgentID: parseUUID(agentID)}
	snap, err := testHandler.pinTaskCapabilityPolicy(context.Background(), &taskRow, parseUUID(ws))
	if err != nil {
		t.Fatalf("pinTaskCapabilityPolicy failed: %v", err)
	}
	if snap == nil || !snap.IsStrict() || snap.PolicyVersionID != pubV1.Version.ID || len(snap.CustomConnections) != 1 {
		t.Fatalf("unexpected pinned snapshot: %+v", snap)
	}
	if strings.Contains(string(taskRow.CapabilityPolicySnapshot), "secret-vision-token") {
		t.Fatal("pinned task snapshot must NEVER contain plaintext MCP credentials")
	}
	if snap.CustomConnections[0].ApprovedTools[0].Name != "detect_defects" || snap.CustomConnections[0].ApprovedTools[0].MaxCalls != 40 {
		t.Fatalf("unexpected pinned custom tool: %+v", snap.CustomConnections[0].ApprovedTools)
	}
	expectedTool := "mcp__" + agentpolicy.CustomMCPServerKey("pcb-vision-mcp", createdHTTP.ID) + "__detect_defects"
	foundCustom := false
	for _, tName := range snap.HarnessAllowedTools() {
		if tName == expectedTool {
			foundCustom = true
		}
		if strings.Contains(tName, "secret_admin_tool") {
			t.Fatalf("unapproved tool leaked into HarnessAllowedTools: %s", tName)
		}
	}
	if !foundCustom {
		t.Fatalf("expected %s in HarnessAllowedTools, got %v", expectedTool, snap.HarnessAllowedTools())
	}

	// 8. Audit recording & workspace query for both multica-builtin and custom MCP server.
	daemonAuditReq := testutil.JSONRequest("POST", "/api/daemon/tasks/"+taskID+"/capability-audit", map[string]any{
		"events": []map[string]any{
			{
				"server_name":       "multica-builtin",
				"tool_name":         "annotation_save_ai_draft",
				"schema_digest":     "sha256:builtin1",
				"arguments_sha256":  "sha256:arg1",
				"arguments_preview": `{"task_id":"t1"}`,
				"status":            "allowed",
				"duration_ms":       12,
			},
			{
				"server_id":         createdHTTP.ID,
				"server_name":       "pcb-vision-mcp",
				"tool_name":         "detect_defects",
				"schema_digest":     detectTool.SchemaDigest,
				"arguments_sha256":  "sha256:arg2",
				"arguments_preview": `{"image_id":"img-1"}`,
				"status":            "denied_schema",
				"error_code":        "arguments_schema_invalid",
				"duration_ms":       2,
			},
		},
	})
	testutil.WithHeaders(daemonAuditReq, "X-User-ID", owner, "X-Workspace-ID", ws)
	daemonAuditReq = testutil.WithURLParams(daemonAuditReq, "taskId", taskID)
	testutil.Call(t, testHandler.RecordCapabilityBrokerAudit, daemonAuditReq).Want(http.StatusOK)

	var auditList struct {
		Items []capabilityBrokerAuditResponse `json:"items"`
	}
	testutil.Call(t, testHandler.ListWorkspaceCapabilityAudit, wsReq("GET", "/capability-audit?agent_id="+agentID, member, nil)).Want(http.StatusOK).JSON(&auditList)
	if len(auditList.Items) != 2 {
		t.Fatalf("expected 2 capability audit records, got %+v", auditList.Items)
	}

	// 9. Just-in-time custom MCP credential resolution succeeds while active, then fails closed if policy changes.
	credReq := testutil.JSONRequest("POST", "/api/daemon/tasks/"+taskID+"/custom-mcp/"+createdHTTP.ID+"/credentials", map[string]any{})
	testutil.WithHeaders(credReq, "X-User-ID", owner, "X-Workspace-ID", ws)
	credReq = testutil.WithURLParams(credReq, "taskId", taskID, "serverId", createdHTTP.ID)
	var credOut struct {
		Headers map[string]string `json:"headers"`
	}
	testutil.Call(t, testHandler.ResolveCustomMCPCredentials, credReq).Want(http.StatusOK).JSON(&credOut)
	if credOut.Headers["X-Vision-Key"] != "secret-vision-token" {
		t.Fatalf("expected resolved secret header, got %+v", credOut.Headers)
	}

	// 10. Deprecating v1 reports bound_agent_count == 1 and prevents new bindings to v1.
	var depOut struct {
		Version         workspaceCapabilityPolicyVersionResponse `json:"version"`
		BoundAgentCount int32                                    `json:"bound_agent_count"`
	}
	testutil.Call(t, testHandler.DeprecateWorkspaceCapabilityPolicy, wsReq("POST", "/capability-policies/"+pubV1.Version.ID+"/deprecate", owner, nil, "policyVersionId", pubV1.Version.ID)).Want(http.StatusOK).JSON(&depOut)
	if depOut.Version.Status != "deprecated" || depOut.BoundAgentCount != 1 {
		t.Fatalf("unexpected deprecate response: %+v", depOut)
	}
	testutil.Call(t, testHandler.SaveAgentCapabilityPolicy, agentReq("PUT", "/capability-policy", owner, map[string]any{
		"mode":              agentpolicy.ModeStrictAllowlist,
		"policy_version_id": pubV1.Version.ID,
	})).Want(http.StatusBadRequest)

	// Re-binding agent to v2 invalidates the old task's credential resolution immediately!
	testutil.Call(t, testHandler.SaveAgentCapabilityPolicy, agentReq("PUT", "/capability-policy", owner, map[string]any{
		"mode":              agentpolicy.ModeStrictAllowlist,
		"policy_version_id": pubV2.Version.ID,
	})).Want(http.StatusOK)
	credReq2 := testutil.JSONRequest("POST", "/api/daemon/tasks/"+taskID+"/custom-mcp/"+createdHTTP.ID+"/credentials", map[string]any{})
	testutil.WithHeaders(credReq2, "X-User-ID", owner, "X-Workspace-ID", ws)
	credReq2 = testutil.WithURLParams(credReq2, "taskId", taskID, "serverId", createdHTTP.ID)
	testutil.Call(t, testHandler.ResolveCustomMCPCredentials, credReq2).Want(http.StatusForbidden)

	legacyCompiledPolicy := `{"schema_version":2,"policy_id":"pcb-qc-annotation","domain":"data_annotation","mode":"strict_allowlist","title":"Legacy policy","sandbox":{},"scope":{"workspace_bound":true,"project_scope":"all","asset_kinds":null},"allowed_tools":null,"allowed_builtin_tools":null,"allowed_custom_tools":null,"allowed_routes":null,"state_guards":{"forbid_asset_direct_write":true,"forbid_human_mark_overwrite":true,"forbid_review_actions":true,"allowed_geometry_types":null,"require_human_confirmations":null}}`
	dbfx.Exec(t, "UPDATE workspace_capability_policy SET compiled_policy=$2::jsonb WHERE id=$1", pubV2.Version.ID, legacyCompiledPolicy)
	var legacyBound struct {
		Policy json.RawMessage `json:"policy"`
	}
	testutil.Call(t, testHandler.SaveAgentCapabilityPolicy, agentReq("PUT", "/capability-policy", owner, map[string]any{
		"mode":              agentpolicy.ModeStrictAllowlist,
		"policy_version_id": pubV2.Version.ID,
	})).Want(http.StatusOK).JSON(&legacyBound)
	if len(legacyBound.Policy) == 0 || string(legacyBound.Policy) == "null" {
		t.Fatal("expected the legacy workspace policy in the binding response")
	}
	assertPolicyArrayFields(t, legacyBound.Policy)
}
