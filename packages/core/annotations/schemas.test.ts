// @vitest-environment node

import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  agentAssignedMcpServerSchema,
  agentCapabilityPolicySchema,
  agentCapabilityPolicyVersionSchema,
  agentCapabilityPolicyWorkspaceSchema,
  capabilityBrokerAuditItemSchema,
  capabilityPolicyTemplateSchema,
  capabilityPolicyValidateResultSchema,
  discoverWorkspaceMcpResultSchema,
  workspaceCapabilityPolicyListSchema,
} from "./schemas";
import type {
  AgentCapabilityPolicy,
  AgentCapabilityPolicyWorkspace,
  AgentCapabilityPolicyVersion,
  CapabilityBrokerAuditItem,
  CapabilityPolicyValidateResult,
  DiscoverWorkspaceMcpResult,
  WorkspaceCapabilityPolicyList,
} from "./types";

describe("PR3 capability policy & MCP broker schemas", () => {
  it("rejects non-array values for capability policy array fields", () => {
    expect(
      capabilityPolicyTemplateSchema.safeParse({
        policy_id: "invalid-geometry",
        state_guards: { allowed_geometry_types: 123 },
      }).success,
    ).toBe(false);
    expect(
      capabilityPolicyTemplateSchema.safeParse({
        policy_id: "invalid-custom-tools",
        allowed_custom_tools: {},
      }).success,
    ).toBe(false);
    expect(
      agentCapabilityPolicyWorkspaceSchema.safeParse({
        current: { mode: "standard" },
        versions: "bad",
      }).success,
    ).toBe(false);
  });

  it("normalizes null capability policy arrays from historical versions", () => {
    const compiled = {
      policy_id: "agent-capability-policy",
      scope: { asset_kinds: null },
      allowed_tools: null,
      allowed_builtin_tools: null,
      allowed_custom_tools: null,
      state_guards: {
        allowed_geometry_types: null,
        require_human_confirmations: null,
      },
    };
    const version = parseWithFallback<AgentCapabilityPolicyVersion>(
      {
        id: "version-6",
        version_num: 6,
        source_format: "yaml",
        compiled,
      },
      agentCapabilityPolicyVersionSchema,
      {
        id: "",
        workspace_id: "",
        agent_id: "",
        version_num: 1,
        schema_version: 2,
        title: "",
        description: "",
        source_format: "yaml",
        raw_source: "",
        content_sha256: "",
        status: "active",
        created_by: "",
        created_at: "",
        compiled: {
          schema_version: 2,
          policy_id: "",
          domain: "",
          mode: "standard",
          title: "",
          description: "",
          sandbox: {
            shell: false,
            write_files: false,
            read_files: false,
            skills: false,
            external_mcp: false,
            generic_multica_request: false,
          },
          scope: { workspace_bound: true, project_scope: "all", asset_kinds: [] },
          allowed_tools: [],
          state_guards: {
            forbid_asset_direct_write: true,
            forbid_human_mark_overwrite: true,
            forbid_review_actions: true,
            allowed_geometry_types: [],
            require_human_confirmations: [],
          },
        },
      },
      { endpoint: "/api/agents/a-1/capability-policies" },
    );
    expect(version.compiled.scope.asset_kinds).toEqual([]);
    expect(version.compiled.allowed_tools).toEqual([]);
    expect(version.compiled.allowed_builtin_tools).toEqual([]);
    expect(version.compiled.allowed_custom_tools).toEqual([]);
    expect(version.compiled.state_guards.allowed_geometry_types).toEqual([]);
    expect(version.compiled.state_guards.require_human_confirmations).toEqual([]);

    const workspace = parseWithFallback<AgentCapabilityPolicyWorkspace>(
      {
        current: { mode: "strict_allowlist", policy: compiled },
        versions: [
          {
            id: "version-6",
            version_num: 6,
            source_format: "yaml",
            compiled,
          },
        ],
        universal_tools: null,
        assigned_mcp_servers: null,
      },
      agentCapabilityPolicyWorkspaceSchema,
      {
        current: {
          policy_id: "",
          policy_version_id: "",
          policy_version_num: 0,
          policy_status: "",
          mode: "standard",
          project_id: "",
          config: {},
          revision: "",
          policy: null,
        },
        versions: [],
        universal_tools: [],
        assigned_mcp_servers: [],
      },
      { endpoint: "/api/agents/a-1/capability-policy-workspace" },
    );
    expect(workspace.versions[0]?.compiled.state_guards.allowed_geometry_types).toEqual([]);
    expect(workspace.versions[0]?.compiled.state_guards.require_human_confirmations).toEqual([]);
    expect(workspace.current.policy?.state_guards.allowed_geometry_types).toEqual([]);
    expect(workspace.current.policy?.state_guards.require_human_confirmations).toEqual([]);
    expect(workspace.universal_tools).toEqual([]);
    expect(workspace.assigned_mcp_servers).toEqual([]);

    const assignedServer = agentAssignedMcpServerSchema.parse({
      id: "assets-server",
      name: "assets",
      approved_tools: null,
    });
    expect(assignedServer.approved_tools).toEqual([]);

    const emptyWorkspace = parseWithFallback<AgentCapabilityPolicyWorkspace>(
      {
        current: { mode: "standard" },
        versions: null,
        universal_tools: null,
        assigned_mcp_servers: null,
      },
      agentCapabilityPolicyWorkspaceSchema,
      {
        current: {
          policy_id: "",
          policy_version_id: "",
          policy_version_num: 0,
          policy_status: "",
          mode: "standard",
          project_id: "",
          config: {},
          revision: "",
          policy: null,
        },
        versions: [],
        universal_tools: [],
        assigned_mcp_servers: [],
      },
      { endpoint: "/api/agents/a-1/capability-policy-workspace" },
    );
    expect(emptyWorkspace.versions).toEqual([]);
    expect(emptyWorkspace.universal_tools).toEqual([]);
    expect(emptyWorkspace.assigned_mcp_servers).toEqual([]);
  });

  it("parses workspaceCapabilityPolicyListSchema with built-in and custom policies", () => {
    const parsed = parseWithFallback<WorkspaceCapabilityPolicyList>(
      {
        builtins: [
          {
            schema_version: 2,
            policy_id: "data-annotation-v1",
            mode: "strict_allowlist",
            title: "Data & Annotation",
            allowed_tools: ["annotation_read_image"],
            allowed_builtin_tools: [{ name: "annotation_read_image", max_calls: 200 }],
            content_sha256: "sha256:abc123",
            builtin: true,
          },
        ],
        custom_policies: [
          {
            policy_id: "defect-v1",
            title: "Defect Policy",
            latest_version: 2,
            active_version_id: "ver-2",
            versions: [
              {
                id: "ver-2",
                policy_id: "defect-v1",
                version_num: 2,
                schema_version: 2,
                title: "Defect Policy",
                source_format: "yaml",
                raw_source: "schema_version: 2",
                compiled_policy: {
                  schema_version: 2,
                  policy_id: "defect-v1",
                  mode: "strict_allowlist",
                  allowed_custom_tools: [
                    { server: "defect-api", tools: [{ name: "detect", max_calls: 10 }] },
                  ],
                },
                content_sha256: "sha256:def456",
                status: "active",
              },
            ],
          },
        ],
        strict_builtin_tools: ["annotation_read_image"],
      },
      workspaceCapabilityPolicyListSchema,
      { builtins: [], custom_policies: [], strict_builtin_tools: [] },
      { endpoint: "/api/workspaces/ws/capability-policies" },
    );

    expect(parsed.builtins).toHaveLength(1);
    expect(parsed.builtins[0]?.allowed_builtin_tools?.[0]?.max_calls).toBe(200);
    expect(parsed.custom_policies[0]?.versions[0]?.compiled_policy.allowed_custom_tools?.[0]?.server).toBe("defect-api");
  });

  it("falls back safely on unknown enums and malformed payloads", () => {
    const audit = parseWithFallback<CapabilityBrokerAuditItem | null>(
      {
        id: "aud-1",
        task_id: "t-1",
        agent_id: "a-1",
        server_name: "multica-builtin",
        tool_name: "annotation_read_image",
        status: "future_unknown_status",
      },
      capabilityBrokerAuditItemSchema.nullable(),
      null,
      { endpoint: "/api/workspaces/ws/capability-audit" },
    );
    expect(audit?.status).toBe("upstream_error");

    const discovered = parseWithFallback<DiscoverWorkspaceMcpResult>(
      {
        server_id: "srv-1",
        tools: [{ tool_name: "detect", status: "unknown_state", risk: "super_dangerous" }],
      },
      discoverWorkspaceMcpResultSchema,
      { server_id: "", server_name: "", protocol_version: "", tools: [], removed_pins: [] },
      { endpoint: "/api/workspaces/ws/mcp-servers/srv-1/discover" },
    );
    expect(discovered.tools[0]?.status).toBe("new");
    expect(discovered.tools[0]?.risk).toBe("read");

    const validation = parseWithFallback<CapabilityPolicyValidateResult>(
      {
        valid: false,
        errors: [{ path: "sandbox.shell", line: 8, column: 10, code: "forbidden", message: "must be false" }],
      },
      capabilityPolicyValidateResultSchema,
      { valid: false, source_format: "yaml", content_sha256: "", policy: null, errors: [] },
      { endpoint: "/api/workspaces/ws/capability-policies/validate" },
    );
    expect(validation.errors[0]?.line).toBe(8);

    const agentPolicy = parseWithFallback<AgentCapabilityPolicy | null>(
      { policy_id: "defect-v1", policy_version_id: "ver-2", mode: "strict_allowlist" },
      agentCapabilityPolicySchema.nullable(),
      null,
      { endpoint: "/api/agents/a-1/capability-policy" },
    );
    expect(agentPolicy?.policy_version_id).toBe("ver-2");
    expect(agentPolicy?.mode).toBe("strict_allowlist");

    const wsPayload = parseWithFallback<AgentCapabilityPolicyWorkspace>(
      {
        current: { policy_id: "agent-capability-policy", policy_version_id: "ver-1", policy_version_num: 1, mode: "strict_allowlist" },
        versions: [
          {
            id: "ver-1",
            agent_id: "a-1",
            version_num: 1,
            schema_version: 2,
            title: "标注工程师策略",
            source_format: "yaml",
            raw_source: "schema_version: 2",
            compiled: { schema_version: 2, policy_id: "agent-capability-policy", mode: "strict_allowlist" },
            content_sha256: "sha256:1234",
            status: "unknown_status",
          },
        ],
        universal_tools: [{ name: "read_attachment", description: "读取聊天附件" }],
        assigned_mcp_servers: [
          {
            id: "srv-1",
            name: "annotation",
            transport: "http",
            enabled: true,
            approved_tools: [{ tool_name: "annotation_get_spec", description: "获取规范", risk: "unknown_risk" }],
          },
        ],
      },
      agentCapabilityPolicyWorkspaceSchema,
      {
        current: {
          policy_id: "",
          policy_version_id: "",
          policy_version_num: 0,
          policy_status: "active",
          mode: "standard",
          project_id: "",
          config: {},
          revision: "",
          policy: null,
        },
        versions: [],
        universal_tools: [],
        assigned_mcp_servers: [],
      },
      { endpoint: "/api/agents/a-1/capability-policy-workspace" },
    );
    expect(wsPayload.versions[0]?.status).toBe("active");
    expect(wsPayload.universal_tools[0]?.name).toBe("read_attachment");
    expect(wsPayload.assigned_mcp_servers[0]?.approved_tools[0]?.risk).toBe("read");
  });
});
