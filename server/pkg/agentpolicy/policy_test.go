package agentpolicy

import (
	"net/http"
	"testing"
)

func TestDataAnnotationPolicyEnforcement(t *testing.T) {
	policy, err := ValidateConfig(Config{
		PolicyID:  PolicyDataAnnotationV1,
		Mode:      ModeStrictAllowlist,
		ProjectID: "proj-1",
	})
	if err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	snap, err := BuildSnapshot(policy, "rev-1", "proj-1")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if !snap.IsStrict() {
		t.Fatal("expected strict snapshot")
	}
	if snap.Policy.Sandbox.Shell || snap.Policy.Sandbox.WriteFiles || snap.Policy.Sandbox.ExternalMCP || snap.Policy.Sandbox.GenericMulticaRequest {
		t.Fatalf("sandbox must lock down shell, write_files, external_mcp, and generic_multica_request: %+v", snap.Policy.Sandbox)
	}
	if snap.AllowsTool("multica_request") {
		t.Fatal("generic multica_request must be denied")
	}
	if !snap.AllowsTool("annotation_save_ai_draft") || !snap.AllowsTool("list_workspace_members") || !snap.AllowsTool("inspect_zip_attachment") || !snap.AllowsTool("read_attachment") {
		t.Fatal("expected annotation & universal read-only tools to be allowed")
	}
	if !snap.AllowsAssetKind("dataset") || snap.AllowsAssetKind("model") {
		t.Fatal("expected only dataset asset kind to be allowed")
	}

	allowedRoutes := [][2]string{
		{http.MethodGet, "/api/members"},
		{http.MethodGet, "/api/workspaces/ws-1/members"},
		{http.MethodGet, "/api/workspaces/ws-1/assets"},
		{http.MethodGet, "/api/workspaces/ws-1/assets/a1/versions/v1"},
		{http.MethodGet, "/api/workspaces/ws-1/annotation-tasks"},
	}
	for _, tc := range allowedRoutes {
		if !snap.AllowsRoute(tc[0], tc[1]) {
			t.Errorf("expected route %s %s to be allowed", tc[0], tc[1])
		}
	}

	deniedRoutes := [][2]string{
		{http.MethodPost, "/api/issues"},
		{http.MethodPut, "/api/issues/i1"},
		{http.MethodGet, "/api/issues"},
		{http.MethodPost, "/api/projects"},
		{http.MethodPost, "/api/workspaces/ws-1/assets"},
		{http.MethodPost, "/api/workspaces/ws-1/assets/a1/versions/v1/publish"},
		{http.MethodPost, "/api/workspaces/ws-1/asset-training/runs"},
		{http.MethodGet, "/api/workspaces/ws-1/assets/a1/versions/v1/training-approval"},
		{http.MethodPost, "/api/workspaces/ws-1/annotation-tasks/t1/review"},
		{http.MethodPost, "/api/workspaces/ws-1/annotation-tasks/t1/publish-version"},
		{http.MethodGet, "/api/agents"},
		{http.MethodDelete, "/api/workspaces/ws-1/members/m1"},
	}
	for _, tc := range deniedRoutes {
		if snap.AllowsRoute(tc[0], tc[1]) {
			t.Errorf("expected route %s %s to be denied", tc[0], tc[1])
		}
	}
}

func TestComposeAgentPolicyYAML_CustomOnlyDerivesRoutesAndGuards(t *testing.T) {
	yamlSrc, err := ComposeAgentPolicyYAML("", "数据标注专员边界", "仅允许使用共享标注与资产目录工具", "", []CustomServerGrant{
		{
			Server: "data-annotation",
			Tools: []ToolGrant{
				{Name: "annotation_get_spec"},
				{Name: "annotation_propose_task", MaxCalls: 10},
			},
		},
		{
			Server: "asset-catalog",
			Tools: []ToolGrant{
				{Name: "asset_search"},
			},
		},
	})
	if err != nil {
		t.Fatalf("ComposeAgentPolicyYAML: %v", err)
	}
	compiled := CompileSource(yamlSrc, "yaml", CompileOptions{})
	if !compiled.Valid() {
		t.Fatalf("expected valid composed policy, got errors: %+v\nyaml:\n%s", compiled.Errors, yamlSrc)
	}
	snap, err := BuildSnapshot(compiled.Policy, "rev-custom", "")
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if !snap.AllowsTool("read_attachment") || !snap.AllowsTool("inspect_zip_attachment") || !snap.AllowsTool("list_workspace_members") {
		t.Fatal("expected universal read-only tools to be allowed without declaration")
	}
	if !snap.AllowsTool("annotation_get_spec") || !snap.AllowsTool("asset_search") {
		t.Fatal("expected custom MCP tools to be allowed")
	}
	if snap.AllowsTool("annotation_save_ai_draft") {
		t.Fatal("ungranted tool must be denied")
	}
	if !snap.AllowsRoute(http.MethodGet, "/api/workspaces/ws-1/assets") {
		t.Fatal("expected GET /api/workspaces/*/assets to be derived from asset_search")
	}
	if !snap.AllowsRoute(http.MethodGet, "/api/workspaces/ws-1/annotation-tasks") {
		t.Fatal("expected GET /api/workspaces/*/annotation-tasks to be derived from annotation_propose_task")
	}
}

