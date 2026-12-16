// @vitest-environment jsdom

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";
import { CapabilityPoliciesTab } from "./capability-policies-tab";

const mockApi = vi.hoisted(() => ({
  listWorkspaceCapabilityPolicies: vi.fn(),
  validateWorkspaceCapabilityPolicy: vi.fn(),
  createWorkspaceCapabilityPolicy: vi.fn(),
  deprecateWorkspaceCapabilityPolicy: vi.fn(),
  listWorkspaceCapabilityAudit: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: mockApi }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: "owner", isLoading: false }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

function renderTab() {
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
  return render(<CapabilityPoliciesTab />, { wrapper: Wrapper });
}

describe("CapabilityPoliciesTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockApi.listWorkspaceCapabilityPolicies.mockResolvedValue({
      builtins: [
        {
          schema_version: 2,
          policy_id: "data-annotation-v1",
          domain: "data_annotation",
          mode: "strict_allowlist",
          title: "Data & Annotation",
          description: "Strict built-in policy",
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
            allowed_geometry_types: ["bbox", "polygon", "mask"],
            require_human_confirmations: [],
          },
          content_sha256: "sha256:11112222333344445555",
          builtin: true,
          source_format: "yaml",
          raw_source: "schema_version: 2\npolicy_id: data-annotation-v1\n",
        },
      ],
      custom_policies: [
        {
          policy_id: "defect-v1",
          title: "Defect Policy",
          description: "Custom defect policy",
          domain: "data_annotation",
          latest_version: 1,
          active_version_id: "ver-1",
          versions: [
            {
              id: "ver-1",
              policy_id: "defect-v1",
              version_num: 1,
              schema_version: 2,
              title: "Defect Policy",
              description: "Custom defect policy",
              source_format: "yaml",
              raw_source: "schema_version: 2\npolicy_id: defect-v1\n",
              compiled_policy: {
                schema_version: 2,
                policy_id: "defect-v1",
                domain: "data_annotation",
                mode: "strict_allowlist",
                title: "Defect Policy",
                description: "Custom defect policy",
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
                allowed_custom_tools: [
                  { server: "defect-api", tools: [{ name: "detect", max_calls: 10 }] },
                ],
                state_guards: {
                  forbid_asset_direct_write: true,
                  forbid_human_mark_overwrite: true,
                  forbid_review_actions: true,
                  allowed_geometry_types: ["bbox"],
                  require_human_confirmations: [],
                },
              },
              content_sha256: "sha256:aaaabbbbccccdddd",
              status: "active",
              created_by: "user-1",
              created_at: "2026-12-16T00:00:00Z",
            },
          ],
        },
      ],
      strict_builtin_tools: ["annotation_read_image"],
    });
    mockApi.listWorkspaceCapabilityAudit.mockResolvedValue([
      {
        id: "aud-1",
        task_id: "task-1",
        agent_id: "agent-1",
        policy_id: "data-annotation-v1",
        policy_digest: "sha256:1111",
        server_name: "multica-builtin",
        tool_name: "annotation_read_image",
        schema_digest: "sha256:2222",
        arguments_sha256: "sha256:3333",
        arguments_preview: '{"item_id":"item-1"}',
        status: "allowed",
        error_code: "",
        duration_ms: 14,
        created_at: "2026-12-16T00:00:00Z",
      },
    ]);
  });

  it("renders built-in and custom policies, validates with line/column errors, and switches to audit log", async () => {
    const user = userEvent.setup();
    mockApi.validateWorkspaceCapabilityPolicy.mockResolvedValue({
      valid: false,
      source_format: "yaml",
      content_sha256: "",
      policy: null,
      errors: [
        {
          path: "sandbox.shell",
          line: 9,
          column: 10,
          code: "forbidden_capability",
          message: "sandbox.shell must be false",
        },
      ],
    });

    renderTab();

    expect(await screen.findByText("data-annotation-v1")).toBeTruthy();
    expect(screen.getByText("defect-v1")).toBeTruthy();
    expect(screen.getByText("defect-api/detect ≤10")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Validate" }));
    expect(await screen.findByText(/L9:C10/)).toBeTruthy();
    expect(screen.getByText(/sandbox\.shell must be false/)).toBeTruthy();

    await user.click(screen.getByRole("tab", { name: /Broker Audit Log/i }));
    await waitFor(() => {
      expect(mockApi.listWorkspaceCapabilityAudit).toHaveBeenCalled();
    });
    expect(await screen.findByText("annotation_read_image")).toBeTruthy();
    expect(screen.getByText("14ms")).toBeTruthy();
  });
});
