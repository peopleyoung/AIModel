import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { NavigationProvider } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { TrainingActions } from "./dataset-actions";
import { ModelPreannotateDialog } from "./model-preannotate-dialog";

const setup = vi.hoisted(() => ({ role: "member", lineage: vi.fn(), models: vi.fn() }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: setup.role }) }));
vi.mock("@multica/core/paths", async orig => {
  const real = await orig<typeof import("@multica/core/paths")>();
  return { ...real, useWorkspacePaths: () => real.paths.workspace("lab") };
});
vi.mock("@multica/core/api", () => ({ api: {
  getAssetLineage: setup.lineage,
  getAsset: vi.fn(async (_ws, _asset, id) => ({ asset: {}, version: {
    id, publicationStatus: "published", verificationStatus: "verified", reviewStatus: "approved",
    metadata: { format: id === "target" ? "yolo" : "coco", taskType: "detection" },
  } })),
  deriveYOLOTrainingDataset: vi.fn(async () => ({ version_id: "target" })),
  listMatchingModelsForAnnotationTask: setup.models,
  createDataProcessingJob: vi.fn(async () => ({ id: "job" })),
  getDataProcessingJob: vi.fn(async () => ({ status: "queued" })),
} }));

function mount(ui = <TrainingActions assetId="dataset" versionId="source" />) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const nav = {
    pathname: "/lab/annotations", searchParams: new URLSearchParams("status=in_progress"), hash: "",
    push: vi.fn(), replace: vi.fn(), back: vi.fn(), getShareableUrl: (p: string) => p,
  };
  return renderWithI18n(<QueryClientProvider client={client}>
    <NavigationProvider value={nav}>{ui}</NavigationProvider>
  </QueryClientProvider>, { locale: "zh-Hans" });
}

beforeEach(() => {
  vi.clearAllMocks();
  setup.role = "member";
  setup.lineage.mockResolvedValue({ items: [], nextCursor: "" });
});

it("disables derivation for a member and explains the role requirement", async () => {
  mount();
  expect(await screen.findByText(/仅工作区所有者/)).toBeVisible();
  expect(screen.getByRole("button", { name: "派生 YOLO 数据集" })).toBeDisabled();
  expect(api.deriveYOLOTrainingDataset).not.toHaveBeenCalled();
});

it.each(["owner", "admin"])("waits for lineage and derives only on explicit %s action", async role => {
  setup.role = role;
  let resolve = () => {};
  setup.lineage.mockReturnValueOnce(new Promise(done => {
    resolve = () => done({ items: [], nextCursor: "" });
  }));
  mount();
  const derive = await screen.findByRole("button", { name: "派生 YOLO 数据集" });
  expect(derive).toBeDisabled();
  expect(screen.queryByRole("link")).toBeNull();
  resolve();
  await waitFor(() => expect(derive).toBeEnabled());
  fireEvent.click(derive);
  const link = await screen.findByRole("link", { name: "去训练" });
  expect(link).toHaveAttribute("href", "/lab/training?create=1&dataset_version_id=target&from=%2Flab%2Fannotations%3Fstatus%3Din_progress");
  expect(api.deriveYOLOTrainingDataset).toHaveBeenCalledWith("ws", "dataset", "source");
});

it("reuses only a verified target for this source, including on later lineage pages", async () => {
  setup.lineage.mockResolvedValueOnce({ items: [{ kind: "derived_from", sourceVersionId: "other", versionId: "target" }], nextCursor: "more" })
    .mockResolvedValueOnce({ items: [{ kind: "derived_from", sourceVersionId: "source", versionId: "target" }], nextCursor: "" });
  mount();
  expect(await screen.findByRole("link", { name: "去训练" })).toBeVisible();
  expect(setup.lineage).toHaveBeenLastCalledWith("ws", "dataset", "more");
  expect(screen.queryByText("派生 YOLO 数据集")).toBeNull();
});

it("explains rejected versions and submits only an eligible ONNX model", async () => {
  const model = (id: string, path: string, reason = "") => ({
    candidate: { asset_id: "model", asset_name: id, version_label: "v1", version_id: id,
      has_weights: true, weights_relative_path: path, classes: ["leaf"] },
    label_match_kind: "exact", ignored_classes: [], eligible: !reason, reject_reason: reason,
  });
  const selected = model("good", "best.onnx");
  setup.models.mockResolvedValue({ selected, candidates: [
    model("draft", "best.onnx", "not_published"), model("raw", "last.pt"), selected,
  ] });
  mount(<ModelPreannotateDialog workspaceId="ws" taskId="task" taskTitle="Plants" />);
  fireEvent.click(screen.getByRole("button", { name: "模型预标注" }));
  fireEvent.click(await screen.findByText("指定模型版本"));
  expect(await screen.findByText(/模型版本尚未发布/)).toBeVisible();
  expect(screen.getByText(/未导出 ONNX 权重/)).toBeVisible();
  expect(screen.getByRole("radio", { name: /draft/ })).toBeDisabled();
  expect(screen.getByRole("radio", { name: /raw/ })).toBeDisabled();
  fireEvent.click(screen.getByRole("radio", { name: /good/ }));
  fireEvent.click(screen.getByRole("button", { name: "开始推理预标注" }));
  await waitFor(() => expect(api.createDataProcessingJob).toHaveBeenCalledWith("ws", expect.objectContaining({
    params: expect.objectContaining({ model_version_id: "good", selection_mode: "explicit" }),
  })));
});
