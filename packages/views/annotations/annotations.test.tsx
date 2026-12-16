import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { AnnotationsPage } from "./annotations-page";
import { AnnotationWorkbench } from "./annotation-workbench";

const mocks = vi.hoisted(() => ({
  listAnnotationTasks: vi.fn(),
  confirmAnnotationTask: vi.fn(),
  cancelAnnotationTask: vi.fn(),
  getAnnotationTask: vi.fn(),
  listAnnotationTaskItems: vi.fn(),
  saveAnnotationTaskItem: vi.fn(),
  mintAssetDownload: vi.fn(),
  listMembers: vi.fn(),
  push: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listAnnotationTasks: mocks.listAnnotationTasks,
    confirmAnnotationTask: mocks.confirmAnnotationTask,
    cancelAnnotationTask: mocks.cancelAnnotationTask,
    getAnnotationTask: mocks.getAnnotationTask,
    listAnnotationTaskItems: mocks.listAnnotationTaskItems,
    saveAnnotationTaskItem: mocks.saveAnnotationTaskItem,
    mintAssetDownload: mocks.mintAssetDownload,
    listMembers: mocks.listMembers,
  },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) => sel({ user: { id: "u-1" } }),
}));

vi.mock("@multica/core/paths", async (orig) => {
  const actual = await orig<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

const nav: NavigationAdapter = {
  pathname: "/acme/annotations",
  searchParams: new URLSearchParams(),
  hash: "",
  push: mocks.push,
  replace: vi.fn(),
  back: vi.fn(),
  openInNewTab: vi.fn(),
  getShareableUrl: (p) => p,
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>
        <AnnotationsPage />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

describe("AnnotationsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.listMembers.mockResolvedValue([
      { id: "m1", user_id: "u-1", name: "Alice", email: "a@test", role: "owner", workspace_id: "ws-1", created_at: "" },
    ]);
    mocks.listAnnotationTasks.mockResolvedValue([
      {
        id: "task-1",
        workspace_id: "ws-1",
        project_id: "",
        chat_session_id: "",
        asset_id: "asset-1",
        asset_name: "135-industrial-parts",
        version_id: "ver-1",
        version_label: "v1",
        spec_id: "spec-1",
        title: "工业部件 35 张缺陷标注",
        annotator_id: "u-1",
        reviewer_id: "u-1",
        status: "proposed",
        spec: {
          spec_version: "v1",
          instructions: "框选划痕与凹坑",
          geometry_types: ["bbox", "polygon", "mask"],
          labels: [{ id: "scratch", name: "划痕", color: "#ef4444", hotkey: "1" }],
          allow_empty: true,
        },
        total_items: 35,
        completed_items: 0,
        approved_items: 0,
        output_version_id: "",
        revision: 1,
        created_by: "agent-1",
        created_by_type: "agent",
        created_at: "",
        updated_at: "",
      },
    ]);
    mocks.confirmAnnotationTask.mockResolvedValue({ id: "task-1", status: "draft" });
  });

  it("lists agent-proposed annotation task and confirms into workbench", async () => {
    renderPage();
    expect(await screen.findByText("工业部件 35 张缺陷标注")).toBeInTheDocument();
    expect(screen.getByText("智能体提案")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /确认并进入标注/ }));
    await waitFor(() => {
      expect(mocks.confirmAnnotationTask).toHaveBeenCalledWith("task-1");
      expect(mocks.push).toHaveBeenCalledWith("/acme/annotations/task-1");
    });
  });

  it("auto-saves current image edits immediately when clicking next image", async () => {
    const task = {
      id: "task-1",
      workspace_id: "ws-1",
      project_id: "",
      chat_session_id: "",
      asset_id: "asset-1",
      version_id: "ver-1",
      version_label: "v1",
      spec_id: "spec-1",
      title: "露铜矩形框标注",
      annotator_id: "u-1",
      reviewer_id: "u-1",
      status: "draft",
      spec: {
        spec_version: "v1",
        instructions: "",
        geometry_types: ["bbox"],
        labels: [{ id: "copper", name: "露铜", color: "#ef4444", hotkey: "1" }],
        allow_empty: true,
      },
      total_items: 2,
      completed_items: 0,
      approved_items: 0,
      output_version_id: "",
      revision: 1,
      created_by: "u-1",
      created_by_type: "member",
      created_at: "",
      updated_at: "",
    };
    const item1 = {
      id: "item-1",
      task_id: "task-1",
      version_id: "ver-1",
      asset_file_id: "file-1",
      ordinal: 1,
      relative_path: "001.jpg",
      width: 512,
      height: 512,
      status: "unannotated",
      is_negative: false,
      marks: [],
      ai_draft: [],
      review_note: "",
      reviewed_by: "",
      reviewed_at: "",
      revision: 1,
      updated_at: "",
    };
    const item2 = { ...item1, id: "item-2", asset_file_id: "file-2", ordinal: 2, relative_path: "002.jpg" };
    mocks.getAnnotationTask.mockResolvedValue({ task, events: [] });
    mocks.listAnnotationTaskItems.mockResolvedValue([item1, item2]);
    mocks.mintAssetDownload.mockResolvedValue({ downloadPath: "/signed/img.jpg" });
    mocks.saveAnnotationTaskItem.mockResolvedValue({
      item: { ...item1, is_negative: true, status: "draft", revision: 2 },
      task: { ...task, completed_items: 1, revision: 2 },
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>
          <AnnotationWorkbench taskId="task-1" />
        </NavigationProvider>
      </QueryClientProvider>,
    );

    const negBtn = await screen.findByRole("button", { name: /标记为无缺陷负样本/ });
    fireEvent.click(negBtn);
    const nextBtn = screen.getByTitle("下一张 (→ / D)");
    fireEvent.click(nextBtn);

    await waitFor(() => {
      expect(mocks.saveAnnotationTaskItem).toHaveBeenCalledWith("task-1", "item-1", {
        revision: 1,
        is_negative: true,
        marks: [],
      });
    });
  });
});
