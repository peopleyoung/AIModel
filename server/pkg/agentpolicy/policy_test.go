package agentpolicy

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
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
			Server: "annotation",
			Tools: []ToolGrant{
				{Name: "annotation_get_spec"},
				{Name: "annotation_propose_task", MaxCalls: 10},
			},
		},
		{
			Server: "assets",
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

func TestAllowsRouteForTaskForbidsAssetWorkflowAndCollaborationIssues(t *testing.T) {
	issueID := "01a28293-c61e-7301-aaea-f96dd05f55cf"
	wsID := "01a28293-c61e-7301-aaea-f96dd05f55aa"
	assetID := "01a28293-c61e-7301-aaea-f96dd05f55bb"

	policy, err := ValidateConfig(Config{
		PolicyID: PolicyDataAnnotationV1,
		Mode:     ModeStrictAllowlist,
	})
	if err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	snap, err := BuildSnapshot(policy, "rev-asset-wf", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	// Standard asset catalog reads stay allowed for MCP-authorized task tokens.
	for _, tc := range [][2]string{
		{http.MethodGet, "/api/workspaces/" + wsID + "/assets"},
		{http.MethodGet, "/api/workspaces/" + wsID + "/assets/" + assetID},
	} {
		if !snap.AllowsRouteForTask(tc[0], tc[1], issueID) {
			t.Errorf("expected asset catalog route %s %s to remain allowed", tc[0], tc[1])
		}
	}

	// Human-only workflow aggregation, collaboration issue creation, and issue-assets must remain denied.
	for _, tc := range [][2]string{
		{http.MethodGet, "/api/workspaces/" + wsID + "/assets/" + assetID + "/workflow"},
		{http.MethodPost, "/api/workspaces/" + wsID + "/assets/" + assetID + "/collaboration-issues"},
		{http.MethodGet, "/api/workspaces/" + wsID + "/assets/" + assetID + "/collaboration-issues"},
		{http.MethodGet, "/api/issues/" + issueID + "/assets"},
	} {
		if snap.AllowsRouteForTask(tc[0], tc[1], issueID) {
			t.Errorf("expected human-only workflow route %s %s to be denied", tc[0], tc[1])
		}
	}
}

func TestHarnessMCPToolNameMatchesRuntimeContract(t *testing.T) {
	tests := []struct {
		name       string
		serverName string
		rawName    string
		want       string
	}{
		{
			name:       "production annotation regression",
			serverName: "custom_annotation_25d36568",
			rawName:    "annotation_propose_model_preannotate",
			want:       "mcp__custom_annotation_25d36568__annotation_propose_da377a0a06bb",
		},
		{
			name:       "length 63 stays unchanged",
			serverName: "s",
			rawName:    strings.Repeat("a", 55),
			want:       "mcp__s__" + strings.Repeat("a", 55),
		},
		{
			name:       "length 64 stays unchanged",
			serverName: "s",
			rawName:    strings.Repeat("a", 56),
			want:       "mcp__s__" + strings.Repeat("a", 56),
		},
		{
			name:       "length 65 is hashed",
			serverName: "s",
			rawName:    strings.Repeat("a", 57),
			want:       "mcp__s__" + strings.Repeat("a", 43) + "_9fb5156b525a",
		},
		{
			name:       "short dotted name",
			serverName: "s",
			rawName:    "tool.v1",
			want:       "mcp__s__tool_v1_0e9adc1d122b",
		},
		{
			name:       "short slashed name",
			serverName: "s",
			rawName:    "ns/op",
			want:       "mcp__s__ns_op_7a1c976f0fcd",
		},
		{
			name:       "short colon name",
			serverName: "s",
			rawName:    "a:b",
			want:       "mcp__s__a_b_c68aff7abc4e",
		},
		{
			name:       "short spaced name",
			serverName: "s",
			rawName:    "a b",
			want:       "mcp__s__a_b_eae83beb362e",
		},
		{
			name:       "long invalid name",
			serverName: "s",
			rawName:    strings.Repeat("a", 80) + ".invalid",
			want:       "mcp__s__" + strings.Repeat("a", 43) + "_a388bcfb416c",
		},
		{
			name:       "long BMP name",
			serverName: "s",
			rawName:    strings.Repeat("中文", 40),
			want:       "mcp__s______________________________________________dd6cbcd7768e",
		},
		{
			name:       "long non BMP name",
			serverName: "s",
			rawName:    strings.Repeat("😀", 30),
			want:       "mcp__s______________________________________________af4975cf27b9",
		},
		{
			name:       "non BMP in server and tool",
			serverName: "server😀",
			rawName:    "tool😀",
			want:       "mcp__server____tool___bebb16cc64c0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HarnessMCPToolName(tt.serverName, tt.rawName)
			if got != tt.want {
				t.Fatalf("HarnessMCPToolName(%q, %q) = %q, want %q", tt.serverName, tt.rawName, got, tt.want)
			}
			if len(got) > 64 {
				t.Fatalf("public name length = %d, want at most 64", len(got))
			}
			for _, char := range got {
				if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '_' || char == '-') {
					t.Fatalf("public name contains invalid character %q: %q", char, got)
				}
			}
		})
	}
}

func TestHarnessAllowedToolsForTaskUsesRuntimePublicNames(t *testing.T) {
	snap := Snapshot{
		Policy: Policy{
			PolicyID: PolicyAgentCustom,
			Mode:     ModeStrictAllowlist,
			AllowedBuiltinTools: []ToolGrant{
				{Name: "annotation_propose_model_preannotate"},
				{Name: "asset_search"},
			},
		},
		CustomConnections: []remotemcp.Connection{
			{
				ContributionID: remotemcp.WorkspaceMCPContributionPrefix + "25d36568",
				ServerName:     "annotation",
				ApprovedTools: []remotemcp.Tool{
					{Name: "annotation_propose_model_preannotate"},
					{Name: "annotation_read_image"},
					{Name: "annotation_read_image"},
				},
			},
			{
				ContributionID: remotemcp.WorkspaceMCPContributionPrefix + "a1b2c3d4",
				ServerName:     "assets",
				ApprovedTools: []remotemcp.Tool{
					{Name: "asset_search"},
					{Name: "asset_get"},
				},
			},
			{
				ContributionID: remotemcp.WorkspaceMCPContributionPrefix + "deadbeef",
				ServerName:     "data-processing",
				ApprovedTools: []remotemcp.Tool{
					{Name: "data_list_local_entries"},
				},
			},
		},
	}

	want := []string{
		"mcp__custom_annotation_25d36568__annotation_propose_da377a0a06bb",
		"mcp__custom_annotation_25d36568__annotation_read_image",
		"mcp__custom_assets_a1b2c3d4__asset_get",
		"mcp__custom_assets_a1b2c3d4__asset_search",
		"mcp__custom_data_processing_deadbeef__data_list_local_entries",
		"mcp__platform__annotation_propose_model_preannotate",
		"mcp__platform__asset_search",
		"mcp__platform__inspect_zip_attachment",
		"mcp__platform__list_workspace_members",
		"mcp__platform__read_attachment",
	}
	slices.Sort(want)
	got := snap.HarnessAllowedToolsForTask(false)
	if !slices.Equal(got, want) {
		t.Fatalf("HarnessAllowedToolsForTask(false) = %v, want %v", got, want)
	}
	if !slices.IsSorted(got) {
		t.Fatalf("HarnessAllowedToolsForTask(false) is not sorted: %v", got)
	}
	if snap.HarnessAllowedToolsForTask(true) == nil {
		t.Fatal("strict task with an issue must return an explicit allowlist")
	}

	nonStrict := snap
	nonStrict.Policy.Mode = ModeStandard
	if got := nonStrict.HarnessAllowedToolsForTask(false); got != nil {
		t.Fatalf("non-strict HarnessAllowedToolsForTask(false) = %v, want nil", got)
	}
}
