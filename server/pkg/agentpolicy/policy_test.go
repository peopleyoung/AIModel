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

func TestStrictIssueScopedToolsAndRoutes(t *testing.T) {
	policy, err := ValidateConfig(Config{
		PolicyID: PolicyDataAnnotationV1,
		Mode:     ModeStrictAllowlist,
	})
	if err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	snap, err := BuildSnapshot(policy, "rev-issue", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	// Without an issue, current-issue tools must NOT be exposed.
	for _, name := range IssueScopedPlatformToolNames() {
		if snap.AllowsToolForTask(name, false) {
			t.Errorf("tool %q must not be allowed when task has no issue", name)
		}
	}
	// With an issue, all 4 current-issue tools are allowed and exposed under mcp__platform__.
	allowedTools := snap.HarnessAllowedToolsForTask(true)
	for _, name := range IssueScopedPlatformToolNames() {
		if !snap.AllowsToolForTask(name, true) {
			t.Errorf("tool %q must be allowed when task has an issue", name)
		}
		found := false
		for _, fq := range allowedTools {
			if fq == "mcp__platform__"+name {
				found = true
			}
			if len(fq) >= len("mcp__multica__") && fq[:len("mcp__multica__")] == "mcp__multica__" {
				t.Errorf("brand leak: found mcp__multica__ prefix in %q", fq)
			}
		}
		if !found {
			t.Errorf("expected mcp__platform__%s in HarnessAllowedToolsForTask(true), got %v", name, allowedTools)
		}
	}

	// Layer-4 route guard allows ONLY exact current issue operations, never other issues.
	issueID := "01a28293-c61e-7301-aaea-f96dd05f55cf"
	otherID := "01a28293-c61e-7301-aaea-f96dd05f5500"
	for _, tc := range [][2]string{
		{http.MethodGet, "/api/issues/" + issueID},
		{http.MethodPut, "/api/issues/" + issueID},
		{http.MethodGet, "/api/issues/" + issueID + "/comments"},
		{http.MethodPost, "/api/issues/" + issueID + "/comments"},
	} {
		if !snap.AllowsRouteForTask(tc[0], tc[1], issueID) {
			t.Errorf("expected current-issue route %s %s to be allowed", tc[0], tc[1])
		}
	}
	for _, tc := range [][2]string{
		{http.MethodGet, "/api/issues"},
		{http.MethodPost, "/api/issues"},
		{http.MethodDelete, "/api/issues/" + issueID},
		{http.MethodGet, "/api/issues/" + otherID},
		{http.MethodPut, "/api/issues/" + otherID},
		{http.MethodPost, "/api/issues/" + otherID + "/comments"},
	} {
		if snap.AllowsRouteForTask(tc[0], tc[1], issueID) {
			t.Errorf("expected out-of-scope route %s %s to be denied", tc[0], tc[1])
		}
	}
	if !IsStrictAllowedIssueStatus("in_progress") || !IsStrictAllowedIssueStatus("blocked") || !IsStrictAllowedIssueStatus("in_review") {
		t.Fatal("expected in_progress/blocked/in_review to be allowed")
	}
	if IsStrictAllowedIssueStatus("done") || IsStrictAllowedIssueStatus("cancelled") {
		t.Fatal("done and cancelled must not be allowed for strict agents")
	}
}

