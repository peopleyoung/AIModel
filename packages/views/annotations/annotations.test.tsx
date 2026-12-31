import { renderWithI18n } from "../test/i18n";
import type { ReactElement } from "react";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { AnnotationsPage } from "./annotations-page";
import { AnnotationWorkbench } from "./annotation-workbench";

const render = (ui: ReactElement) => renderWithI18n(ui, { locale: "zh-Hans" });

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

  it("pages through 27 tasks and sends supported filters before the server limit", async () => {
    mocks.listAnnotationTasks.mockResolvedValue(Array.from({ length: 27 }, (_, i) => ({
      id: String(i), title: "Plot " + i, status: "in_progress", annotator_id: "u-1",
      spec: { labels: [], geometry_types: [] }, total_items: 1, approved_items: 0, completed_items: 0,
    })));
    renderPage();
    await screen.findByText("Plot 0");
    expect(screen.getAllByText(/^Plot /)).toHaveLength(10);
    fireEvent.click(screen.getByRole("button", { name: "第 3 页" }));
    expect(screen.getAllByText(/^Plot /)).toHaveLength(7);
    expect(screen.getByText("Plot 26")).toBeVisible();
    fireEvent.change(screen.getByLabelText("每页条数"), { target: { value: "20" } });
    expect(screen.getAllByText(/^Plot /)).toHaveLength(20);
    fireEvent.click(screen.getByRole("button", { name: "待确认提案" }));
    await waitFor(() => expect(mocks.listAnnotationTasks).toHaveBeenLastCalledWith({ status: "proposed" }));
  });

  it("lists agent-proposed annotation task and confirms into workbench", async () => {
    renderPage();
    expect(await screen.findByText("工业部件 35 张缺陷标注")).toBeInTheDocument();
    expect(screen.getByText("智能体提案")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /确认并进入标注/ }));
    await waitFor(() => {
      expect(mocks.confirmAnnotationTask).toHaveBeenCalledWith("task-1");
      expect(mocks.push).toHaveBeenCalledWith("/acme/annotations/task-1?from=%2Facme%2Fannotations");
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

  it("promotes and drags an AI preannotation bbox directly on canvas into ai_modified, and resizes via corner handle with undo", async () => {
    const task = {
      id: "task-1",
      workspace_id: "ws-1",
      project_id: "",
      chat_session_id: "",
      asset_id: "asset-1",
      version_id: "ver-1",
      version_label: "v1",
      spec_id: "spec-1",
      title: "露铜预标注编辑",
      annotator_id: "u-1",
      reviewer_id: "u-1",
      status: "in_progress",
      spec: {
        spec_version: "v1",
        instructions: "",
        geometry_types: ["bbox"],
        labels: [
          { id: "copper", name: "露铜", color: "#ef4444", hotkey: "1" },
          { id: "stain", name: "脏污", color: "#3b82f6", hotkey: "2" },
        ],
        allow_empty: true,
      },
      total_items: 1,
      completed_items: 0,
      approved_items: 0,
      output_version_id: "",
      revision: 1,
      created_by: "u-1",
      created_by_type: "member",
      created_at: "",
      updated_at: "",
    };
    const item = {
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
      ai_draft: [
        {
          id: "ai_box_1",
          label_id: "copper",
          type: "bbox" as const,
          bbox: [100, 100, 80, 60] as [number, number, number, number],
          area: 4800,
          origin: "ai_draft" as const,
          score: 0.91,
        },
      ],
      review_note: "",
      reviewed_by: "",
      reviewed_at: "",
      revision: 1,
      updated_at: "",
    };
    mocks.getAnnotationTask.mockResolvedValue({ task, events: [] });
    mocks.listAnnotationTaskItems.mockResolvedValue([item]);
    mocks.mintAssetDownload.mockResolvedValue({ downloadPath: "/signed/img.jpg" });
    mocks.saveAnnotationTaskItem.mockImplementation(async (_tid, _iid, payload) => ({
      item: { ...item, marks: payload.marks, status: "draft", revision: payload.revision + 1 },
      task: { ...task, completed_items: 1, revision: 2 },
    }));

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>
          <AnnotationWorkbench taskId="task-1" />
        </NavigationProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText(/AI 预标注建议 \(1\/1\)/)).toBeInTheDocument();
    const canvas = container.querySelector("canvas");
    expect(canvas).toBeTruthy();

    // Image with pending AI drafts opens directly in select mode: drag inside [100,100,80,60] by (+20, +10)
    fireEvent.pointerDown(canvas!, { clientX: 120, clientY: 120, button: 0, pointerId: 1 });
    fireEvent.pointerMove(canvas!, { clientX: 140, clientY: 130, pointerId: 1 });
    fireEvent.pointerUp(canvas!, { clientX: 140, clientY: 130, pointerId: 1 });

    // Draft is now promoted and modified; pending count drops to 0
    expect(screen.getByText(/AI 预标注建议 \(0\/1\)/)).toBeInTheDocument();
    expect(screen.getByText("AI已改")).toBeInTheDocument();

    // Drag the bottom-right ("se") corner handle at (120+80=200, 110+60=170) to (240, 200)
    fireEvent.pointerDown(canvas!, { clientX: 200, clientY: 170, button: 0, pointerId: 2 });
    fireEvent.pointerMove(canvas!, { clientX: 240, clientY: 200, pointerId: 2 });
    fireEvent.pointerUp(canvas!, { clientX: 240, clientY: 200, pointerId: 2 });

    // Click save immediately and assert persisted coordinates & origin
    fireEvent.click(screen.getByRole("button", { name: /立即保存/ }));
    await waitFor(() => {
      expect(mocks.saveAnnotationTaskItem).toHaveBeenCalledWith("task-1", "item-1", {
        revision: 1,
        is_negative: false,
        marks: [
          expect.objectContaining({
            id: "ai_box_1",
            label_id: "copper",
            bbox: [120, 110, 120, 90],
            origin: "ai_modified",
          }),
        ],
      });
    });

    // Undo reverts the resize back to [120, 110, 80, 60] in a single step
    fireEvent.keyDown(window, { key: "z", ctrlKey: true });
    fireEvent.click(screen.getByRole("button", { name: /立即保存/ }));
    await waitFor(() => {
      expect(mocks.saveAnnotationTaskItem).toHaveBeenLastCalledWith("task-1", "item-1", {
        revision: 2,
        is_negative: false,
        marks: [
          expect.objectContaining({
            id: "ai_box_1",
            bbox: [120, 110, 80, 60],
            origin: "ai_modified",
          }),
        ],
      });
    });
  });

  it("supports per-draft accept/dismiss, idempotent accept-all, delete without ghost rebound, and label reclassification", async () => {
    const task = {
      id: "task-1",
      workspace_id: "ws-1",
      project_id: "",
      chat_session_id: "",
      asset_id: "asset-1",
      version_id: "ver-1",
      version_label: "v1",
      spec_id: "spec-1",
      title: "预标注逐条处理与改类",
      annotator_id: "u-1",
      reviewer_id: "u-1",
      status: "in_progress",
      spec: {
        spec_version: "v1",
        instructions: "",
        geometry_types: ["bbox"],
        labels: [
          { id: "copper", name: "露铜", color: "#ef4444", hotkey: "1" },
          { id: "stain", name: "脏污", color: "#3b82f6", hotkey: "2" },
        ],
        allow_empty: true,
      },
      total_items: 1,
      completed_items: 0,
      approved_items: 0,
      output_version_id: "",
      revision: 1,
      created_by: "u-1",
      created_by_type: "member",
      created_at: "",
      updated_at: "",
    };
    const item = {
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
      ai_draft: [
        {
          id: "ai_1",
          label_id: "copper",
          type: "bbox" as const,
          bbox: [20, 20, 40, 40] as [number, number, number, number],
          area: 1600,
          origin: "ai_draft" as const,
          score: 0.88,
        },
        {
          id: "ai_2",
          label_id: "stain",
          type: "bbox" as const,
          bbox: [200, 200, 50, 50] as [number, number, number, number],
          area: 2500,
          origin: "ai_draft" as const,
          score: 0.72,
        },
      ],
      review_note: "",
      reviewed_by: "",
      reviewed_at: "",
      revision: 1,
      updated_at: "",
    };
    mocks.getAnnotationTask.mockResolvedValue({ task, events: [] });
    mocks.listAnnotationTaskItems.mockResolvedValue([item]);
    mocks.mintAssetDownload.mockResolvedValue({ downloadPath: "/signed/img.jpg" });
    mocks.saveAnnotationTaskItem.mockImplementation(async (_tid, _iid, payload) => ({
      item: { ...item, marks: payload.marks, status: "draft", revision: payload.revision + 1 },
      task: { ...task, completed_items: 1, revision: 2 },
    }));

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>
          <AnnotationWorkbench taskId="task-1" />
        </NavigationProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText(/AI 预标注建议 \(2\/2\)/)).toBeInTheDocument();

    // Dismiss the second draft
    fireEvent.click(screen.getByRole("button", { name: "忽略预标注 脏污" }));
    expect(screen.getByText(/AI 预标注建议 \(1\/2\)/)).toBeInTheDocument();

    // Accept all pending (only ai_1 should be accepted, button becomes disabled)
    const acceptAllBtn = screen.getByRole("button", { name: /采纳全部待处理 \(1\)/ });
    fireEvent.click(acceptAllBtn);
    expect(screen.getByText(/当前图标注实例 \(1\)/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "已全部处理" })).toBeDisabled();

    // Reclassify ai_1 from copper -> stain via instance dropdown
    const labelSelect = screen.getByLabelText("修改标注 露铜 的标签");
    fireEvent.change(labelSelect, { target: { value: "stain" } });
    expect(screen.getByText("AI已改")).toBeInTheDocument();

    // Reclassify back to copper via hotkey "1" while selected in select mode
    fireEvent.click(screen.getByText("AI已改"));
    fireEvent.keyDown(window, { key: "1" });
    fireEvent.click(screen.getByRole("button", { name: /立即保存/ }));
    await waitFor(() => {
      expect(mocks.saveAnnotationTaskItem).toHaveBeenCalledWith("task-1", "item-1", {
        revision: 1,
        is_negative: false,
        marks: [
          expect.objectContaining({
            id: "ai_1",
            label_id: "copper",
            origin: "ai_modified",
          }),
        ],
      });
    });

    // Deleting ai_1 marks it dismissed instead of rebounding to pending (pending stays 0)
    fireEvent.click(screen.getByRole("button", { name: "删除标注 露铜" }));
    expect(screen.getByText(/当前图标注实例 \(0\)/)).toBeInTheDocument();
    expect(screen.getByText(/AI 预标注建议 \(0\/2\)/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /恢复已忽略 \(2\)/ })).toBeInTheDocument();

    // Restoring dismissed drafts brings both back to pending
    fireEvent.click(screen.getByRole("button", { name: /恢复已忽略 \(2\)/ }));
    expect(screen.getByText(/AI 预标注建议 \(2\/2\)/)).toBeInTheDocument();
  });
});
