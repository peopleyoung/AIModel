package agentpolicy

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCompiledPolicySerializesEmptyStateGuardSlicesAsArrays(t *testing.T) {
	cases := []struct {
		name   string
		grants []CustomServerGrant
	}{
		{
			name: "assets and training without annotation tools",
			grants: []CustomServerGrant{
				{Server: "assets", Tools: []ToolGrant{{Name: "asset_search"}}},
				{Server: "training", Tools: []ToolGrant{{Name: "training_list_jobs"}}},
			},
		},
		{
			name: "read-only tools without human confirmation tools",
			grants: []CustomServerGrant{
				{Server: "training", Tools: []ToolGrant{{Name: "training_list_jobs"}}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, err := ComposeAgentPolicyYAML("", "Read-only policy", "", "", tc.grants)
			if err != nil {
				t.Fatalf("ComposeAgentPolicyYAML: %v", err)
			}
			compiled := CompileSource(source, "yaml", CompileOptions{})
			if !compiled.Valid() {
				t.Fatalf("CompileSource errors: %+v\nsource:\n%s", compiled.Errors, source)
			}

			encoded, err := json.Marshal(compiled.Policy)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &raw); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			var stateGuards map[string]json.RawMessage
			if err := json.Unmarshal(raw["state_guards"], &stateGuards); err != nil {
				t.Fatalf("decode state_guards: %v", err)
			}
			for _, field := range []string{"allowed_geometry_types", "require_human_confirmations"} {
				if got := string(stateGuards[field]); got != "[]" {
					t.Errorf("state_guards.%s = %s, want [] in %s", field, got, encoded)
				}
			}
			for _, field := range []string{"allowed_tools", "allowed_builtin_tools", "allowed_custom_tools", "allowed_routes"} {
				if got := string(raw[field]); len(got) == 0 || got[0] != '[' {
					t.Errorf("%s = %s, want a JSON array in %s", field, got, encoded)
				}
			}
			var scope map[string]json.RawMessage
			if err := json.Unmarshal(raw["scope"], &scope); err != nil {
				t.Fatalf("decode scope: %v", err)
			}
			if got := string(scope["asset_kinds"]); len(got) == 0 || got[0] != '[' {
				t.Errorf("scope.asset_kinds = %s, want a JSON array in %s", got, encoded)
			}
			var customTools []json.RawMessage
			if err := json.Unmarshal(raw["allowed_custom_tools"], &customTools); err != nil {
				t.Fatalf("decode allowed_custom_tools: %v", err)
			}
			for _, customTool := range customTools {
				var grant map[string]json.RawMessage
				if err := json.Unmarshal(customTool, &grant); err != nil {
					t.Fatalf("decode custom tool grant: %v", err)
				}
				if got := string(grant["tools"]); len(got) == 0 || got[0] != '[' {
					t.Errorf("custom tools = %s, want a JSON array in %s", got, encoded)
				}
			}
		})
	}
}

func TestPolicyCloneInitializesNilSlicesForJSON(t *testing.T) {
	policy := (Policy{AllowedCustomTools: []CustomServerGrant{{Server: "custom-server"}}}).Clone()
	if policy.Scope.AssetKinds == nil || policy.AllowedTools == nil || policy.AllowedBuiltinTools == nil || policy.AllowedCustomTools == nil || policy.AllowedRoutes == nil {
		t.Fatalf("policy clone left a top-level slice nil: %+v", policy)
	}
	if policy.AllowedCustomTools[0].Tools == nil || policy.StateGuards.AllowedGeometryTypes == nil || policy.StateGuards.RequireHumanConfirmations == nil {
		t.Fatalf("policy clone left a nested slice nil: %+v", policy)
	}
}

func TestEmbeddedDataAnnotationBuiltinIsSchemaV2(t *testing.T) {
	p, ok := Lookup(PolicyDataAnnotationV1)
	if !ok {
		t.Fatal("expected embedded data-annotation-v1 builtin")
	}
	if p.SchemaVersion != 2 {
		t.Fatalf("expected schema_version=2, got %d", p.SchemaVersion)
	}
	if !p.Builtin {
		t.Fatal("expected builtin=true")
	}
	if !strings.HasPrefix(p.ContentSHA256, "sha256:") || len(p.ContentSHA256) != len("sha256:")+64 {
		t.Fatalf("unexpected content_sha256: %q", p.ContentSHA256)
	}
	if strings.TrimSpace(p.RawSource) == "" || p.SourceFormat != "yaml" {
		t.Fatalf("expected embedded yaml raw_source, got format=%q len=%d", p.SourceFormat, len(p.RawSource))
	}
	snap, err := BuildSnapshot(p, "rev-builtin-v2", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if got := snap.BuiltinToolMaxCalls("annotation_save_ai_draft"); got != 200 {
		t.Fatalf("expected annotation_save_ai_draft max_calls=200, got %d", got)
	}
	if got := snap.BuiltinToolMaxCalls("annotation_propose_task"); got != 10 {
		t.Fatalf("expected annotation_propose_task max_calls=10, got %d", got)
	}
	if got := snap.BuiltinToolMaxCalls("list_workspace_members"); got != MaxTaskToolCalls {
		t.Fatalf("expected default max_calls=%d, got %d", MaxTaskToolCalls, got)
	}
	if got := snap.BuiltinToolMaxCalls("multica_request"); got != 0 {
		t.Fatalf("expected disallowed tool max_calls=0, got %d", got)
	}
}

func TestCompileSourceCanonicalHashMatchesBetweenYAMLAndJSON(t *testing.T) {
	yamlSrc := `
schema_version: 2
policy_id: pcb-qc-v1
domain: data_annotation
mode: strict_allowlist
title: PCB QC Policy
description: Inspect datasets and call vision MCP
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
  - name: annotation_save_ai_draft
    max_calls: 50
allowed_custom_tools:
  - server: pcb-vision-mcp
    tools:
      - name: detect_defects
        max_calls: 40
      - estimate_score
state_guards:
  forbid_asset_direct_write: true
  forbid_human_mark_overwrite: true
  forbid_review_actions: true
  allowed_geometry_types:
    - polygon
    - bbox
`
	jsonSrc := `{
  "title": "PCB QC Policy",
  "description": "Inspect datasets and call vision MCP",
  "mode": "strict_allowlist",
  "domain": "data_annotation",
  "policy_id": "pcb-qc-v1",
  "schema_version": 2,
  "scope": {"asset_kinds": ["dataset"], "project_scope": "all", "workspace_bound": true},
  "allowed_builtin_tools": [{"name": "annotation_save_ai_draft", "max_calls": 50}, "multica_search_assets"],
  "allowed_custom_tools": [{"server": "pcb-vision-mcp", "tools": ["estimate_score", {"name": "detect_defects", "max_calls": 40}]}],
  "state_guards": {"allowed_geometry_types": ["bbox", "polygon"]}
}`

	yRes := CompileSource(yamlSrc, "yaml", CompileOptions{})
	if !yRes.Valid() {
		t.Fatalf("expected valid YAML, got errors: %+v", yRes.Errors)
	}
	jRes := CompileSource(jsonSrc, "json", CompileOptions{})
	if !jRes.Valid() {
		t.Fatalf("expected valid JSON, got errors: %+v", jRes.Errors)
	}
	if yRes.ContentSHA256 != jRes.ContentSHA256 {
		t.Fatalf("canonical digest mismatch: yaml=%s json=%s\nyamlJSON=%s\njsonJSON=%s",
			yRes.ContentSHA256, jRes.ContentSHA256, string(yRes.CanonicalJSON), string(jRes.CanonicalJSON))
	}
	snap, err := BuildSnapshot(yRes.Policy, "rev-1", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if maxCalls, ok := snap.CustomToolMaxCalls("pcb-vision-mcp", "detect_defects"); !ok || maxCalls != 40 {
		t.Fatalf("expected detect_defects max_calls=40, got ok=%v max=%d", ok, maxCalls)
	}
	if maxCalls, ok := snap.CustomToolMaxCalls("pcb-vision-mcp", "estimate_score"); !ok || maxCalls != MaxTaskToolCalls {
		t.Fatalf("expected estimate_score default max_calls, got ok=%v max=%d", ok, maxCalls)
	}
	if _, ok := snap.CustomToolMaxCalls("pcb-vision-mcp", "other"); ok {
		t.Fatal("expected ungranted custom tool to be denied")
	}
}

func TestCompileSourceRejectsViolationsWithLineNumbers(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		format   string
		wantCode string
		wantLine int
	}{
		{
			name: "sandbox privilege escalation",
			src: `schema_version: 2
policy_id: bad-sandbox
domain: custom
mode: strict_allowlist
title: Bad Sandbox
sandbox:
  shell: true
allowed_builtin_tools:
  - multica_list_members
`,
			format:   "yaml",
			wantCode: "sandbox_privilege_escalation",
			wantLine: 7,
		},
		{
			name: "unknown builtin tool multica_request",
			src: `schema_version: 2
policy_id: bad-tool
domain: custom
mode: strict_allowlist
title: Bad Tool
allowed_builtin_tools:
  - multica_list_members
  - multica_request
`,
			format:   "yaml",
			wantCode: "unknown_builtin_tool",
			wantLine: 8,
		},
		{
			name: "reserved builtin id shadowing",
			src: `schema_version: 2
policy_id: data-annotation-v1
domain: data_annotation
mode: strict_allowlist
title: Shadow Builtin
allowed_builtin_tools:
  - multica_list_members
`,
			format:   "yaml",
			wantCode: "reserved_policy_id",
			wantLine: 2,
		},
		{
			name: "unknown field",
			src: `schema_version: 2
policy_id: extra-key
domain: custom
mode: strict_allowlist
title: Extra Key
allowed_routes:
  - method: GET
allowed_builtin_tools:
  - multica_list_members
`,
			format:   "yaml",
			wantCode: "unknown_field",
			wantLine: 6,
		},
		{
			name: "duplicate key",
			src: `schema_version: 2
policy_id: dup-key
domain: custom
mode: strict_allowlist
title: First
title: Second
allowed_builtin_tools:
  - multica_list_members
`,
			format:   "yaml",
			wantCode: "duplicate_key",
			wantLine: 6,
		},
		{
			name: "yaml alias forbidden",
			src: `schema_version: 2
policy_id: alias-bomb
domain: custom
mode: strict_allowlist
title: &a Alias
description: *a
allowed_builtin_tools:
  - multica_list_members
`,
			format:   "yaml",
			wantCode: "yaml_alias_forbidden",
			wantLine: 5,
		},
		{
			name: "state guard weakened",
			src: `schema_version: 2
policy_id: weak-guard
domain: data_annotation
mode: strict_allowlist
title: Weak Guard
allowed_builtin_tools:
  - annotation_save_ai_draft
state_guards:
  forbid_review_actions: false
`,
			format:   "yaml",
			wantCode: "state_guard_weakened",
			wantLine: 9,
		},
		{
			name: "missing human confirmation guard",
			src: `schema_version: 2
policy_id: missing-confirm
domain: data_annotation
mode: strict_allowlist
title: Missing Confirm
allowed_builtin_tools:
  - annotation_propose_task
state_guards:
  require_human_confirmations: []
`,
			format:   "yaml",
			wantCode: "confirmation_guard_required",
			wantLine: 9,
		},
		{
			name: "invalid max_calls",
			src: `schema_version: 2
policy_id: bad-max
domain: custom
mode: strict_allowlist
title: Bad Max
allowed_custom_tools:
  - server: qc-mcp
    tools:
      - name: run_check
        max_calls: 999
`,
			format:   "yaml",
			wantCode: "invalid_max_calls",
			wantLine: 10,
		},
		{
			name:     "oversized source",
			src:      strings.Repeat("a", MaxPolicySourceBytes+1),
			format:   "yaml",
			wantCode: "source_too_large",
			wantLine: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := CompileSource(tc.src, tc.format, CompileOptions{})
			if res.Valid() {
				t.Fatalf("expected validation error %s, got valid policy", tc.wantCode)
			}
			found := false
			for _, e := range res.Errors {
				if e.Code == tc.wantCode {
					found = true
					if tc.wantLine > 0 && e.Line != tc.wantLine {
						t.Errorf("expected line %d for %s, got line %d (%+v)", tc.wantLine, tc.wantCode, e.Line, e)
					}
					break
				}
			}
			if !found {
				t.Fatalf("expected error code %q, got %+v", tc.wantCode, res.Errors)
			}
		})
	}
}

func TestDerivedRoutesNarrowAccessByBuiltinTools(t *testing.T) {
	src := `schema_version: 2
policy_id: members-only
domain: directory
mode: strict_allowlist
title: Members Only
allowed_builtin_tools:
  - multica_list_members
`
	res := CompileSource(src, "yaml", CompileOptions{})
	if !res.Valid() {
		t.Fatalf("unexpected compile errors: %+v", res.Errors)
	}
	snap, err := BuildSnapshot(res.Policy, "rev-members", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if !snap.AllowsRoute(http.MethodGet, "/api/members") {
		t.Error("expected GET /api/members allowed")
	}
	if !snap.AllowsRoute(http.MethodGet, "/api/workspaces/ws-1/members") {
		t.Error("expected GET /api/workspaces/ws-1/members allowed")
	}
	if snap.AllowsRoute(http.MethodGet, "/api/workspaces/ws-1/assets") {
		t.Error("expected GET /api/workspaces/ws-1/assets denied when no asset tools granted")
	}
	if snap.AllowsRoute(http.MethodGet, "/api/workspaces/ws-1/annotation-tasks") {
		t.Error("expected GET /api/workspaces/ws-1/annotation-tasks denied when no annotation tools granted")
	}
}
