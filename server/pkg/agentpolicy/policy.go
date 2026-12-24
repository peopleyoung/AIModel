// Package agentpolicy implements declarative domain capability policies that
// restrict an agent to an explicit set of tools, sandbox capabilities, scopes,
// and server-side HTTP routes (deny-by-default in strict_allowlist mode).
package agentpolicy

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	ModeStandard        = "standard"
	ModeStrictAllowlist = "strict_allowlist"

	PolicyDataAnnotationV1 = "data-annotation-v1"
	PolicyModelTrainingV1  = "model-training-v1"
)

//go:embed builtins/*.yaml
var builtinFS embed.FS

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

// ToolGrant grants a single built-in or custom MCP tool, optionally capped by max_calls per task.
type ToolGrant struct {
	Name     string `json:"name"`
	MaxCalls int    `json:"max_calls,omitempty"`
}

// CustomServerGrant grants specific pinned tools on a workspace HTTP MCP server.
type CustomServerGrant struct {
	Server string      `json:"server"`
	Tools  []ToolGrant `json:"tools"`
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

// Policy is a versioned declarative capability contract (Schema v2; v1 snapshots remain readable).
type Policy struct {
	SchemaVersion       int                 `json:"schema_version"`
	PolicyID            string              `json:"policy_id"`
	Domain              string              `json:"domain"`
	Mode                string              `json:"mode"`
	Title               string              `json:"title"`
	Description         string              `json:"description"`
	Sandbox             SandboxConstraints  `json:"sandbox"`
	Scope               ScopeConstraints    `json:"scope"`
	AllowedTools        []string            `json:"allowed_tools"`
	AllowedBuiltinTools []ToolGrant         `json:"allowed_builtin_tools"`
	AllowedCustomTools  []CustomServerGrant `json:"allowed_custom_tools"`
	AllowedRoutes       []RouteRule         `json:"allowed_routes"`
	StateGuards         StateGuards         `json:"state_guards"`
	ContentSHA256       string              `json:"content_sha256,omitempty"`
	Builtin             bool                `json:"builtin,omitempty"`
	SourceFormat        string              `json:"source_format,omitempty"`
	RawSource           string              `json:"raw_source,omitempty"`
}

// Config is the agent-level persisted configuration referencing a built-in or
// workspace-published immutable capability policy version.
type Config struct {
	PolicyID        string         `json:"policy_id"`
	PolicyVersionID string         `json:"policy_version_id,omitempty"`
	Mode            string         `json:"mode"`
	ProjectID       string         `json:"project_id,omitempty"`
	Overrides       map[string]any `json:"overrides,omitempty"`
}

// Snapshot is pinned onto agent_task_queue at run claim/start time so mid-run
// edits cannot drift a running task's permissions.
type Snapshot struct {
	Revision          string                 `json:"revision"`
	PolicyVersionID   string                 `json:"policy_version_id,omitempty"`
	ProjectID         string                 `json:"project_id,omitempty"`
	Digest            string                 `json:"digest"`
	Policy            Policy                 `json:"policy"`
	CustomConnections []remotemcp.Connection `json:"custom_connections,omitempty"`
}

// CustomMCPServerKey computes the deterministic MCP server key registered in
// Harness (`custom_<sanitized>_<id8>`) for a workspace HTTP MCP server.
func CustomMCPServerKey(serverName, serverID string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(serverName)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	sanitized := strings.Trim(b.String(), "_")
	for strings.Contains(sanitized, "__") {
		sanitized = strings.ReplaceAll(sanitized, "__", "_")
	}
	if sanitized == "" {
		sanitized = "mcp"
	}
	if len(sanitized) > 32 {
		sanitized = sanitized[:32]
	}
	shortID := strings.ReplaceAll(strings.TrimSpace(serverID), "-", "")
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	if shortID == "" {
		return "custom_" + sanitized
	}
	return "custom_" + sanitized + "_" + shortID
}

// ToolDescriptor describes an MCP tool exposed by the Harness host.
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	ReadOnly    bool            `json:"read_only,omitempty"`
}

var policyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var builtins = map[string]Policy{}

func init() {
	entries, err := fs.ReadDir(builtinFS, "builtins")
	if err != nil {
		panic(fmt.Sprintf("agentpolicy: read embedded builtins: %v", err))
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		raw, err := builtinFS.ReadFile("builtins/" + entry.Name())
		if err != nil {
			panic(fmt.Sprintf("agentpolicy: read embedded %s: %v", entry.Name(), err))
		}
		res := CompileSource(string(raw), "yaml", CompileOptions{AllowBuiltinID: true})
		if !res.Valid() {
			panic(fmt.Sprintf("agentpolicy: invalid embedded builtin %s: %+v", entry.Name(), res.Errors))
		}
		builtins[res.Policy.PolicyID] = res.Policy
	}
}

// Builtins returns all built-in capability policy templates sorted by ID.
func Builtins() []Policy {
	out := make([]Policy, 0, len(builtins))
	for _, p := range builtins {
		out = append(out, p.Clone())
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
	return p.Clone(), true
}

// Clone returns a deep copy with all policy arrays initialized for JSON output.
func (p Policy) Clone() Policy {
	p.Scope.AssetKinds = cloneNonNil(p.Scope.AssetKinds)
	p.AllowedTools = cloneNonNil(p.AllowedTools)
	p.AllowedBuiltinTools = cloneNonNil(p.AllowedBuiltinTools)
	clonedCustom := make([]CustomServerGrant, len(p.AllowedCustomTools))
	for i, sg := range p.AllowedCustomTools {
		clonedCustom[i] = CustomServerGrant{
			Server: sg.Server,
			Tools:  cloneNonNil(sg.Tools),
		}
	}
	p.AllowedCustomTools = clonedCustom
	p.AllowedRoutes = cloneNonNil(p.AllowedRoutes)
	p.StateGuards.AllowedGeometryTypes = cloneNonNil(p.StateGuards.AllowedGeometryTypes)
	p.StateGuards.RequireHumanConfirmations = cloneNonNil(p.StateGuards.RequireHumanConfirmations)
	return p
}

func cloneNonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return slices.Clone(values)
}

// ValidateConfig checks an agent capability policy configuration against built-in templates.
// Custom workspace policy bindings (PolicyVersionID != "") are resolved by the handler
// against workspace_capability_policy.
func ValidateConfig(cfg Config) (Policy, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeStandard
	}
	if cfg.Mode != ModeStandard && cfg.Mode != ModeStrictAllowlist {
		return Policy{}, errors.New("mode must be standard or strict_allowlist")
	}
	if cfg.Mode == ModeStandard {
		if cfg.PolicyID != "" || cfg.PolicyVersionID != "" {
			return Policy{}, errors.New("standard mode cannot bind a strict policy_id")
		}
		return Policy{
			SchemaVersion:       2,
			Mode:                ModeStandard,
			Scope:               ScopeConstraints{AssetKinds: []string{}},
			AllowedTools:        []string{},
			AllowedBuiltinTools: []ToolGrant{},
			AllowedCustomTools:  []CustomServerGrant{},
			AllowedRoutes:       []RouteRule{},
			StateGuards: StateGuards{
				AllowedGeometryTypes:      []string{},
				RequireHumanConfirmations: []string{},
			},
		}, nil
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
	return BuildVersionedSnapshot(policy, revision, "", projectID)
}

// BuildVersionedSnapshot constructs a pinned run-time snapshot referencing an optional
// immutable workspace_capability_policy version ID.
func BuildVersionedSnapshot(policy Policy, revision, policyVersionID, projectID string) (Snapshot, error) {
	p := policy.Clone()
	// Strip RawSource from the pinned task snapshot to keep agent_task_queue compact.
	p.RawSource = ""
	if p.Mode == ModeStrictAllowlist && projectID != "" {
		p.Scope.ProjectScope = "bound_project"
	}
	canonical := canonicalizePolicy(p)
	raw, err := json.Marshal(canonical)
	if err != nil {
		return Snapshot{}, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if p.ContentSHA256 == "" {
		p.ContentSHA256 = "sha256:" + digest
	}
	return Snapshot{
		Revision:        revision,
		PolicyVersionID: policyVersionID,
		ProjectID:       projectID,
		Digest:          digest,
		Policy:          p,
	}, nil
}

// IsStrict reports whether the snapshot enforces strict allowlist isolation.
func (s Snapshot) IsStrict() bool {
	return s.Policy.Mode == ModeStrictAllowlist && s.Policy.PolicyID != ""
}

// BuiltinMCPServerName is the canonical MCP server key registered for built-in
// platform tools (`mcp__platform__<tool>`).
const BuiltinMCPServerName = "platform"

const (
	harnessMCPToolNameMaxLength   = 64
	harnessMCPToolNameHashLength  = 12
	harnessMCPToolNamePrefixLimit = harnessMCPToolNameMaxLength - harnessMCPToolNameHashLength - 1
)

// HarnessMCPToolName derives the model-facing MCP tool name used by Harness.
// It mirrors the runtime's UTF-16 normalization, length limit, and identity hash.
func HarnessMCPToolName(serverName, rawToolName string) string {
	joined := "mcp__" + serverName + "__" + rawToolName
	normalized := normalizeHarnessMCPToolName(joined)
	if normalized == joined && len(normalized) <= harnessMCPToolNameMaxLength {
		return normalized
	}
	hashInput := serverName + "\x00" + rawToolName
	digest := sha256.Sum256([]byte(hashInput))
	hash := hex.EncodeToString(digest[:])[:harnessMCPToolNameHashLength]
	prefixLength := len(normalized)
	if prefixLength > harnessMCPToolNamePrefixLimit {
		prefixLength = harnessMCPToolNamePrefixLimit
	}
	return normalized[:prefixLength] + "_" + hash
}

func normalizeHarnessMCPToolName(name string) string {
	var normalized strings.Builder
	normalized.Grow(len(name))
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			normalized.WriteRune(r)
		} else if r > 0xffff {
			// JavaScript replaces both UTF-16 surrogate code units for a non-BMP rune.
			normalized.WriteString("__")
		} else {
			normalized.WriteByte('_')
		}
	}
	return normalized.String()
}

// CanonicalBuiltinToolName normalizes legacy `multica_*` built-in tool aliases to
// their brand-free canonical platform tool names.
func CanonicalBuiltinToolName(name string) string {
	switch name {
	case "multica_read_attachment":
		return "read_attachment"
	case "multica_inspect_zip_attachment":
		return "inspect_zip_attachment"
	case "multica_list_members":
		return "list_workspace_members"
	case "multica_search_assets":
		return "asset_search"
	case "multica_get_asset":
		return "asset_get"
	case "multica_list_asset_versions":
		return "asset_list_versions"
	case "multica_get_asset_lineage":
		return "asset_get_lineage"
	default:
		return name
	}
}

// EffectiveBuiltinToolNames returns all permitted built-in MCP tool names,
// always unioning universal read-only platform tools (which require no declaration).
func (s Snapshot) EffectiveBuiltinToolNames() []string {
	return s.EffectiveBuiltinToolNamesForTask(false)
}

// EffectiveBuiltinToolNamesForTask returns permitted built-in MCP tool names for a
// task. When hasIssue is true, current-issue collaboration tools (strictly pinned to
// task.IssueID) are automatically included.
func (s Snapshot) EffectiveBuiltinToolNamesForTask(hasIssue bool) []string {
	extra := len(universalPlatformTools)
	if hasIssue {
		extra += len(issueScopedPlatformTools)
	}
	seen := make(map[string]struct{}, len(s.Policy.AllowedBuiltinTools)+len(s.Policy.AllowedTools)+extra)
	out := make([]string, 0, len(s.Policy.AllowedBuiltinTools)+len(s.Policy.AllowedTools)+extra)
	add := func(name string) {
		name = CanonicalBuiltinToolName(name)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, name := range UniversalPlatformToolNames() {
		add(name)
	}
	if hasIssue {
		for _, name := range IssueScopedPlatformToolNames() {
			add(name)
		}
	}
	if len(s.Policy.AllowedBuiltinTools) > 0 {
		for _, g := range s.Policy.AllowedBuiltinTools {
			add(g.Name)
		}
	} else {
		for _, name := range s.Policy.AllowedTools {
			add(name)
		}
	}
	slices.Sort(out)
	return out
}

// AllowsTool checks whether an MCP tool name (universal, built-in, or custom HTTP MCP)
// is permitted by this snapshot.
func (s Snapshot) AllowsTool(name string) bool {
	return s.AllowsToolForTask(name, false)
}

// AllowsToolForTask checks whether an MCP tool name is permitted by this snapshot,
// accounting for current-issue collaboration tools when hasIssue is true.
func (s Snapshot) AllowsToolForTask(name string, hasIssue bool) bool {
	if !s.IsStrict() {
		return true
	}
	canonical := CanonicalBuiltinToolName(name)
	if IsUniversalPlatformTool(canonical) {
		return true
	}
	if hasIssue && IsIssueScopedPlatformTool(canonical) {
		return true
	}
	if slices.Contains(s.EffectiveBuiltinToolNamesForTask(hasIssue), canonical) {
		return true
	}
	for _, sg := range s.Policy.AllowedCustomTools {
		for _, g := range sg.Tools {
			if g.Name == name || g.Name == canonical {
				return true
			}
		}
	}
	return false
}

// BuiltinToolMaxCalls returns the per-task call limit for a permitted built-in tool.
// Returns 0 if the tool is not permitted.
func (s Snapshot) BuiltinToolMaxCalls(name string) int {
	if !s.IsStrict() {
		return MaxTaskToolCalls
	}
	canonical := CanonicalBuiltinToolName(name)
	for _, g := range s.Policy.AllowedBuiltinTools {
		if CanonicalBuiltinToolName(g.Name) == canonical {
			if g.MaxCalls > 0 {
				return g.MaxCalls
			}
			return MaxTaskToolCalls
		}
	}
	if IsUniversalPlatformTool(canonical) || IsIssueScopedPlatformTool(canonical) || slices.Contains(s.EffectiveBuiltinToolNamesForTask(true), canonical) {
		return MaxTaskToolCalls
	}
	return 0
}

// CustomToolMaxCalls returns the per-task call limit for a permitted custom HTTP MCP tool.
func (s Snapshot) CustomToolMaxCalls(server, name string) (int, bool) {
	if !s.IsStrict() {
		return MaxTaskToolCalls, true
	}
	for _, sg := range s.Policy.AllowedCustomTools {
		if sg.Server != server {
			continue
		}
		for _, g := range sg.Tools {
			if g.Name == name {
				if g.MaxCalls > 0 {
					return g.MaxCalls, true
				}
				return MaxTaskToolCalls, true
			}
		}
	}
	return 0, false
}

// HarnessAllowedTools returns the fully-qualified runtime MCP tool names
// (`mcp__platform__<tool>` and `mcp__custom_<server>__<tool>`) permitted for this run.
func (s Snapshot) HarnessAllowedTools() []string {
	return s.HarnessAllowedToolsForTask(false)
}

// HarnessAllowedToolsForTask returns the fully-qualified runtime MCP tool names
// permitted for a task, including current-issue collaboration tools when hasIssue is true.
func (s Snapshot) HarnessAllowedToolsForTask(hasIssue bool) []string {
	if !s.IsStrict() {
		return nil
	}
	names := s.EffectiveBuiltinToolNamesForTask(hasIssue)
	out := make([]string, 0, len(names)+len(s.CustomConnections)*2)
	seen := make(map[string]struct{}, cap(out))
	appendName := func(serverName, rawToolName string) {
		name := HarnessMCPToolName(serverName, rawToolName)
		if _, exists := seen[name]; exists {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, name := range names {
		appendName(BuiltinMCPServerName, name)
	}
	for _, conn := range s.CustomConnections {
		serverID := strings.TrimPrefix(conn.ContributionID, remotemcp.WorkspaceMCPContributionPrefix)
		serverKey := CustomMCPServerKey(conn.ServerName, serverID)
		for _, tool := range conn.ApprovedTools {
			appendName(serverKey, tool.Name)
		}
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
// Any route outside the policy's derived route rules returns false -> HTTP 403.
func (s Snapshot) AllowsRoute(method, path string) bool {
	return s.AllowsRouteForTask(method, path, "")
}

// AllowsRouteForTask enforces Layer-4 HTTP API fail-closed filtering for mat_ task
// tokens. When taskIssueID is non-empty, exact operations on that assigned issue
// (read issue, list/post comments, update issue) are permitted while cross-issue
// access remains denied.
func (s Snapshot) AllowsRouteForTask(method, path, taskIssueID string) bool {
	if !s.IsStrict() {
		return true
	}
	clean := strings.TrimRight(path, "/")
	if clean == "" {
		clean = "/"
	}
	if issueID := strings.TrimSpace(taskIssueID); issueID != "" {
		issueRoot := "/api/issues/" + issueID
		issueComments := issueRoot + "/comments"
		switch {
		case method == http.MethodGet && clean == issueRoot:
			return true
		case method == http.MethodPut && clean == issueRoot:
			return true
		case method == http.MethodGet && clean == issueComments:
			return true
		case method == http.MethodPost && clean == issueComments:
			return true
		}
	}
	if method != http.MethodGet {
		return false
	}
	// Derive effective allowed route groups from AllowedBuiltinTools / AllowedTools.
	routes := s.Policy.AllowedRoutes
	if len(routes) == 0 {
		routes = DeriveAllowedRoutes(s.EffectiveBuiltinToolNames())
	}
	hasRule := func(prefix string, exact bool) bool {
		for _, r := range routes {
			if r.Method == method && r.Prefix == prefix && r.Exact == exact {
				return true
			}
		}
		return false
	}
	// Legacy v1 snapshots stored {Method: GET, Prefix: "/api/workspaces/"} without sub-resource wildcards.
	legacyWorkspaceAll := hasRule("/api/workspaces/", false)

	if clean == "/api/members" {
		return hasRule("/api/members", true)
	}
	if strings.HasPrefix(clean, "/api/workspaces/") {
		rest := strings.TrimPrefix(clean, "/api/workspaces/")
		parts := strings.Split(rest, "/")
		if len(parts) < 2 {
			return false
		}
		switch parts[1] {
		case "members":
			return len(parts) == 2 && (legacyWorkspaceAll || hasRule("/api/workspaces/*/members", false))
		case "assets":
			if !legacyWorkspaceAll && !hasRule("/api/workspaces/*/assets", false) {
				return false
			}
			// Always forbid signed-content download bypass, dataset-export, training approval/evaluation reads,
			// and human-only workflow aggregation / collaboration-issue creation endpoints.
			for _, seg := range parts[2:] {
				if seg == "training-approval" || seg == "evaluations" || seg == "signed-content" || seg == "dataset-export" || seg == "workflow" || seg == "collaboration-issues" {
					return false
				}
			}
			return true
		case "annotation-tasks":
			return legacyWorkspaceAll || hasRule("/api/workspaces/*/annotation-tasks", false)
		case "training":
			return hasRule("/api/workspaces/*/training", false)
		}
		return false
	}
	return false
}
