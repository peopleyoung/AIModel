// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../../locales/en/common.json";
import enSettings from "../../../locales/en/settings.json";
import { AgentCapabilityPolicyTab } from "./capability-policy-tab";

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

const mockApi = vi.hoisted(() => ({
  getAgentCapabilityPolicyWorkspace: vi.fn(),
  createAgentCapabilityPolicyVersion: vi.fn(),
  saveAgentCapabilityPolicy: vi.fn(),
  validateAgentCapabilityPolicy: vi.fn(),
  deprecateAgentCapabilityPolicyVersion: vi.fn(),
  listAgentCapabilityAudit: vi.fn(),
  listProjects: vi.fn(),
}));

vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      ...mockApi,
    },
  };
});

function renderTab(props?: { canEdit?: boolean; onNavigateToMcpConfig?: () => void }) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const onNavigateToMcpConfig = props?.onNavigateToMcpConfig ?? vi.fn();
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    </I18nProvider>
  );
  const view = render(
    <AgentCapabilityPolicyTab
      workspaceId="ws-1"
      agentId="agent-1"
      canEdit={props?.canEdit ?? true}
      onNavigateToMcpConfig={onNavigateToMcpConfig}
    />,
    { wrapper: Wrapper },
  );
  return { ...view, onNavigateToMcpConfig };
}

describe("AgentCapabilityPolicyTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockApi.listProjects.mockResolvedValue([]);
    mockApi.listAgentCapabilityAudit.mockResolvedValue([]);
  });

  it("renders universal tools, assigned MCP tools, and publishes visual strict policy", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace.mockResolvedValue({
      current: {
        policy_id: "agent-capability-policy",
        policy_version_id: "ver-1",
        policy_version_num: 1,
        mode: "strict_allowlist",
        project_id: "",
        policy: {
          schema_version: 2,
          policy_id: "agent-capability-policy",
          mode: "strict_allowlist",
          title: "数据标注策略",
          allowed_custom_tools: [
            {
              server: "data-annotation",
              tools: [{ name: "annotation_get_spec" }],
            },
          ],
        },
      },
      versions: [
        {
          id: "ver-1",
          agent_id: "agent-1",
          version_num: 1,
          schema_version: 2,
          title: "数据标注策略",
          source_format: "yaml",
          raw_source: "schema_version: 2\npolicy_id: agent-capability-policy\n",
          compiled: {
            schema_version: 2,
            policy_id: "agent-capability-policy",
            mode: "strict_allowlist",
          },
          content_sha256: "sha256:1234567890abcdef",
          status: "active",
        },
      ],
      universal_tools: [
        { name: "read_attachment", description: "读取聊天附件" },
        { name: "inspect_zip_attachment", description: "查看 ZIP 压缩包目录" },
      ],
      assigned_mcp_servers: [
        {
          id: "srv-1",
          name: "data-annotation",
          transport: "http",
          enabled: true,
          approved_tools: [
            { tool_name: "annotation_get_spec", description: "获取规范", risk: "read" },
            { tool_name: "annotation_read_image", description: "读取图像", risk: "read" },
          ],
        },
      ],
    });
    mockApi.createAgentCapabilityPolicyVersion.mockResolvedValue({
      version: {
        id: "ver-2",
        agent_id: "agent-1",
        version_num: 2,
        schema_version: 2,
        title: "数据标注策略",
        source_format: "yaml",
        raw_source: "schema_version: 2",
        compiled: { schema_version: 2, policy_id: "agent-capability-policy", mode: "strict_allowlist" },
        content_sha256: "sha256:abcdef",
        status: "active",
      },
      current: null,
    });

    const user = userEvent.setup();
    const { onNavigateToMcpConfig } = renderTab();

    expect(await screen.findByText("read_attachment")).toBeInTheDocument();
    expect(screen.getByText("data-annotation")).toBeInTheDocument();
    expect(screen.getByText("annotation_get_spec")).toBeInTheDocument();
    expect(screen.getByText("annotation_read_image")).toBeInTheDocument();

    // Jump to Capabilities -> MCP button invokes callback
    const jumpBtns = screen.getAllByRole("button", { name: /Go to Capabilities → MCP/i });
    await user.click(jumpBtns[0]!);
    expect(onNavigateToMcpConfig).toHaveBeenCalledTimes(1);

    // Save visual strict policy
    await user.click(screen.getByRole("button", { name: /Publish & activate strict boundary/i }));
    await waitFor(() => {
      expect(mockApi.createAgentCapabilityPolicyVersion).toHaveBeenCalledWith(
        "agent-1",
        expect.objectContaining({
          activate: true,
          selected_servers: [
            {
              server_id: "srv-1",
              tools: [{ name: "annotation_get_spec" }],
            },
          ],
        }),
      );
    });
  });

  it("switches to source and audit sub-tabs and queries agent-scoped audit", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace.mockResolvedValue({
      current: {
        policy_id: "",
        policy_version_id: "",
        policy_version_num: 0,
        mode: "standard",
        project_id: "",
        policy: null,
      },
      versions: [],
      universal_tools: [{ name: "read_attachment", description: "读取聊天附件" }],
      assigned_mcp_servers: [],
    });
    mockApi.listAgentCapabilityAudit.mockResolvedValue([
      {
        id: "aud-1",
        task_id: "task-1",
        agent_id: "agent-1",
        policy_id: "agent-capability-policy",
        policy_version_num: 1,
        server_name: "data-annotation",
        tool_name: "annotation_get_spec",
        status: "allowed",
        error_code: "",
        arguments_preview: "{}",
        duration_ms: 12,
        created_at: "2026-12-17T00:00:00Z",
      },
    ]);

    const user = userEvent.setup();
    renderTab();

    expect(await screen.findByText("read_attachment")).toBeInTheDocument();

    const auditTab = screen.getByRole("tab", { name: /Invocation audit/i });
    await user.click(auditTab);

    expect(await screen.findByText("annotation_get_spec")).toBeInTheDocument();
    expect(mockApi.listAgentCapabilityAudit).toHaveBeenCalledWith(
      "agent-1",
      expect.objectContaining({ limit: 100 }),
    );
  });
});
