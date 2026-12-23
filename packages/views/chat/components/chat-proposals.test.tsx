// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { ChatProposals } from "./chat-proposals";

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ assetDetail: vi.fn(), annotationDetail: vi.fn() }),
}));
vi.mock("../../navigation", () => ({ useNavigation: () => ({ push: vi.fn() }) }));
vi.mock("../../training", () => ({ TrainingProposalCards: () => null }));

function renderWithClient(element: ReactNode, client = new QueryClient()) {
  return render(<QueryClientProvider client={client}>{element}</QueryClientProvider>);
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("ChatProposals", () => {
  it("does not query workspace-wide training jobs when no session or issue scope exists", async () => {
    const listTrainingJobs = vi.fn();
    setApiInstance({ listTrainingJobs } as unknown as ApiClient);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = renderWithClient(<ChatProposals workspaceId="workspace-1" />, client);

    expect(view.container.firstChild).toBeNull();
    await waitFor(() => {
      expect(client.getQueryCache().getAll().every((query) => query.state.fetchStatus === "idle")).toBe(true);
    });
    expect(listTrainingJobs).not.toHaveBeenCalled();
  });

  it("returns null when all scoped proposal lists are empty", async () => {
    const listTrainingJobs = vi.fn(async () => ({ items: [], next_cursor: "" }));
    setApiInstance({
      listAssetImportProposals: vi.fn(async () => []),
      listAnnotationTasks: vi.fn(async () => []),
      listDataProcessingJobs: vi.fn(async () => []),
      listTrainingJobs,
    } as unknown as ApiClient);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = renderWithClient(
      <ChatProposals workspaceId="workspace-1" sessionId="session-1" />,
      client,
    );

    await waitFor(() => expect(listTrainingJobs).toHaveBeenCalledWith("workspace-1", { chat_session_id: "session-1" }));
    await waitFor(() => expect(view.container.firstChild).toBeNull());
  });
});
