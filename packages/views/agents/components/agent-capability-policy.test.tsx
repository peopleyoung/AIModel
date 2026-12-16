// @vitest-environment jsdom

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";
import { AgentCapabilityPolicy } from "./agent-capability-policy";

const mockApi = vi.hoisted(() => ({
  listWorkspaceCapabilityPolicies: vi.fn(),
  getAgentCapabilityPolicy: vi.fn(),
  saveAgentCapabilityPolicy: vi.fn(),
  listProjects: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: mockApi }));

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

function renderPolicy(canEdit = true) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          {children}
        </I18nProvider>
      </QueryClientProvider>
    );
  }
  return render(
    <AgentCapabilityPolicy workspaceId="ws-1" agentId="agent-1" canEdit={canEdit} />,
    { wrapper: Wrapper },
  );
}

describe("AgentCapabilityPolicy", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockApi.listProjects.mockResolvedValue([]);
    mockApi.listWorkspaceCapabilityPolicies.mockResolvedValue({
      builtins: [
        {
          schema_version: 2,
          policy_id: "data-annotation-v1",
          domain: "data_annotation",
          mode: "strict_allowlist",
          title: "Data & Annotation",
          description: "Strict built-in annotation policy",
          sandbox: {
            shell: false,
            write_files: false,
            read_files: false,
            skills: false,
            external_mcp: false,
            generic_multica_request: false,
          },
          scope: { workspace_bound: true, project_scope: "all", asset_kinds: ["dataset"] },
          allowed_tools: ["annotation_read_image"],
          allowed_builtin_tools: [{ name: "annotation_read_image", max_calls: 200 }],
          state_guards: {
            forbid_asset_direct_write: true,
            forbid_human_mark_overwrite: true,
            forbid_review_actions: true,
            allowed_geometry_types: ["bbox"],
            require_human_confirmations: [],
          },
          content_sha256: "sha256:builtin111",
          builtin: true,
        },
      ],
      custom_policies: [
        {
          policy_id: "defect-custom",
          title: "Defect Inspector",
          description: "With custom HTTP MCP tool",
          domain: "data_annotation",
          latest_version: 2,
          active_version_id: "ver-2",
          versions: [
            {
              id: "ver-2",
              policy_id: "defect-custom",
              version_num: 2,
              schema_version: 2,
              title: "Defect Inspector",
              description: "With custom HTTP MCP tool",
              source_format: "yaml",
              raw_source: "",
              compiled_policy: {
                schema_version: 2,
                policy_id: "defect-custom",
                domain: "data_annotation",
                mode: "strict_allowlist",
                title: "Defect Inspector",
                description: "With custom HTTP MCP tool",
                sandbox: {
                  shell: false,
                  write_files: false,
                  read_files: false,
                  skills: false,
                  external_mcp: false,
                  generic_multica_request: false,
                },
                scope: { workspace_bound: true, project_scope: "all", asset_kinds: [] },
                allowed_tools: ["annotation_read_image"],
                allowed_builtin_tools: [{ name: "annotation_read_image", max_calls: 50 }],
                allowed_custom_tools: [
                  { server: "defect-api", tools: [{ name: "detect_defects", max_calls: 15 }] },
                ],
                state_guards: {
                  forbid_asset_direct_write: true,
                  forbid_human_mark_overwrite: true,
                  forbid_review_actions: true,
                  allowed_geometry_types: ["bbox"],
                  require_human_confirmations: [],
                },
              },
              content_sha256: "sha256:custom222",
              status: "active",
              created_by: "user-1",
              created_at: "2026-12-16T00:00:00Z",
            },
          ],
        },
      ],
      strict_builtin_tools: ["annotation_read_image"],
    });
    mockApi.getAgentCapabilityPolicy.mockResolvedValue({
      policy_id: "",
      policy_version_id: "",
      policy_version_num: 0,
      policy_status: "",
      mode: "standard",
      project_id: "",
      config: {},
      revision: "",
      policy: null,
    });
    mockApi.saveAgentCapabilityPolicy.mockResolvedValue({
      policy_id: "defect-custom",
      policy_version_id: "ver-2",
      policy_version_num: 2,
      policy_status: "active",
      mode: "strict_allowlist",
      project_id: "",
      config: {},
      revision: "rev-1",
      policy: null,
    });
  });

  it("allows selecting a custom workspace policy version and saves policy_version_id", async () => {
    const user = userEvent.setup();
    renderPolicy(true);

    const select = await screen.findByLabelText("Policy mode");
    await waitFor(() => {
      expect(screen.getByRole("option", { name: /Defect Inspector/ })).toBeTruthy();
    });

    await user.selectOptions(select, "version:ver-2");
    expect(screen.getByText("defect-api/detect_defects ≤15")).toBeTruthy();
    expect(screen.getByText("annotation_read_image ≤50")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Save policy" }));
    await waitFor(() => {
      expect(mockApi.saveAgentCapabilityPolicy).toHaveBeenCalledWith("agent-1", {
        mode: "strict_allowlist",
        policy_id: "defect-custom",
        policy_version_id: "ver-2",
        project_id: "",
      });
    });
  });
});
