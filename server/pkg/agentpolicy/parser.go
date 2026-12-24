package agentpolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	MaxPolicySourceBytes = 64 * 1024
	MaxTaskToolCalls     = 256
	maxASTDepth          = 16
	maxASTNodes          = 2048
)

// ValidationError locates a schema or security invariant violation in user YAML/JSON.
type ValidationError struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// CompileOptions tunes compile behavior (e.g. compiling embedded builtin templates).
type CompileOptions struct {
	AllowBuiltinID bool
}

// CompileResult holds either a validated, canonically compiled Policy or structured AST errors.
type CompileResult struct {
	Policy        Policy            `json:"policy,omitempty"`
	CanonicalJSON []byte            `json:"-"`
	ContentSHA256 string            `json:"content_sha256,omitempty"`
	SourceFormat  string            `json:"source_format,omitempty"`
	Errors        []ValidationError `json:"errors,omitempty"`
}

// Valid reports whether compilation succeeded with zero errors.
func (r CompileResult) Valid() bool {
	return len(r.Errors) == 0
}

var (
	domainPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	toolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)

	strictBuiltinToolCatalog = map[string]struct{}{
		"read_attachment":                      {},
		"inspect_zip_attachment":               {},
		"list_workspace_members":               {},
		"asset_search":                         {},
		"asset_get":                            {},
		"asset_list_versions":                  {},
		"asset_get_lineage":                    {},
		"multica_read_attachment":              {},
		"multica_inspect_zip_attachment":       {},
		"multica_list_members":                 {},
		"multica_search_assets":                {},
		"multica_get_asset":                    {},
		"multica_list_asset_versions":          {},
		"annotation_get_spec":                  {},
		"annotation_list_tasks":                {},
		"annotation_get_task":                  {},
		"annotation_read_image":                {},
		"annotation_propose_asset_import":      {},
		"annotation_propose_task":              {},
		"annotation_save_ai_draft":             {},
		"annotation_find_matching_models":      {},
		"annotation_propose_model_preannotate": {},
		"data_list_local_entries":              {},
		"data_probe_video":                     {},
		"data_analyze_dataset":                 {},
		"data_preview_merge":                   {},
		"data_propose_merge":                   {},
		"data_propose_augment":                 {},
		"data_propose_extract_frames":          {},
		"data_propose_clean":                   {},
		"data_list_jobs":                       {},
		"data_get_job":                         {},
	}

	validAssetKinds    = map[string]struct{}{"dataset": {}, "model": {}}
	validGeometryTypes = map[string]struct{}{"bbox": {}, "polygon": {}, "mask": {}}

	// reservedBuiltinPolicyIDs prevents custom policies from shadowing built-in templates.
	reservedBuiltinPolicyIDs = map[string]struct{}{
		PolicyDataAnnotationV1: {},
		PolicyModelTrainingV1:  {},
	}
)

// StrictBuiltinTools returns the sorted list of built-in tools permitted in strict_allowlist policies.
func StrictBuiltinTools() []string {
	out := make([]string, 0, len(strictBuiltinToolCatalog))
	for name := range strictBuiltinToolCatalog {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// IsReservedBuiltinID reports whether a policy_id is reserved for embedded built-in policies.
func IsReservedBuiltinID(id string) bool {
	_, ok := reservedBuiltinPolicyIDs[id]
	return ok
}

// NormalizeSourceFormat normalizes or auto-detects "yaml" vs "json".
func NormalizeSourceFormat(raw string, declared string) string {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") {
		return "json"
	}
	return "yaml"
}

// CompileSource parses, strictly validates, and compiles a Schema v2 YAML/JSON capability policy.
func CompileSource(raw string, format string, opts CompileOptions) CompileResult {
	res := CompileResult{
		SourceFormat: NormalizeSourceFormat(raw, format),
	}
	if len(raw) == 0 || strings.TrimSpace(raw) == "" {
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: 1, Column: 1, Code: "empty_source", Message: "policy document must not be empty",
		})
		return res
	}
	if len(raw) > MaxPolicySourceBytes {
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: 1, Column: 1, Code: "source_too_large",
			Message: fmt.Sprintf("policy document exceeds maximum size of %d bytes", MaxPolicySourceBytes),
		})
		return res
	}

	// If explicitly JSON, verify strict JSON syntax first so YAML-only constructs aren't accepted as JSON.
	if res.SourceFormat == "json" {
		if !json.Valid([]byte(raw)) {
			res.Errors = append(res.Errors, ValidationError{
				Path: "", Line: 1, Column: 1, Code: "invalid_json", Message: "source_format is json but document is not valid JSON",
			})
			return res
		}
	}

	dec := yaml.NewDecoder(bytes.NewBufferString(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		res.Errors = append(res.Errors, parseYAMLError(err))
		return res
	}
	// Reject multi-document streams.
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		line, col := 1, 1
		if extra.Line > 0 {
			line, col = extra.Line, extra.Column
		}
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: line, Column: col, Code: "multiple_documents",
			Message: "policy file must contain a single YAML/JSON document",
		})
		return res
	}

	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: 1, Column: 1, Code: "invalid_root", Message: "policy document must be a YAML/JSON mapping object",
		})
		return res
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: root.Line, Column: root.Column, Code: "invalid_root",
			Message: "policy document root must be an object/mapping",
		})
		return res
	}

	v := &astValidator{opts: opts}
	nodeCount := 0
	v.checkSafety(root, "", 0, &nodeCount)
	if len(v.errs) > 0 {
		res.Errors = v.errs
		return res
	}

	policy := v.validateRoot(root)
	if len(v.errs) > 0 {
		res.Errors = v.errs
		return res
	}

	canonicalPolicy := canonicalizePolicy(policy)
	canonicalBytes, err := json.Marshal(canonicalPolicy)
	if err != nil {
		res.Errors = append(res.Errors, ValidationError{
			Path: "", Line: 1, Column: 1, Code: "marshal_error", Message: err.Error(),
		})
		return res
	}
	sum := sha256.Sum256(canonicalBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	canonicalPolicy.ContentSHA256 = digest
	canonicalPolicy.SourceFormat = res.SourceFormat
	canonicalPolicy.RawSource = raw
	canonicalPolicy.Builtin = opts.AllowBuiltinID

	res.Policy = canonicalPolicy
	res.CanonicalJSON = canonicalBytes
	res.ContentSHA256 = digest
	return res
}

func parseYAMLError(err error) ValidationError {
	msg := err.Error()
	line := 1
	if idx := strings.Index(msg, "line "); idx >= 0 {
		rest := msg[idx+len("line "):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			if n, convErr := strconv.Atoi(rest[:end]); convErr == nil && n > 0 {
				line = n
			}
		}
	}
	return ValidationError{
		Path: "", Line: line, Column: 1, Code: "syntax_error", Message: msg,
	}
}

type astValidator struct {
	opts CompileOptions
	errs []ValidationError
}

func (v *astValidator) addErr(path string, node *yaml.Node, code, message string) {
	line, col := 1, 1
	if node != nil && node.Line > 0 {
		line = node.Line
		col = node.Column
	}
	v.errs = append(v.errs, ValidationError{
		Path:    path,
		Line:    line,
		Column:  col,
		Code:    code,
		Message: message,
	})
}

func (v *astValidator) checkSafety(node *yaml.Node, path string, depth int, count *int) {
	if node == nil {
		return
	}
	*count++
	if *count > maxASTNodes {
		v.addErr(path, node, "ast_limit_exceeded", fmt.Sprintf("policy exceeds maximum node count (%d)", maxASTNodes))
		return
	}
	if depth > maxASTDepth {
		v.addErr(path, node, "ast_limit_exceeded", fmt.Sprintf("policy exceeds maximum nesting depth (%d)", maxASTDepth))
		return
	}
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		v.addErr(path, node, "yaml_alias_forbidden", "YAML anchors and aliases are forbidden in capability policies")
		return
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]struct{}, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			val := node.Content[i+1]
			keyPath := joinPath(path, k.Value)
			if k.Kind != yaml.ScalarNode {
				v.addErr(keyPath, k, "invalid_key", "mapping keys must be scalar strings")
				continue
			}
			if _, dup := seen[k.Value]; dup {
				v.addErr(keyPath, k, "duplicate_key", fmt.Sprintf("duplicate key %q", k.Value))
			} else {
				seen[k.Value] = struct{}{}
			}
			v.checkSafety(val, keyPath, depth+1, count)
		}
		return
	}
	if node.Kind == yaml.SequenceNode {
		for idx, item := range node.Content {
			itemPath := fmt.Sprintf("%s[%d]", path, idx)
			v.checkSafety(item, itemPath, depth+1, count)
		}
	}
}

func joinPath(base, field string) string {
	if base == "" {
		return field
	}
	return base + "." + field
}

func mappingFields(node *yaml.Node) map[string][2]*yaml.Node {
	out := make(map[string][2]*yaml.Node, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		out[node.Content[i].Value] = [2]*yaml.Node{node.Content[i], node.Content[i+1]}
	}
	return out
}

func (v *astValidator) rejectUnknownFields(node *yaml.Node, basePath string, allowed map[string]struct{}) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i]
		if _, ok := allowed[k.Value]; !ok {
			v.addErr(joinPath(basePath, k.Value), k, "unknown_field", fmt.Sprintf("unknown field %q", k.Value))
		}
	}
}

func (v *astValidator) decodeString(node *yaml.Node, path string) (string, bool) {
	if node.Kind != yaml.ScalarNode || (node.Tag != "!!str" && node.Tag != "") {
		v.addErr(path, node, "invalid_type", "expected a string")
		return "", false
	}
	return strings.TrimSpace(node.Value), true
}

func (v *astValidator) decodeInt(node *yaml.Node, path string) (int, bool) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		v.addErr(path, node, "invalid_type", "expected an integer")
		return 0, false
	}
	n, err := strconv.Atoi(node.Value)
	if err != nil {
		v.addErr(path, node, "invalid_type", "expected an integer")
		return 0, false
	}
	return n, true
}

func (v *astValidator) decodeBool(node *yaml.Node, path string) (bool, bool) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		v.addErr(path, node, "invalid_type", "expected a boolean")
		return false, false
	}
	var b bool
	if err := node.Decode(&b); err != nil {
		v.addErr(path, node, "invalid_type", "expected a boolean")
		return false, false
	}
	return b, true
}

var rootAllowedFields = map[string]struct{}{
	"schema_version":        {},
	"policy_id":             {},
	"domain":                {},
	"mode":                  {},
	"title":                 {},
	"description":           {},
	"sandbox":               {},
	"scope":                 {},
	"allowed_builtin_tools": {},
	"allowed_custom_tools":  {},
	"state_guards":          {},
}

func (v *astValidator) validateRoot(root *yaml.Node) Policy {
	v.rejectUnknownFields(root, "", rootAllowedFields)
	fields := mappingFields(root)

	p := Policy{
		SchemaVersion: 2,
		Mode:          ModeStrictAllowlist,
		Scope: ScopeConstraints{
			WorkspaceBound: true,
			ProjectScope:   "all",
			AssetKinds:     []string{},
		},
		AllowedTools:        []string{},
		AllowedBuiltinTools: []ToolGrant{},
		AllowedCustomTools:  []CustomServerGrant{},
		StateGuards: StateGuards{
			ForbidAssetDirectWrite:    true,
			ForbidHumanMarkOverwrite:  true,
			ForbidReviewActions:       true,
			AllowedGeometryTypes:      []string{},
			RequireHumanConfirmations: []string{},
		},
	}

	// schema_version (required == 2)
	if pair, ok := fields["schema_version"]; !ok {
		v.addErr("schema_version", root, "missing_field", "schema_version is required and must be 2")
	} else if ver, ok := v.decodeInt(pair[1], "schema_version"); ok {
		if ver != 2 {
			v.addErr("schema_version", pair[1], "unsupported_schema_version", fmt.Sprintf("schema_version %d is unsupported; expected 2", ver))
		}
		p.SchemaVersion = ver
	}

	// policy_id
	if pair, ok := fields["policy_id"]; !ok {
		v.addErr("policy_id", root, "missing_field", "policy_id is required")
	} else if id, ok := v.decodeString(pair[1], "policy_id"); ok {
		if !policyIDPattern.MatchString(id) {
			v.addErr("policy_id", pair[1], "invalid_policy_id", "policy_id must match ^[a-z0-9][a-z0-9_-]{0,63}$")
		} else if !v.opts.AllowBuiltinID && IsReservedBuiltinID(id) {
			v.addErr("policy_id", pair[1], "reserved_policy_id", fmt.Sprintf("policy_id %q is reserved for a built-in policy", id))
		}
		p.PolicyID = id
	}

	// domain
	if pair, ok := fields["domain"]; !ok {
		v.addErr("domain", root, "missing_field", "domain is required")
	} else if dom, ok := v.decodeString(pair[1], "domain"); ok {
		if !domainPattern.MatchString(dom) {
			v.addErr("domain", pair[1], "invalid_domain", "domain must match ^[a-z0-9][a-z0-9_-]{0,63}$")
		}
		p.Domain = dom
	}

	// mode
	if pair, ok := fields["mode"]; !ok {
		v.addErr("mode", root, "missing_field", "mode is required and must be \"strict_allowlist\"")
	} else if mode, ok := v.decodeString(pair[1], "mode"); ok {
		if mode != ModeStrictAllowlist {
			v.addErr("mode", pair[1], "invalid_mode", "custom capability policies must set mode to \"strict_allowlist\"")
		}
		p.Mode = mode
	}

	// title
	if pair, ok := fields["title"]; !ok {
		v.addErr("title", root, "missing_field", "title is required")
	} else if title, ok := v.decodeString(pair[1], "title"); ok {
		if title == "" || len([]rune(title)) > 120 {
			v.addErr("title", pair[1], "invalid_title", "title must be between 1 and 120 characters")
		}
		p.Title = title
	}

	// description (optional)
	if pair, ok := fields["description"]; ok {
		if desc, ok := v.decodeString(pair[1], "description"); ok {
			if len([]rune(desc)) > 1000 {
				v.addErr("description", pair[1], "invalid_description", "description must be at most 1000 characters")
			}
			p.Description = desc
		}
	}

	// sandbox
	if pair, ok := fields["sandbox"]; ok {
		p.Sandbox = v.validateSandbox(pair[1])
	}

	// scope
	if pair, ok := fields["scope"]; ok {
		p.Scope = v.validateScope(pair[1])
	}

	// allowed_builtin_tools
	if pair, ok := fields["allowed_builtin_tools"]; ok {
		p.AllowedBuiltinTools = v.validateBuiltinTools(pair[1])
	}

	// allowed_custom_tools
	if pair, ok := fields["allowed_custom_tools"]; ok {
		p.AllowedCustomTools = v.validateCustomTools(pair[1])
	}

	if len(p.AllowedBuiltinTools) == 0 && len(p.AllowedCustomTools) == 0 {
		v.addErr("allowed_builtin_tools", root, "empty_tool_allowlist", "policy must allow at least one built-in or custom MCP tool")
	}

	// Populate legacy flat AllowedTools for backward compatibility.
	p.AllowedTools = make([]string, 0, len(p.AllowedBuiltinTools))
	for _, g := range p.AllowedBuiltinTools {
		p.AllowedTools = append(p.AllowedTools, g.Name)
	}

	allTools := allGrantedToolNames(p)

	// state_guards
	if pair, ok := fields["state_guards"]; ok {
		p.StateGuards = v.validateStateGuards(pair[1], allTools)
	} else {
		p.StateGuards = defaultStateGuardsForTools(allTools)
	}

	// Deterministically derive allowed_routes from all granted tools (built-in + custom MCP).
	p.AllowedRoutes = DeriveAllowedRoutes(allTools)
	return p
}

var sandboxAllowedFields = map[string]struct{}{
	"shell":                   {},
	"write_files":             {},
	"read_files":              {},
	"skills":                  {},
	"external_mcp":            {},
	"generic_multica_request": {},
}

func (v *astValidator) validateSandbox(node *yaml.Node) SandboxConstraints {
	if node.Kind != yaml.MappingNode {
		v.addErr("sandbox", node, "invalid_type", "sandbox must be an object")
		return SandboxConstraints{}
	}
	v.rejectUnknownFields(node, "sandbox", sandboxAllowedFields)
	fields := mappingFields(node)
	for _, key := range []string{"shell", "write_files", "read_files", "skills", "external_mcp", "generic_multica_request"} {
		pair, ok := fields[key]
		if !ok {
			continue
		}
		if b, ok := v.decodeBool(pair[1], "sandbox."+key); ok && b {
			v.addErr("sandbox."+key, pair[1], "sandbox_privilege_escalation",
				fmt.Sprintf("sandbox.%s cannot be true in strict_allowlist policies", key))
		}
	}
	return SandboxConstraints{}
}

var scopeAllowedFields = map[string]struct{}{
	"workspace_bound": {},
	"project_scope":   {},
	"asset_kinds":     {},
}

func (v *astValidator) validateScope(node *yaml.Node) ScopeConstraints {
	sc := ScopeConstraints{
		WorkspaceBound: true,
		ProjectScope:   "all",
		AssetKinds:     []string{},
	}
	if node.Kind != yaml.MappingNode {
		v.addErr("scope", node, "invalid_type", "scope must be an object")
		return sc
	}
	v.rejectUnknownFields(node, "scope", scopeAllowedFields)
	fields := mappingFields(node)

	if pair, ok := fields["workspace_bound"]; ok {
		if b, ok := v.decodeBool(pair[1], "scope.workspace_bound"); ok {
			if !b {
				v.addErr("scope.workspace_bound", pair[1], "workspace_bound_required", "scope.workspace_bound must be true")
			}
			sc.WorkspaceBound = b
		}
	}
	if pair, ok := fields["project_scope"]; ok {
		if ps, ok := v.decodeString(pair[1], "scope.project_scope"); ok {
			if ps != "all" && ps != "bound_project" {
				v.addErr("scope.project_scope", pair[1], "invalid_project_scope", "scope.project_scope must be \"all\" or \"bound_project\"")
			} else {
				sc.ProjectScope = ps
			}
		}
	}
	if pair, ok := fields["asset_kinds"]; ok {
		arr := pair[1]
		if arr.Kind != yaml.SequenceNode {
			v.addErr("scope.asset_kinds", arr, "invalid_type", "scope.asset_kinds must be a list")
		} else {
			seen := make(map[string]struct{}, len(arr.Content))
			for idx, item := range arr.Content {
				itemPath := fmt.Sprintf("scope.asset_kinds[%d]", idx)
				kind, ok := v.decodeString(item, itemPath)
				if !ok {
					continue
				}
				if _, valid := validAssetKinds[kind]; !valid {
					v.addErr(itemPath, item, "invalid_asset_kind", fmt.Sprintf("unsupported asset kind %q (allowed: dataset, model)", kind))
					continue
				}
				if _, dup := seen[kind]; dup {
					v.addErr(itemPath, item, "duplicate_entry", fmt.Sprintf("duplicate asset kind %q", kind))
					continue
				}
				seen[kind] = struct{}{}
				sc.AssetKinds = append(sc.AssetKinds, kind)
			}
		}
	}
	return sc
}

var toolGrantAllowedFields = map[string]struct{}{
	"name":      {},
	"max_calls": {},
}

func (v *astValidator) validateToolGrant(item *yaml.Node, path string) (ToolGrant, bool) {
	if item.Kind == yaml.ScalarNode {
		name, ok := v.decodeString(item, path)
		if !ok {
			return ToolGrant{}, false
		}
		return ToolGrant{Name: name}, true
	}
	if item.Kind != yaml.MappingNode {
		v.addErr(path, item, "invalid_type", "tool grant must be a string or an object with {name, max_calls?}")
		return ToolGrant{}, false
	}
	v.rejectUnknownFields(item, path, toolGrantAllowedFields)
	fields := mappingFields(item)
	var grant ToolGrant
	if pair, ok := fields["name"]; !ok {
		v.addErr(path+".name", item, "missing_field", "tool name is required")
		return ToolGrant{}, false
	} else if name, ok := v.decodeString(pair[1], path+".name"); ok {
		grant.Name = name
	} else {
		return ToolGrant{}, false
	}
	if pair, ok := fields["max_calls"]; ok {
		if n, ok := v.decodeInt(pair[1], path+".max_calls"); ok {
			if n < 1 || n > MaxTaskToolCalls {
				v.addErr(path+".max_calls", pair[1], "invalid_max_calls",
					fmt.Sprintf("max_calls must be between 1 and %d", MaxTaskToolCalls))
				return ToolGrant{}, false
			}
			grant.MaxCalls = n
		} else {
			return ToolGrant{}, false
		}
	}
	return grant, true
}

func (v *astValidator) validateBuiltinTools(node *yaml.Node) []ToolGrant {
	if node.Kind != yaml.SequenceNode {
		v.addErr("allowed_builtin_tools", node, "invalid_type", "allowed_builtin_tools must be a list")
		return nil
	}
	seen := make(map[string]struct{}, len(node.Content))
	out := make([]ToolGrant, 0, len(node.Content))
	for idx, item := range node.Content {
		itemPath := fmt.Sprintf("allowed_builtin_tools[%d]", idx)
		grant, ok := v.validateToolGrant(item, itemPath)
		if !ok {
			continue
		}
		if _, allowed := strictBuiltinToolCatalog[grant.Name]; !allowed {
			v.addErr(itemPath, item, "unknown_builtin_tool",
				fmt.Sprintf("builtin tool %q is not allowed in strict_allowlist policies", grant.Name))
			continue
		}
		if _, dup := seen[grant.Name]; dup {
			v.addErr(itemPath, item, "duplicate_entry", fmt.Sprintf("duplicate builtin tool %q", grant.Name))
			continue
		}
		seen[grant.Name] = struct{}{}
		out = append(out, grant)
	}
	return out
}

var customServerGrantAllowedFields = map[string]struct{}{
	"server": {},
	"tools":  {},
}

func (v *astValidator) validateCustomTools(node *yaml.Node) []CustomServerGrant {
	if node.Kind != yaml.SequenceNode {
		v.addErr("allowed_custom_tools", node, "invalid_type", "allowed_custom_tools must be a list")
		return nil
	}
	seenServers := make(map[string]struct{}, len(node.Content))
	out := make([]CustomServerGrant, 0, len(node.Content))
	for idx, item := range node.Content {
		itemPath := fmt.Sprintf("allowed_custom_tools[%d]", idx)
		if item.Kind != yaml.MappingNode {
			v.addErr(itemPath, item, "invalid_type", "custom MCP server grant must be an object with {server, tools}")
			continue
		}
		v.rejectUnknownFields(item, itemPath, customServerGrantAllowedFields)
		fields := mappingFields(item)
		var sg CustomServerGrant
		if pair, ok := fields["server"]; !ok {
			v.addErr(itemPath+".server", item, "missing_field", "server name is required")
			continue
		} else if srv, ok := v.decodeString(pair[1], itemPath+".server"); ok {
			if srv == "" || len(srv) > 128 {
				v.addErr(itemPath+".server", pair[1], "invalid_server_name", "server name must be between 1 and 128 characters")
				continue
			}
			if _, dup := seenServers[srv]; dup {
				v.addErr(itemPath+".server", pair[1], "duplicate_entry", fmt.Sprintf("duplicate custom MCP server %q", srv))
				continue
			}
			seenServers[srv] = struct{}{}
			sg.Server = srv
		} else {
			continue
		}

		toolsPair, ok := fields["tools"]
		if !ok {
			v.addErr(itemPath+".tools", item, "missing_field", "tools list is required for custom MCP server grant")
			continue
		}
		if toolsPair[1].Kind != yaml.SequenceNode {
			v.addErr(itemPath+".tools", toolsPair[1], "invalid_type", "tools must be a list")
			continue
		}
		if len(toolsPair[1].Content) == 0 {
			v.addErr(itemPath+".tools", toolsPair[1], "empty_custom_tools", "custom MCP server grant must list at least one tool")
			continue
		}
		seenTools := make(map[string]struct{}, len(toolsPair[1].Content))
		for tIdx, tItem := range toolsPair[1].Content {
			tPath := fmt.Sprintf("%s.tools[%d]", itemPath, tIdx)
			grant, ok := v.validateToolGrant(tItem, tPath)
			if !ok {
				continue
			}
			if !toolNamePattern.MatchString(grant.Name) {
				v.addErr(tPath, tItem, "invalid_tool_name", fmt.Sprintf("invalid custom tool name %q", grant.Name))
				continue
			}
			if _, dup := seenTools[grant.Name]; dup {
				v.addErr(tPath, tItem, "duplicate_entry", fmt.Sprintf("duplicate tool %q under server %q", grant.Name, sg.Server))
				continue
			}
			seenTools[grant.Name] = struct{}{}
			sg.Tools = append(sg.Tools, grant)
		}
		if len(sg.Tools) > 0 {
			out = append(out, sg)
		}
	}
	return out
}

var stateGuardsAllowedFields = map[string]struct{}{
	"forbid_asset_direct_write":   {},
	"forbid_human_mark_overwrite": {},
	"forbid_review_actions":       {},
	"allowed_geometry_types":      {},
	"require_human_confirmations": {},
}

func defaultStateGuardsForTools(builtinTools []string) StateGuards {
	sg := StateGuards{
		ForbidAssetDirectWrite:    true,
		ForbidHumanMarkOverwrite:  true,
		ForbidReviewActions:       true,
		AllowedGeometryTypes:      []string{},
		RequireHumanConfirmations: []string{},
	}
	if hasAnyAnnotationTool(builtinTools) {
		sg.AllowedGeometryTypes = []string{"bbox", "polygon", "mask"}
	}
	for _, req := range requiredConfirmationTools(builtinTools) {
		sg.RequireHumanConfirmations = append(sg.RequireHumanConfirmations, req)
	}
	return sg
}

func allGrantedToolNames(p Policy) []string {
	out := make([]string, 0, len(p.AllowedBuiltinTools)+len(p.AllowedCustomTools)*4)
	for _, g := range p.AllowedBuiltinTools {
		out = append(out, g.Name)
	}
	for _, sg := range p.AllowedCustomTools {
		for _, g := range sg.Tools {
			out = append(out, g.Name)
		}
	}
	return out
}

func hasAnyAssetOrAnnotationTool(tools []string) bool {
	for _, t := range tools {
		if strings.HasPrefix(t, "training_") || strings.HasPrefix(t, "annotation_") || strings.HasPrefix(t, "asset_") || strings.Contains(t, "_asset") {
			return true
		}
	}
	return false
}

func hasAnyAnnotationTool(builtinTools []string) bool {
	for _, t := range builtinTools {
		if strings.HasPrefix(t, "annotation_") {
			return true
		}
	}
	return false
}

func requiredConfirmationTools(builtinTools []string) []string {
	var out []string
	for _, candidate := range []string{"annotation_propose_asset_import", "annotation_propose_task", "training_propose_job", "training_propose_cancel"} {
		if slices.Contains(builtinTools, candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

func (v *astValidator) validateStateGuards(node *yaml.Node, builtinTools []string) StateGuards {
	sg := defaultStateGuardsForTools(builtinTools)
	if node.Kind != yaml.MappingNode {
		v.addErr("state_guards", node, "invalid_type", "state_guards must be an object")
		return sg
	}
	v.rejectUnknownFields(node, "state_guards", stateGuardsAllowedFields)
	fields := mappingFields(node)
	requireStrictGuards := hasAnyAssetOrAnnotationTool(builtinTools)

	checkGuard := func(field string, dst *bool) {
		pair, ok := fields[field]
		if !ok {
			return
		}
		if b, ok := v.decodeBool(pair[1], "state_guards."+field); ok {
			if requireStrictGuards && !b {
				v.addErr("state_guards."+field, pair[1], "state_guard_weakened",
					fmt.Sprintf("state_guards.%s must be true when asset or annotation tools are enabled", field))
			}
			*dst = b
		}
	}
	checkGuard("forbid_asset_direct_write", &sg.ForbidAssetDirectWrite)
	checkGuard("forbid_human_mark_overwrite", &sg.ForbidHumanMarkOverwrite)
	checkGuard("forbid_review_actions", &sg.ForbidReviewActions)

	if pair, ok := fields["allowed_geometry_types"]; ok {
		arr := pair[1]
		if arr.Kind != yaml.SequenceNode {
			v.addErr("state_guards.allowed_geometry_types", arr, "invalid_type", "allowed_geometry_types must be a list")
		} else {
			sg.AllowedGeometryTypes = make([]string, 0, len(arr.Content))
			seen := make(map[string]struct{}, len(arr.Content))
			for idx, item := range arr.Content {
				itemPath := fmt.Sprintf("state_guards.allowed_geometry_types[%d]", idx)
				geo, ok := v.decodeString(item, itemPath)
				if !ok {
					continue
				}
				if _, valid := validGeometryTypes[geo]; !valid {
					v.addErr(itemPath, item, "invalid_geometry_type",
						fmt.Sprintf("unsupported geometry type %q (allowed: bbox, polygon, mask)", geo))
					continue
				}
				if _, dup := seen[geo]; dup {
					v.addErr(itemPath, item, "duplicate_entry", fmt.Sprintf("duplicate geometry type %q", geo))
					continue
				}
				seen[geo] = struct{}{}
				sg.AllowedGeometryTypes = append(sg.AllowedGeometryTypes, geo)
			}
		}
	}

	if pair, ok := fields["require_human_confirmations"]; ok {
		arr := pair[1]
		if arr.Kind != yaml.SequenceNode {
			v.addErr("state_guards.require_human_confirmations", arr, "invalid_type", "require_human_confirmations must be a list")
		} else {
			sg.RequireHumanConfirmations = make([]string, 0, len(arr.Content))
			seen := make(map[string]struct{}, len(arr.Content))
			for idx, item := range arr.Content {
				itemPath := fmt.Sprintf("state_guards.require_human_confirmations[%d]", idx)
				name, ok := v.decodeString(item, itemPath)
				if !ok {
					continue
				}
				if _, dup := seen[name]; dup {
					v.addErr(itemPath, item, "duplicate_entry", fmt.Sprintf("duplicate confirmation tool %q", name))
					continue
				}
				seen[name] = struct{}{}
				sg.RequireHumanConfirmations = append(sg.RequireHumanConfirmations, name)
			}
			for _, req := range requiredConfirmationTools(builtinTools) {
				if _, present := seen[req]; !present {
					v.addErr("state_guards.require_human_confirmations", arr, "confirmation_guard_required",
						fmt.Sprintf("tool %q must remain in state_guards.require_human_confirmations", req))
				}
			}
		}
	}

	return sg
}

// DeriveAllowedRoutes deterministically computes Layer-4 HTTP API read routes
// from all granted tools (universal + built-in + custom MCP). Users never author raw route patterns.
// Universal read-only platform tools (such as list_workspace_members) are always included.
func DeriveAllowedRoutes(tools []string) []RouteRule {
	routes := []RouteRule{
		{Method: http.MethodGet, Prefix: "/api/members", Exact: true},
		{Method: http.MethodGet, Prefix: "/api/workspaces/*/members"},
	}
	hasAssets := slices.Contains(tools, "asset_search") ||
		slices.Contains(tools, "asset_get") ||
		slices.Contains(tools, "asset_list_versions") ||
		slices.Contains(tools, "asset_get_lineage") ||
		slices.Contains(tools, "multica_search_assets") ||
		slices.Contains(tools, "multica_get_asset") ||
		slices.Contains(tools, "multica_list_asset_versions") ||
		slices.Contains(tools, "annotation_get_spec")
	hasAnnotationTasks := slices.Contains(tools, "annotation_list_tasks") ||
		slices.Contains(tools, "annotation_get_task") ||
		slices.Contains(tools, "annotation_read_image") ||
		slices.Contains(tools, "annotation_save_ai_draft") ||
		slices.Contains(tools, "annotation_propose_task")

	if hasAssets {
		routes = append(routes,
			RouteRule{Method: http.MethodGet, Prefix: "/api/workspaces/*/assets"},
		)
	}
	if hasAnnotationTasks {
		routes = append(routes,
			RouteRule{Method: http.MethodGet, Prefix: "/api/workspaces/*/annotation-tasks"},
		)
	}
	for _, tool := range tools {
		if strings.HasPrefix(tool, "training_") {
			routes = append(routes, RouteRule{Method: http.MethodGet, Prefix: "/api/workspaces/*/training"})
			break
		}
	}
	return routes
}

func canonicalizePolicy(p Policy) Policy {
	c := p.Clone()
	// Strip presentation/persistence metadata before canonical serialization.
	c.ContentSHA256 = ""
	c.RawSource = ""
	c.SourceFormat = ""
	c.Builtin = false

	slices.Sort(c.Scope.AssetKinds)
	slices.SortFunc(c.AllowedBuiltinTools, func(a, b ToolGrant) int {
		return strings.Compare(a.Name, b.Name)
	})
	c.AllowedTools = make([]string, 0, len(c.AllowedBuiltinTools))
	for _, g := range c.AllowedBuiltinTools {
		c.AllowedTools = append(c.AllowedTools, g.Name)
	}
	slices.SortFunc(c.AllowedCustomTools, func(a, b CustomServerGrant) int {
		return strings.Compare(a.Server, b.Server)
	})
	for i := range c.AllowedCustomTools {
		slices.SortFunc(c.AllowedCustomTools[i].Tools, func(a, b ToolGrant) int {
			return strings.Compare(a.Name, b.Name)
		})
	}
	slices.Sort(c.StateGuards.AllowedGeometryTypes)
	slices.Sort(c.StateGuards.RequireHumanConfirmations)
	c.AllowedRoutes = DeriveAllowedRoutes(allGrantedToolNames(c))
	return c
}
