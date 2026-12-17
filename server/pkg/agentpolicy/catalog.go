package agentpolicy

import (
	"bytes"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// PolicyAgentCustom is the default policy_id used when an agent's capability
	// boundary is composed visually from its assigned shared MCP servers.
	PolicyAgentCustom = "agent-capability-policy"
)

// UniversalPlatformTool describes a read-only platform tool automatically available
// to every agent (including strict_allowlist agents) without explicit declaration.
type UniversalPlatformTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SelectedCapabilityServer represents one assigned shared HTTP MCP server and the
// specific pinned, approved tools chosen for an agent in visual boundary mode.
type SelectedCapabilityServer struct {
	ServerID string      `json:"server_id"`
	Tools    []ToolGrant `json:"tools"`
}

var universalPlatformTools = []UniversalPlatformTool{
	{
		Name:        "read_attachment",
		Description: "读取当前任务授权的附件内容（包括图片像素与限长文本文件）。",
	},
	{
		Name:        "inspect_zip_attachment",
		Description: "只读检视当前任务授权的 ZIP 压缩包附件目录与图片清单。",
	},
	{
		Name:        "list_workspace_members",
		Description: "列出当前工作空间成员，用于选择任务负责人、标注员或审核员。",
	},
}

// issueScopedPlatformTools are automatically exposed ONLY when a task is executing
// against an assigned issue (task.IssueID != ""). Each tool is strictly pinned to
// task.IssueID on the daemon & server side so strict_allowlist agents can read the
// issue, read/reply to comments, and update the issue's workflow status without
// ever receiving cross-issue or generic API permissions.
var issueScopedPlatformTools = []UniversalPlatformTool{
	{
		Name:        "issue_get_current",
		Description: "读取当前工单的标题、正文、状态、优先级、项目、父工单与附件列表（作用域锁定在当前工单）。",
	},
	{
		Name:        "issue_list_comments",
		Description: "读取当前工单的评论线程列表（作用域锁定在当前工单）。",
	},
	{
		Name:        "issue_post_comment",
		Description: "向当前工单发布评论或回复触发评论（作用域锁定在当前工单）。",
	},
	{
		Name:        "issue_update_status",
		Description: "更新当前工单的流转状态（仅允许流转到 in_progress、blocked 或 in_review）。",
	},
}

// StrictAllowedIssueStatuses defines the workflow statuses a strict_allowlist agent
// is permitted to transition its currently assigned issue to. Final completion
// (`done`) remains human/coordinator owned.
var StrictAllowedIssueStatuses = []string{"in_progress", "blocked", "in_review"}

// IsStrictAllowedIssueStatus reports whether status is permitted for a strict agent.
func IsStrictAllowedIssueStatus(status string) bool {
	return slices.Contains(StrictAllowedIssueStatuses, strings.TrimSpace(status))
}

// UniversalPlatformTools returns the always-on read-only platform tools available
// to every agent without requiring declaration in a policy or MCP server.
func UniversalPlatformTools() []UniversalPlatformTool {
	return slices.Clone(universalPlatformTools)
}

// IssueScopedPlatformTools returns the current-issue collaboration tools automatically
// exposed for issue-bound runs.
func IssueScopedPlatformTools() []UniversalPlatformTool {
	return slices.Clone(issueScopedPlatformTools)
}

// IssueScopedPlatformToolNames returns the names of current-issue collaboration tools.
func IssueScopedPlatformToolNames() []string {
	out := make([]string, len(issueScopedPlatformTools))
	for i, t := range issueScopedPlatformTools {
		out[i] = t.Name
	}
	return out
}

// IsIssueScopedPlatformTool reports whether name is a current-issue collaboration tool.
func IsIssueScopedPlatformTool(name string) bool {
	for _, t := range issueScopedPlatformTools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// UniversalPlatformToolNames returns the names of always-on universal platform tools.
func UniversalPlatformToolNames() []string {
	out := make([]string, len(universalPlatformTools))
	for i, t := range universalPlatformTools {
		out[i] = t.Name
	}
	return out
}

// IsUniversalPlatformTool reports whether a tool is an always-on universal platform tool.
func IsUniversalPlatformTool(name string) bool {
	for _, t := range universalPlatformTools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// ComposeAgentPolicyYAML builds a canonical Schema v2 strict_allowlist YAML document
// from visually selected tools on an agent's assigned shared HTTP MCP servers.
// Universal read-only platform tools are automatically available without declaration.
func ComposeAgentPolicyYAML(policyID, title, description, projectID string, customGrants []CustomServerGrant) (string, error) {
	id := strings.TrimSpace(policyID)
	if id == "" {
		id = PolicyAgentCustom
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = "智能体能力边界策略"
	}
	projectScope := "all"
	if strings.TrimSpace(projectID) != "" {
		projectScope = "bound_project"
	}

	cleanCustom := make([]CustomServerGrant, 0, len(customGrants))
	allTools := make([]string, 0, 16)
	for _, cg := range customGrants {
		srv := strings.TrimSpace(cg.Server)
		if srv == "" || len(cg.Tools) == 0 {
			continue
		}
		seen := make(map[string]struct{}, len(cg.Tools))
		tools := make([]ToolGrant, 0, len(cg.Tools))
		for _, tg := range cg.Tools {
			name := strings.TrimSpace(tg.Name)
			if name == "" {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			tools = append(tools, ToolGrant{Name: name, MaxCalls: tg.MaxCalls})
			allTools = append(allTools, name)
		}
		if len(tools) == 0 {
			continue
		}
		slices.SortFunc(tools, func(a, b ToolGrant) int {
			return strings.Compare(a.Name, b.Name)
		})
		cleanCustom = append(cleanCustom, CustomServerGrant{Server: srv, Tools: tools})
	}
	slices.SortFunc(cleanCustom, func(a, b CustomServerGrant) int {
		return strings.Compare(a.Server, b.Server)
	})

	type yamlToolGrant struct {
		Name     string `yaml:"name"`
		MaxCalls int    `yaml:"max_calls,omitempty"`
	}
	type yamlCustomGrant struct {
		Server string          `yaml:"server"`
		Tools  []yamlToolGrant `yaml:"tools"`
	}
	yamlCustom := make([]yamlCustomGrant, 0, len(cleanCustom))
	for _, cg := range cleanCustom {
		ts := make([]yamlToolGrant, 0, len(cg.Tools))
		for _, tg := range cg.Tools {
			ts = append(ts, yamlToolGrant{Name: tg.Name, MaxCalls: tg.MaxCalls})
		}
		yamlCustom = append(yamlCustom, yamlCustomGrant{Server: cg.Server, Tools: ts})
	}

	guards := defaultStateGuardsForTools(allTools)
	doc := struct {
		SchemaVersion int               `yaml:"schema_version"`
		PolicyID      string            `yaml:"policy_id"`
		Domain        string            `yaml:"domain"`
		Mode          string            `yaml:"mode"`
		Title         string            `yaml:"title"`
		Description   string            `yaml:"description,omitempty"`
		Sandbox       map[string]bool   `yaml:"sandbox"`
		Scope         map[string]any    `yaml:"scope"`
		CustomTools   []yamlCustomGrant `yaml:"allowed_custom_tools"`
		StateGuards   map[string]any    `yaml:"state_guards"`
	}{
		SchemaVersion: 2,
		PolicyID:      id,
		Domain:        "agent_custom",
		Mode:          ModeStrictAllowlist,
		Title:         t,
		Description:   strings.TrimSpace(description),
		Sandbox: map[string]bool{
			"shell":                   false,
			"write_files":             false,
			"read_files":              false,
			"skills":                  false,
			"generic_multica_request": false,
		},
		Scope: map[string]any{
			"workspace_bound": true,
			"project_scope":   projectScope,
			"asset_kinds":     []string{"dataset", "model"},
		},
		CustomTools: yamlCustom,
		StateGuards: map[string]any{
			"forbid_asset_direct_write":   guards.ForbidAssetDirectWrite,
			"forbid_human_mark_overwrite": guards.ForbidHumanMarkOverwrite,
			"forbid_review_actions":       guards.ForbidReviewActions,
			"allowed_geometry_types":      guards.AllowedGeometryTypes,
			"require_human_confirmations": guards.RequireHumanConfirmations,
		},
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return buf.String(), nil
}
