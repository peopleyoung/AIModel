// @vitest-environment jsdom

import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";
import { McpToolPinDialog } from "./mcp-tool-pin-dialog";

const mockApi = vi.hoisted(() => ({
  listWorkspaceMcpPinnedTools: vi.fn(),
  discoverWorkspaceMcpTools: vi.fn(),
  saveWorkspaceMcpPinnedTools: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: mockApi }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

function renderDialog(onOpenChange = vi.fn()) {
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
    <McpToolPinDialog
      wsId="ws-1"
      server={{
        id: "srv-1",
        workspace_id: "ws-1",
        name: "defect-api",
        transport: "http",
        created_at: "2026-12-16T00:00:00Z",
        updated_at: "2026-12-16T00:00:00Z",
      }}
      open
      onOpenChange={onOpenChange}
    />,
    { wrapper: Wrapper },
  );
}

describe("McpToolPinDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockApi.listWorkspaceMcpPinnedTools.mockResolvedValue([]);
    mockApi.discoverWorkspaceMcpTools.mockResolvedValue({
      server_id: "srv-1",
      server_name: "defect-api",
      protocol_version: "2025-03-26",
      tools: [
        {
          tool_name: "detect_defects",
          description: "Detect defects on industrial part",
          input_schema: { type: "object", required: ["image_id"] },
          schema_digest: "sha256:1122334455667788",
          status: "drifted",
          previously_approved: true,
          previous_schema_digest: "sha256:0000000000000000",
          risk: "compute",
        },
      ],
      removed_pins: [],
    });
    mockApi.saveWorkspaceMcpPinnedTools.mockResolvedValue([]);
  });

  it("discovers tools, forces re-approval on drifted schema, and saves pinned tools", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    renderDialog(onOpenChange);

    await user.click(await screen.findByRole("button", { name: "Discover live tools" }));
    expect(await screen.findByText("detect_defects")).toBeTruthy();
    expect(screen.getByText("Schema drifted")).toBeTruthy();

    const checkbox = screen.getByRole("checkbox") as HTMLInputElement;
    // Drifted tool must NOT be pre-approved even if previously_approved=true.
    expect(checkbox.checked).toBe(false);

    await user.click(checkbox);
    expect(checkbox.checked).toBe(true);

    await user.click(screen.getByRole("button", { name: "Save pinned tools" }));
    await waitFor(() => {
      expect(mockApi.saveWorkspaceMcpPinnedTools).toHaveBeenCalledWith("ws-1", "srv-1", [
        {
          tool_name: "detect_defects",
          description: "Detect defects on industrial part",
          input_schema: { type: "object", required: ["image_id"] },
          schema_digest: "sha256:1122334455667788",
          risk: "compute",
          approved: true,
        },
      ]);
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });
  });
});
