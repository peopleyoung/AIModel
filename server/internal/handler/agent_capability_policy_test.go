package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/mcptools"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestAgentCapabilityPolicyVersionResponseNormalizesHistoricalNullArrays(t *testing.T) {
	row := db.AgentCapabilityPolicyVersion{
		CompiledPolicy: []byte(`{"allowed_tools":null,"allowed_builtin_tools":null,"allowed_custom_tools":null,"allowed_routes":null,"scope":{"asset_kinds":null},"state_guards":{"allowed_geometry_types":null,"require_human_confirmations":null}}`),
	}
	response := toAgentCapabilityPolicyVersionResponse(row)
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal historical policy response: %v", err)
	}
	compiled, err := json.Marshal(response.Compiled)
	if err != nil {
		t.Fatalf("marshal historical compiled policy: %v", err)
	}
	assertPolicyArrayFields(t, compiled)
	if !json.Valid(encoded) {
		t.Fatalf("invalid historical policy response JSON: %s", encoded)
	}
}

func TestWorkspaceCapabilityPolicyVersionResponseNormalizesHistoricalNullArrays(t *testing.T) {
	row := db.WorkspaceCapabilityPolicy{
		CompiledPolicy: []byte(`{"allowed_tools":null,"allowed_builtin_tools":null,"allowed_custom_tools":null,"allowed_routes":null,"scope":{"asset_kinds":null},"state_guards":{"allowed_geometry_types":null,"require_human_confirmations":null}}`),
	}
	response := toWorkspaceCapabilityPolicyVersionResponse(row)
	encoded, err := json.Marshal(response.CompiledPolicy)
	if err != nil {
		t.Fatalf("marshal historical workspace compiled policy: %v", err)
	}
	assertPolicyArrayFields(t, encoded)
}

func TestAgentCapabilityPolicy_VisualAndSourceLifecycleWithAssignedSharedMCP(t *testing.T) {
	mcpSrv := httptest.NewServer(mcptools.NewServer(mcptools.Config{BackendBaseURL: "http://127.0.0.1:9"}))
	defer mcpSrv.Close()
	t.Setenv(remotemcp.CustomMCPAllowedHostsEnv, "127.0.0.1")

	ctx := context.Background()
	suffix := uuid.NewString()
	ws := dbfx.Workspace(t, "Agent Policy WS", "agent-policy-"+suffix[:8])
	user := dbfx.User(t, "Policy Admin", suffix+"-admin@example.test")
	dbfx.Member(t, ws, user, "owner")
	rtID := dbfx.Runtime(t, "Agent Policy RT "+suffix[:8], testutil.Cols{"workspace_id": ws, "owner_id": user})
	agentID := dbfx.Agent(t, "Data Annotation Agent "+suffix[:8], rtID, testutil.Cols{"workspace_id": ws, "owner_id": user})
	otherAgentID := dbfx.Agent(t, "Other Agent "+suffix[:8], rtID, testutil.Cols{"workspace_id": ws, "owner_id": user})

	dbfx.Cleanup(t, "DELETE FROM capability_broker_audit WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM agent_capability_policy WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM agent_capability_policy_version WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM agent_mcp_server WHERE agent_id IN ($1, $2)", agentID, otherAgentID)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_tool_pin WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_server WHERE workspace_id=$1", ws)

	wsReq := func(method, path string, body any, extraParams ...string) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", user, "X-Workspace-ID", ws)
		params := append([]string{"id", ws}, extraParams...)
		return testutil.WithURLParams(req, params...)
	}
	agentReq := func(method, path, aid string, body any, extraParams ...string) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", user, "X-Workspace-ID", ws)
		params := append([]string{"id", aid}, extraParams...)
		return testutil.WithURLParams(req, params...)
	}

	// 1. Register external Streamable HTTP MCP server "annotation" in workspace library.
	var createdSrv WorkspaceMcpServerResponse
	testutil.Call(t, testHandler.CreateWorkspaceMcpServer, wsReq("POST", "/mcp-servers", map[string]any{
		"name": "annotation",
		"config": map[string]any{
			"type": "http",
			"url":  mcpSrv.URL + "/mcp/annotation",
		},
	})).Want(http.StatusCreated).JSON(&createdSrv)

	// 2. Discover tools and approve annotation_get_spec & annotation_propose_task.
	var discResp struct {
		Tools []struct {
			ToolName     string          `json:"tool_name"`
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			SchemaDigest string          `json:"schema_digest"`
		} `json:"tools"`
	}
	testutil.Call(t, testHandler.DiscoverWorkspaceMcpServerTools, wsReq("POST", "/mcp-servers/"+createdSrv.ID+"/discover", nil, "serverId", createdSrv.ID)).Want(http.StatusOK).JSON(&discResp)
	if len(discResp.Tools) != 9 {
		t.Fatalf("expected 9 discovered annotation tools, got %d", len(discResp.Tools))
	}

	pinPayload := make([]map[string]any, 0, len(discResp.Tools))
	for _, tool := range discResp.Tools {
		approved := tool.ToolName == "annotation_get_spec" || tool.ToolName == "annotation_propose_task"
		pinPayload = append(pinPayload, map[string]any{
			"tool_name":     tool.ToolName,
			"description":   tool.Description,
			"input_schema":  tool.InputSchema,
			"schema_digest": tool.SchemaDigest,
			"risk":          "read",
			"approved":      approved,
		})
	}
	testutil.Call(t, testHandler.SaveWorkspaceMcpServerPinnedTools, wsReq("PUT", "/mcp-servers/"+createdSrv.ID+"/pinned-tools", map[string]any{"tools": pinPayload}, "serverId", createdSrv.ID)).Want(http.StatusOK)

	// 3. Assign server to agent via existing Agent -> Capabilities -> MCP endpoint.
	testutil.Call(t, testHandler.AddAgentMcpServer, agentReq("POST", "/mcp-servers", agentID, map[string]any{"server_id": createdSrv.ID})).Want(http.StatusOK)

	// 4. Load agent capability policy workspace -> sees 3 universal tools + assigned server with 2 approved tools.
	var capWS struct {
		Current struct {
			Mode string `json:"mode"`
		} `json:"current"`
		UniversalTools     []agentpolicy.UniversalPlatformTool `json:"universal_tools"`
		AssignedMCPServers []agentAssignedMCPServerResponse    `json:"assigned_mcp_servers"`
	}
	testutil.Call(t, testHandler.GetAgentCapabilityPolicyWorkspace, agentReq("GET", "/capability-policy-workspace", agentID, nil)).Want(http.StatusOK).JSON(&capWS)
	if capWS.Current.Mode != agentpolicy.ModeStandard {
		t.Fatalf("expected default standard mode, got %q", capWS.Current.Mode)
	}
	if len(capWS.UniversalTools) != 3 || capWS.UniversalTools[0].Name != "read_attachment" {
		t.Fatalf("unexpected universal tools: %+v", capWS.UniversalTools)
	}
	if len(capWS.AssignedMCPServers) != 1 || len(capWS.AssignedMCPServers[0].ApprovedTools) != 2 {
		t.Fatalf("expected 1 assigned server with 2 approved tools, got %+v", capWS.AssignedMCPServers)
	}

	// 5. Visual save creates immutable agent policy v1 and activates strict_allowlist.
	var v1Resp struct {
		Version agentCapabilityPolicyVersionResponse `json:"version"`
		Current struct {
			Mode            string `json:"mode"`
			PolicyVersionID string `json:"policy_version_id"`
		} `json:"current"`
	}
	testutil.Call(t, testHandler.CreateAgentCapabilityPolicyVersion, agentReq("POST", "/capability-policies", agentID, map[string]any{
		"title": "标注工程师边界 v1",
		"selected_servers": []map[string]any{
			{
				"server_id": createdSrv.ID,
				"tools": []map[string]any{
					{"name": "annotation_get_spec"},
					{"name": "annotation_propose_task", "max_calls": 10},
				},
			},
		},
	})).Want(http.StatusCreated).JSON(&v1Resp)
	if v1Resp.Version.VersionNum != 1 || v1Resp.Current.Mode != agentpolicy.ModeStrictAllowlist {
		t.Fatalf("unexpected v1 response: %+v", v1Resp)
	}

	// 6. Task pinning succeeds when assigned server is enabled.
	issueID := dbfx.Issue(t, "Agent Policy Test Issue", testutil.Cols{"workspace_id": ws, "creator_id": user})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": rtID, "issue_id": issueID, "status": "running"})
	taskRow := db.AgentTaskQueue{ID: parseUUID(taskID), AgentID: parseUUID(agentID)}
	snap, err := testHandler.pinTaskCapabilityPolicy(ctx, &taskRow, parseUUID(ws))
	if err != nil {
		t.Fatalf("pinTaskCapabilityPolicy failed: %v", err)
	}
	if snap == nil || !snap.IsStrict() || len(snap.CustomConnections) != 1 || len(snap.CustomConnections[0].ApprovedTools) != 2 {
		t.Fatalf("unexpected pinned snapshot: %+v", snap)
	}

	// 7. Other agent without the server assigned cannot validate/create policy referencing annotation.
	var valResp struct {
		Valid  bool                          `json:"valid"`
		Errors []agentpolicy.ValidationError `json:"errors"`
	}
	testutil.Call(t, testHandler.ValidateAgentCapabilityPolicy, agentReq("POST", "/capability-policies/validate", otherAgentID, map[string]any{
		"source_format": "yaml",
		"raw_source":    v1Resp.Version.RawSource,
	})).Want(http.StatusOK).JSON(&valResp)
	if valResp.Valid || len(valResp.Errors) == 0 || valResp.Errors[0].Code != "mcp_server_not_assigned" {
		t.Fatalf("expected mcp_server_not_assigned for unassigned agent, got %+v", valResp)
	}

	// 8. Audit query is strictly scoped to agent_id.
	_ = testHandler.Queries.InsertCapabilityBrokerAudit(ctx, db.InsertCapabilityBrokerAuditParams{
		ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID: parseUUID(ws),
		TaskID:      parseUUID(taskID),
		AgentID:     parseUUID(agentID),
		PolicyID:    agentpolicy.PolicyAgentCustom,
		ServerName:  "annotation",
		ToolName:    "annotation_get_spec",
		Status:      "allowed",
		DurationMs:  12,
	})
	var auditResp struct {
		Items []capabilityBrokerAuditResponse `json:"items"`
	}
	testutil.Call(t, testHandler.ListAgentCapabilityAudit, agentReq("GET", "/capability-audit", agentID, nil)).Want(http.StatusOK).JSON(&auditResp)
	if len(auditResp.Items) != 1 || auditResp.Items[0].ToolName != "annotation_get_spec" {
		t.Fatalf("expected 1 agent-scoped audit entry, got %+v", auditResp.Items)
	}
	var otherAuditResp struct {
		Items []capabilityBrokerAuditResponse `json:"items"`
	}
	testutil.Call(t, testHandler.ListAgentCapabilityAudit, agentReq("GET", "/capability-audit", otherAgentID, nil)).Want(http.StatusOK).JSON(&otherAuditResp)
	if len(otherAuditResp.Items) != 0 {
		t.Fatalf("expected 0 audit entries for other agent, got %+v", otherAuditResp.Items)
	}

	// 9. Disabling the assigned MCP server causes strict task claim pinning to fail closed.
	testutil.Call(t, testHandler.SetAgentMcpServerEnabled, agentReq("PUT", "/mcp-servers/"+createdSrv.ID+"/enabled", agentID, map[string]any{"enabled": false}, "serverId", createdSrv.ID)).Want(http.StatusOK)
	taskID2 := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": rtID, "issue_id": issueID, "status": "running"})
	taskRow2 := db.AgentTaskQueue{ID: parseUUID(taskID2), AgentID: parseUUID(agentID)}
	if _, err := testHandler.pinTaskCapabilityPolicy(ctx, &taskRow2, parseUUID(ws)); err == nil {
		t.Fatal("expected pinTaskCapabilityPolicy to fail closed when assigned MCP server is disabled")
	}
}

func TestAgentCapabilityPolicy_VisualSelectedServersPreserveEmptyArraysAcrossRoles(t *testing.T) {
	mcpServer := httptest.NewServer(mcptools.NewServer(mcptools.Config{}))
	defer mcpServer.Close()
	serverURL, err := url.Parse(mcpServer.URL)
	if err != nil {
		t.Fatalf("parse MCP test server URL: %v", err)
	}
	t.Setenv(remotemcp.CustomMCPAllowedHostsEnv, serverURL.Hostname())

	suffix := uuid.NewString()
	workspaceID := dbfx.Workspace(t, "Agent Policy Arrays WS", "agent-policy-arrays-"+suffix[:8])
	userID := dbfx.User(t, "Agent Policy Arrays Admin", suffix+"-admin@example.test")
	dbfx.Member(t, workspaceID, userID, "owner")
	runtimeID := dbfx.Runtime(t, "Agent Policy Arrays RT "+suffix[:8], testutil.Cols{"workspace_id": workspaceID, "owner_id": userID})
	agentID := dbfx.Agent(t, "Custom Role Agent "+suffix[:8], runtimeID, testutil.Cols{"workspace_id": workspaceID, "owner_id": userID})

	dbfx.Cleanup(t, "DELETE FROM capability_broker_audit WHERE workspace_id=$1", workspaceID)
	dbfx.Cleanup(t, "DELETE FROM agent_capability_policy WHERE workspace_id=$1", workspaceID)
	dbfx.Cleanup(t, "DELETE FROM agent_capability_policy_version WHERE workspace_id=$1", workspaceID)
	dbfx.Cleanup(t, "DELETE FROM agent_mcp_server WHERE agent_id=$1", agentID)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_tool_pin WHERE workspace_id=$1", workspaceID)
	dbfx.Cleanup(t, "DELETE FROM workspace_mcp_server WHERE workspace_id=$1", workspaceID)

	workspaceRequest := func(method, path string, body any, params ...string) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", userID, "X-Workspace-ID", workspaceID)
		return testutil.WithURLParams(req, append([]string{"id", workspaceID}, params...)...)
	}
	agentRequest := func(method, path string, body any) *http.Request {
		req := testutil.JSONRequest(method, path, body)
		testutil.WithHeaders(req, "X-User-ID", userID, "X-Workspace-ID", workspaceID)
		return testutil.WithURLParams(req, "id", agentID)
	}

	createAssignedServer := func(name, path string, approvedTools map[string]bool) string {
		t.Helper()
		var created WorkspaceMcpServerResponse
		testutil.Call(t, testHandler.CreateWorkspaceMcpServer, workspaceRequest("POST", "/mcp-servers", map[string]any{
			"name": name,
			"config": map[string]any{
				"type": "http",
				"url":  mcpServer.URL + path,
			},
		})).Want(http.StatusCreated).JSON(&created)

		var discovered struct {
			Tools []struct {
				ToolName     string          `json:"tool_name"`
				Description  string          `json:"description"`
				InputSchema  json.RawMessage `json:"input_schema"`
				SchemaDigest string          `json:"schema_digest"`
			} `json:"tools"`
		}
		testutil.Call(t, testHandler.DiscoverWorkspaceMcpServerTools, workspaceRequest(
			"POST", "/mcp-servers/"+created.ID+"/discover", nil, "serverId", created.ID,
		)).Want(http.StatusOK).JSON(&discovered)

		pins := make([]map[string]any, 0, len(discovered.Tools))
		for _, tool := range discovered.Tools {
			risk := "read"
			if tool.ToolName == "training_propose_job" {
				risk = "write"
			}
			pins = append(pins, map[string]any{
				"tool_name":     tool.ToolName,
				"description":   tool.Description,
				"input_schema":  tool.InputSchema,
				"schema_digest": tool.SchemaDigest,
				"risk":          risk,
				"approved":      approvedTools[tool.ToolName],
			})
		}
		testutil.Call(t, testHandler.SaveWorkspaceMcpServerPinnedTools, workspaceRequest(
			"PUT", "/mcp-servers/"+created.ID+"/pinned-tools", map[string]any{"tools": pins}, "serverId", created.ID,
		)).Want(http.StatusOK)
		testutil.Call(t, testHandler.AddAgentMcpServer, agentRequest(
			"POST", "/mcp-servers", map[string]any{"server_id": created.ID},
		)).Want(http.StatusOK)
		return created.ID
	}

	assetsServerID := createAssignedServer("assets", "/mcp/assets", map[string]bool{"asset_search": true})
	trainingServerID := createAssignedServer("training", "/mcp/training", map[string]bool{
		"training_list_jobs":   true,
		"training_propose_job": true,
	})

	cases := []struct {
		name         string
		trainingTool string
	}{
		{name: "assets and training without annotation", trainingTool: "training_propose_job"},
		{name: "read-only tools without human confirmation", trainingTool: "training_list_jobs"},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var created struct {
				Version struct {
					VersionNum int             `json:"version_num"`
					Compiled   json.RawMessage `json:"compiled"`
				} `json:"version"`
			}
			testutil.Call(t, testHandler.CreateAgentCapabilityPolicyVersion, agentRequest(
				"POST", "/capability-policies", map[string]any{
					"title": "Role-neutral capability policy",
					"selected_servers": []map[string]any{
						{"server_id": assetsServerID, "tools": []map[string]any{{"name": "asset_search"}}},
						{"server_id": trainingServerID, "tools": []map[string]any{{"name": tc.trainingTool}}},
					},
					"activate": true,
				},
			)).Want(http.StatusCreated).JSON(&created)
			assertPolicyArrayFields(t, created.Version.Compiled)

			var workspace struct {
				Versions []struct {
					VersionNum int             `json:"version_num"`
					Compiled   json.RawMessage `json:"compiled"`
				} `json:"versions"`
			}
			testutil.Call(t, testHandler.GetAgentCapabilityPolicyWorkspace, agentRequest(
				"GET", "/capability-policy-workspace", nil,
			)).Want(http.StatusOK).JSON(&workspace)
			found := false
			for _, version := range workspace.Versions {
				if version.VersionNum == created.Version.VersionNum {
					assertPolicyArrayFields(t, version.Compiled)
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("GET response omitted created version %d", created.Version.VersionNum)
			}
			if index == 1 {
				var compiled struct {
					StateGuards struct {
						RequireHumanConfirmations []string `json:"require_human_confirmations"`
					} `json:"state_guards"`
				}
				if err := json.Unmarshal(created.Version.Compiled, &compiled); err != nil {
					t.Fatalf("decode read-only compiled policy: %v", err)
				}
				if len(compiled.StateGuards.RequireHumanConfirmations) != 0 {
					t.Fatalf("read-only tools unexpectedly require confirmation: %v", compiled.StateGuards.RequireHumanConfirmations)
				}
			}
		})
	}
}

func assertPolicyArrayFields(t *testing.T, compiled json.RawMessage) {
	t.Helper()
	var policy map[string]json.RawMessage
	if err := json.Unmarshal(compiled, &policy); err != nil {
		t.Fatalf("decode compiled policy: %v", err)
	}
	var scope map[string]json.RawMessage
	if err := json.Unmarshal(policy["scope"], &scope); err != nil {
		t.Fatalf("decode policy scope: %v", err)
	}
	var stateGuards map[string]json.RawMessage
	if err := json.Unmarshal(policy["state_guards"], &stateGuards); err != nil {
		t.Fatalf("decode policy state guards: %v", err)
	}
	arrays := map[string]json.RawMessage{
		"allowed_tools":                            policy["allowed_tools"],
		"allowed_builtin_tools":                    policy["allowed_builtin_tools"],
		"allowed_custom_tools":                     policy["allowed_custom_tools"],
		"allowed_routes":                           policy["allowed_routes"],
		"scope.asset_kinds":                        scope["asset_kinds"],
		"state_guards.allowed_geometry_types":      stateGuards["allowed_geometry_types"],
		"state_guards.require_human_confirmations": stateGuards["require_human_confirmations"],
	}
	for name, value := range arrays {
		if len(value) == 0 || value[0] != '[' {
			t.Errorf("compiled.%s = %s, want a JSON array", name, value)
		}
	}
}
