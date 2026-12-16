// Package agentpolicy implements declarative domain capability policies that
// restrict an agent to an explicit set of tools, sandbox capabilities, scopes,
// and server-side HTTP routes (deny-by-default in strict_allowlist mode).
package agentpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const (
	ModeStandard        = "standard"
	ModeStrictAllowlist = "strict_allowlist"

	PolicyDataAnnotationV1 = "data-annotation-v1"
)

// SandboxConstraints lock down host execution capabilities. Policy constraints
// intersect with runtime permissions and can only restrict, never widen.
type SandboxConstraints struct {
	Shell                 bool `json:"shell"`
	WriteFiles            bool `json:"write_files"`
	ReadFiles             bool `json:"read_files"`
	Skills                bool `json:"skills"`
	ExternalMCP           bool `json:"external_mcp"`
	GenericMulticaRequest bool `json:"generic_multica_request"`
}

// ScopeConstraints bound which workspace/project/asset resources the agent can
// observe or act on.
type ScopeConstraints struct {
	WorkspaceBound bool     `json:"workspace_bound"`
	ProjectScope   string   `json:"project_scope"` // "all" | "bound_project"
	AssetKinds     []string `json:"asset_kinds"`   // e.g. ["dataset"]
}

// StateGuards express server-side business invariants that cannot be bypassed.
type StateGuards struct {
	ForbidAssetDirectWrite    bool     `json:"forbid_asset_direct_write"`
	ForbidHumanMarkOverwrite  bool     `json:"forbid_human_mark_overwrite"`
	ForbidReviewActions       bool     `json:"forbid_review_actions"`
	AllowedGeometryTypes      []string `json:"allowed_geometry_types"`
	RequireHumanConfirmations []string `json:"require_human_confirmations"`
}

// RouteRule defines an allowed HTTP method and path prefix/exact matcher for
// task_token (mat_) requests under strict_allowlist mode.
type RouteRule struct {
	Method string `json:"method"`
	Prefix string `json:"prefix"`
	Exact  bool   `json:"exact,omitempty"`
}

// Policy is a versioned declarative capability contract.
type Policy struct {
	SchemaVersion int                `json:"schema_version"`
	PolicyID      string             `json:"policy_id"`
	Domain        string             `json:"domain"`
	Mode          string             `json:"mode"`
	Title         string             `json:"title"`
	Description   string             `json:"description"`
	Sandbox       SandboxConstraints `json:"sandbox"`
	Scope         ScopeConstraints   `json:"scope"`
	AllowedTools  []string           `json:"allowed_tools"`
	AllowedRoutes []RouteRule        `json:"allowed_routes"`
	StateGuards   StateGuards        `json:"state_guards"`
}

// Config is the agent-level persisted configuration referencing a policy.
type Config struct {
	PolicyID  string         `json:"policy_id"`
	Mode      string         `json:"mode"`
	ProjectID string         `json:"project_id,omitempty"`
	Overrides map[string]any `json:"overrides,omitempty"`
}

// Snapshot is pinned onto agent_task_queue at run claim/start time so mid-run
// edits cannot drift a running task's permissions.
type Snapshot struct {
	Revision  string `json:"revision"`
	ProjectID string `json:"project_id,omitempty"`
	Digest    string `json:"digest"`
	Policy    Policy `json:"policy"`
}

// ToolDescriptor describes an MCP tool exposed by the Harness host.
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	ReadOnly    bool            `json:"read_only,omitempty"`
}

var policyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var builtins = map[string]Policy{
	PolicyDataAnnotationV1: {
		SchemaVersion: 1,
		PolicyID:      PolicyDataAnnotationV1,
		Domain:        "data_annotation",
		Mode:          ModeStrictAllowlist,
		Title:         "Data & Annotation Policy (v1)",
		Description:   "Restricts the agent strictly to built-in data annotation and dataset inspection: inspect ZIP attachments, list workspace members, query dataset assets, propose imports/tasks, and write AI preannotation drafts (bbox/polygon/mask). Forbids shell, file writes, external MCPs, generic multica_request, direct asset mutations, and human review actions.",
		Sandbox: SandboxConstraints{
			Shell:                 false,
			WriteFiles:            false,
			ReadFiles:             false,
			Skills:                false,
			ExternalMCP:           false,
			GenericMulticaRequest: false,
		},
		Scope: ScopeConstraints{
			WorkspaceBound: true,
			ProjectScope:   "all",
			AssetKinds:     []string{"dataset"},
		},
		AllowedTools: []string{
			"multica_read_attachment",
			"multica_inspect_zip_attachment",
			"multica_list_members",
			"multica_search_assets",
			"multica_get_asset",
			"multica_list_asset_versions",
			"annotation_get_spec",
			"annotation_list_tasks",
			"annotation_get_task",
			"annotation_read_image",
			"annotation_propose_asset_import",
			"annotation_propose_task",
			"annotation_save_ai_draft",
		},
		AllowedRoutes: []RouteRule{
			{Method: http.MethodGet, Prefix: "/api/members", Exact: true},
			{Method: http.MethodGet, Prefix: "/api/workspaces/"}, // further narrowed in AllowsRoute
		},
		StateGuards: StateGuards{
			ForbidAssetDirectWrite:    true,
			ForbidHumanMarkOverwrite:  true,
			ForbidReviewActions:       true,
			AllowedGeometryTypes:      []string{"bbox", "polygon", "mask"},
			RequireHumanConfirmations: []string{"annotation_propose_asset_import", "annotation_propose_task"},
		},
	},
}

// Builtins returns all built-in capability policy templates sorted by ID.
func Builtins() []Policy {
	out := make([]Policy, 0, len(builtins))
	for _, p := range builtins {
		out = append(out, clonePolicy(p))
	}
	slices.SortFunc(out, func(a, b Policy) int {
		return strings.Compare(a.PolicyID, b.PolicyID)
	})
	return out
}

// Lookup returns a built-in policy by ID.
func Lookup(id string) (Policy, bool) {
	p, ok := builtins[id]
	if !ok {
		return Policy{}, false
	}
	return clonePolicy(p), true
}

func clonePolicy(p Policy) Policy {
	p.Scope.AssetKinds = slices.Clone(p.Scope.AssetKinds)
	p.AllowedTools = slices.Clone(p.AllowedTools)
	p.AllowedRoutes = slices.Clone(p.AllowedRoutes)
	p.StateGuards.AllowedGeometryTypes = slices.Clone(p.StateGuards.AllowedGeometryTypes)
	p.StateGuards.RequireHumanConfirmations = slices.Clone(p.StateGuards.RequireHumanConfirmations)
	return p
}

// ValidateConfig checks an agent capability policy configuration before save.
func ValidateConfig(cfg Config) (Policy, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeStandard
	}
	if cfg.Mode != ModeStandard && cfg.Mode != ModeStrictAllowlist {
		return Policy{}, errors.New("mode must be standard or strict_allowlist")
	}
	if cfg.Mode == ModeStandard {
		if cfg.PolicyID != "" {
			return Policy{}, errors.New("standard mode cannot bind a strict policy_id")
		}
		return Policy{SchemaVersion: 1, Mode: ModeStandard}, nil
	}
	if !policyIDPattern.MatchString(cfg.PolicyID) {
		return Policy{}, errors.New("invalid policy_id")
	}
	policy, ok := Lookup(cfg.PolicyID)
	if !ok {
		return Policy{}, errors.New("unknown capability policy_id")
	}
	if cfg.ProjectID != "" {
		policy.Scope.ProjectScope = "bound_project"
	}
	return policy, nil
}

// BuildSnapshot constructs a pinned run-time snapshot with a stable SHA-256 digest.
func BuildSnapshot(policy Policy, revision, projectID string) (Snapshot, error) {
	if policy.Mode == ModeStrictAllowlist && projectID != "" {
		policy.Scope.ProjectScope = "bound_project"
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return Snapshot{}, err
	}
	sum := sha256.Sum256(raw)
	return Snapshot{
		Revision:  revision,
		ProjectID: projectID,
		Digest:    hex.EncodeToString(sum[:]),
		Policy:    policy,
	}, nil
}

// IsStrict reports whether the snapshot enforces strict allowlist isolation.
func (s Snapshot) IsStrict() bool {
	return s.Policy.Mode == ModeStrictAllowlist && s.Policy.PolicyID != ""
}

// AllowsTool checks whether an MCP tool name is permitted by this snapshot.
func (s Snapshot) AllowsTool(name string) bool {
	if !s.IsStrict() {
		return true
	}
	return slices.Contains(s.Policy.AllowedTools, name)
}

// HarnessAllowedTools returns the fully-qualified DeepSeek Harness MCP tool
// names (`mcp__multica__<tool>`) permitted for this run.
func (s Snapshot) HarnessAllowedTools() []string {
	if !s.IsStrict() {
		return nil
	}
	out := make([]string, 0, len(s.Policy.AllowedTools))
	for _, name := range s.Policy.AllowedTools {
		out = append(out, "mcp__multica__"+name)
	}
	slices.Sort(out)
	return out
}

// AllowsAssetKind checks whether an asset kind (e.g. "dataset" vs "model") is allowed.
func (s Snapshot) AllowsAssetKind(kind string) bool {
	if !s.IsStrict() || len(s.Policy.Scope.AssetKinds) == 0 {
		return true
	}
	return slices.Contains(s.Policy.Scope.AssetKinds, kind)
}

// AllowsRoute enforces Layer-4 HTTP API fail-closed filtering for mat_ task tokens.
// Any route outside the policy's declared allowlist returns false -> HTTP 403.
func (s Snapshot) AllowsRoute(method, path string) bool {
	if !s.IsStrict() {
		return true
	}
	// Strip trailing slash for comparison except root.
	clean := strings.TrimRight(path, "/")
	if clean == "" {
		clean = "/"
	}
	if method == http.MethodGet && clean == "/api/members" {
		return true
	}
	// Allow read-only workspace dataset catalog & member endpoints bound to the task's workspace.
	if method == http.MethodGet && strings.HasPrefix(clean, "/api/workspaces/") {
		rest := strings.TrimPrefix(clean, "/api/workspaces/")
		parts := strings.Split(rest, "/")
		if len(parts) < 2 {
			return false
		}
		// parts[0] is workspace ID, parts[1] is sub-resource.
		switch parts[1] {
		case "members":
			return len(parts) == 2
		case "assets":
			// Allow GET /assets, /assets/{id}, /assets/{id}/versions, /assets/{id}/versions/{vid},
			// /assets/{id}/versions/{vid}/files, /assets/{id}/versions/{vid}/annotation-spec
			// Forbid signed-content download bypass, dataset-export, or training approval reads.
			for _, seg := range parts[2:] {
				if seg == "training-approval" || seg == "evaluations" || seg == "signed-content" || seg == "dataset-export" {
					return false
				}
			}
			return true
		case "annotation-tasks":
			return true
		}
		return false
	}
	return false
}
