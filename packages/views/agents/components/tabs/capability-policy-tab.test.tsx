// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiError } from "@multica/core/api";
import enCommon from "../../../locales/en/common.json";
import enSettings from "../../../locales/en/settings.json";
import { AgentCapabilityPolicyTab } from "./capability-policy-tab";

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };
const mockToast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("sonner", () => ({ toast: mockToast }));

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

vi.mock("@multica/core/annotations", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/annotations")>();
  return {
    ...actual,
    agentCapabilityPolicyWorkspaceOptions: (workspaceId: string, agentId: string) => ({
      queryKey: actual.annotationKeys.agentPolicyWorkspace(workspaceId, agentId),
      queryFn: () => mockApi.getAgentCapabilityPolicyWorkspace(agentId),
      enabled: Boolean(workspaceId && agentId),
    }),
    agentCapabilityAuditOptions: (
      workspaceId: string,
      agentId: string,
      filters?: { task_id?: string; status?: string; server_name?: string; tool_name?: string; limit?: number },
    ) => ({
      queryKey: actual.annotationKeys.agentCapabilityAudit(
        workspaceId,
        agentId,
        Object.fromEntries(
          Object.entries(filters ?? {})
            .filter(([, value]) => value !== undefined && value !== "")
            .map(([key, value]) => [key, String(value)]),
        ),
      ),
      queryFn: () => mockApi.listAgentCapabilityAudit(agentId, filters),
      enabled: Boolean(workspaceId && agentId),
    }),
  };
});

function renderTab(props?: { agentId?: string; canEdit?: boolean; onNavigateToMcpConfig?: () => void }) {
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
      agentId={props?.agentId ?? "agent-1"}
      canEdit={props?.canEdit ?? true}
      onNavigateToMcpConfig={onNavigateToMcpConfig}
    />,
    { wrapper: Wrapper },
  );
  return { ...view, onNavigateToMcpConfig };
}

describe("AgentCapabilityPolicyTab", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mockApi.listProjects.mockResolvedValue([]);
    mockApi.listAgentCapabilityAudit.mockResolvedValue([]);
  });

  it("resets source and validation state when switching to an agent without policy versions", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace
      .mockResolvedValueOnce({
        current: { mode: "standard", policy_version_id: "", policy: null },
        versions: [],
        universal_tools: [],
        assigned_mcp_servers: [],
      })
      .mockResolvedValueOnce({
        current: { mode: "standard", policy_version_id: "", policy: null },
        versions: [],
        universal_tools: [],
        assigned_mcp_servers: [],
      });
    mockApi.validateAgentCapabilityPolicy.mockResolvedValueOnce({
      valid: false,
      source_format: "json",
      content_sha256: "",
      policy: null,
      errors: [{ path: "policy_id", line: 1, column: 1, code: "invalid", message: "Previous policy error" }],
    });

    const user = userEvent.setup();
    const view = renderTab({ agentId: "agent-1" });
    await user.click(await screen.findByRole("tab", { name: /Source/i }));
    const initialSource = screen.getByRole("textbox", { name: /Policy source/i });
    await waitFor(() => expect(mockApi.getAgentCapabilityPolicyWorkspace).toHaveBeenCalledWith("agent-1"));
    fireEvent.change(initialSource, { target: { value: '{"policy_id":"previous-agent-policy"}' } });
    await user.click(screen.getByRole("button", { name: /^Validate$/i }));
    await waitFor(() => expect(mockApi.validateAgentCapabilityPolicy).toHaveBeenCalledOnce());
    expect(await mockApi.validateAgentCapabilityPolicy.mock.results[0]?.value).toMatchObject({
      errors: [{ message: "Previous policy error" }],
    });
    expect(await screen.findByText(/Previous policy error/)).toBeInTheDocument();

    view.rerender(
      <AgentCapabilityPolicyTab
        workspaceId="ws-1"
        agentId="agent-2"
        canEdit
        onNavigateToMcpConfig={vi.fn()}
      />,
    );

    const source = await screen.findByRole("textbox", { name: /Policy source/i });
    await waitFor(() => expect(source).toHaveDisplayValue(/read_attachment/));
    expect(source).not.toHaveDisplayValue(/previous-agent-policy/);
    expect(screen.queryByText("Previous policy error")).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: /Policy format/i })).toHaveTextContent("YAML");
  });

  it("renders structured 422 policy errors returned by the publish API", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace.mockResolvedValue({
      current: { mode: "standard", policy: null },
      versions: [],
      universal_tools: [],
      assigned_mcp_servers: [],
    });
    mockApi.createAgentCapabilityPolicyVersion.mockRejectedValueOnce(
      new ApiError("Invalid policy", 422, "Unprocessable Entity", {
        errors: [{ path: "state_guards", line: 12, column: 3, code: "invalid", message: "Policy rejected by server" }],
      }),
    );

    const user = userEvent.setup();
    renderTab();
    await user.click(await screen.findByRole("tab", { name: /Source/i }));
    await user.click(screen.getByRole("button", { name: /Publish & activate new version/i }));

    await waitFor(() => expect(mockApi.createAgentCapabilityPolicyVersion).toHaveBeenCalledOnce());
    await waitFor(() => expect(mockToast.error).toHaveBeenCalledWith("Invalid policy"));
    expect(await screen.findByText(/Policy rejected by server/)).toBeInTheDocument();
  });

  it("handles malformed policy error bodies without rendering invalid validation details", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace.mockResolvedValue({
      current: { mode: "standard", policy: null },
      versions: [],
      universal_tools: [],
      assigned_mcp_servers: [],
    });
    mockApi.createAgentCapabilityPolicyVersion.mockRejectedValueOnce(
      new ApiError("Malformed policy response", 422, "Unprocessable Entity", {
        error: "unexpected payload",
      }),
    );

    const user = userEvent.setup();
    renderTab();
    await user.click(await screen.findByRole("tab", { name: /Source/i }));
    await user.click(screen.getByRole("button", { name: /Publish & activate new version/i }));

    await waitFor(() => expect(mockToast.error).toHaveBeenCalledWith("Malformed policy response"));
    expect(screen.queryByText(/validation error\(s\) found/i)).not.toBeInTheDocument();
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
              server: "annotation",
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
          name: "annotation",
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
    expect(screen.getByText("annotation")).toBeInTheDocument();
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

  it("publishes assets and training selections through the shared role-neutral flow", async () => {
    mockApi.getAgentCapabilityPolicyWorkspace.mockResolvedValue({
      current: {
        policy_id: "",
        policy_version_id: "",
        policy_version_num: 0,
        mode: "strict_allowlist",
        project_id: "",
        policy: null,
      },
      versions: [],
      universal_tools: [],
      assigned_mcp_servers: [
        {
          id: "assets-server",
          name: "assets",
          transport: "http",
          enabled: true,
          approved_tools: [{ tool_name: "asset_search", description: "Search assets", risk: "read" }],
        },
        {
          id: "training-server",
          name: "training",
          transport: "http",
          enabled: true,
          approved_tools: [{ tool_name: "training_list_jobs", description: "List jobs", risk: "read" }],
        },
      ],
    });
    mockApi.createAgentCapabilityPolicyVersion.mockResolvedValue({
      version: { version_num: 1 },
      current: null,
    });

    const user = userEvent.setup();
    renderTab();

    expect(await screen.findByText("asset_search")).toBeInTheDocument();
    expect(screen.getByText("training_list_jobs")).toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: /asset_search/i }));
    await user.click(screen.getByRole("checkbox", { name: /training_list_jobs/i }));
    await user.click(screen.getByRole("button", { name: /Publish & activate strict boundary/i }));

    await waitFor(() => {
      expect(mockApi.createAgentCapabilityPolicyVersion).toHaveBeenCalledWith(
        "agent-1",
        expect.objectContaining({
          activate: true,
          selected_servers: [
            { server_id: "assets-server", tools: [{ name: "asset_search" }] },
            { server_id: "training-server", tools: [{ name: "training_list_jobs" }] },
          ],
        }),
      );
    });

    await user.click(screen.getByRole("tab", { name: /Source/i }));
    const source = screen.getByRole("textbox", { name: /Policy source/i });
    expect(source).toHaveDisplayValue(/read_attachment/);
    expect(source).not.toHaveDisplayValue(/annotation_/);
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
        server_name: "annotation",
        tool_name: "annotation_get_spec",
        status: "allowed",
        error_code: "",
        arguments_preview: "source " + "a".repeat(64),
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
    expect(screen.getByText("source …")).toHaveAttribute("title", "source …");
    expect(mockApi.listAgentCapabilityAudit).toHaveBeenCalledWith(
      "agent-1",
      expect.objectContaining({ limit: 200 }),
    );
  });
});
