// @vitest-environment node

import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  agentCapabilityPolicySchema,
  capabilityBrokerAuditItemSchema,
  capabilityPolicyValidateResultSchema,
  discoverWorkspaceMcpResultSchema,
  workspaceCapabilityPolicyListSchema,
} from "./schemas";
import type {
  AgentCapabilityPolicy,
  CapabilityBrokerAuditItem,
  CapabilityPolicyValidateResult,
  DiscoverWorkspaceMcpResult,
  WorkspaceCapabilityPolicyList,
} from "./types";

describe("PR3 capability policy & MCP broker schemas", () => {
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
  });
});
