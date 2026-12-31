import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { openCreateIssueWithPreference } from "@multica/core/issues/stores/create-mode-store";
import { renderWithI18n } from "../test/i18n";
import { WorkbenchPage } from "./workbench-page";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: () => "user" }));
vi.mock("@multica/core/paths", async orig => {
  const real = await orig<typeof import("@multica/core/paths")>();
  return { ...real, useWorkspacePaths: () => real.paths.workspace("acme") };
});
vi.mock("@multica/core/api", () => ({ api: {
  getWorkbenchSummary: vi.fn(async () => ({
    my_open_issues: 2, open_issues: 12, annotation_active_tasks: 123,
    training_active_jobs: 3, training_proposed_jobs: 4, unread_inbox: 5,
  })),
  listAnnotationTasks: vi.fn(async () => []),
} }));
vi.mock("@multica/core/issues/stores/create-mode-store", () => ({ openCreateIssueWithPreference: vi.fn() }));
vi.mock("./app-sidebar", () => ({ useUnreadChatCount: () => 6 }));
vi.mock("../navigation", () => ({ AppLink: (props: React.ComponentProps<"a">) => <a {...props} /> }));

it("uses exact counts independently of the preview and links to filtered destinations", async () => {
  renderWithI18n(<QueryClientProvider client={new QueryClient()}><WorkbenchPage /></QueryClientProvider>);
  await screen.findByText("123");
  expect(api.getWorkbenchSummary).toHaveBeenCalledWith("ws");
  for (const [value, path] of Object.entries({
    2: "my-issues?open=1", 12: "issues?open=1", 123: "annotations?status=in_progress",
    3: "training?status=active", 4: "training?status=proposed", 5: "inbox?unread=1", 6: "chat",
  })) expect(screen.getByText(value).closest("a")).toHaveAttribute("href", "/acme/" + path);
  fireEvent.click(screen.getByRole("button"));
  expect(openCreateIssueWithPreference).toHaveBeenCalledOnce();
});
