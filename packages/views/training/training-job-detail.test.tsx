import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance, type ApiClient } from "@multica/core/api";
import { trainingKeys } from "@multica/core/api/training-queries";
import {
  TrainingDatasetSchema,
  TrainingJobSchema,
  TrainingLogSchema,
  TrainingWorkerSchema,
  defaultTrainingRecipe,
  type TrainingJob,
  type TrainingLog,
  type TrainingMetric,
  type TrainingRecipe,
} from "@multica/core/api/training-schemas";
import type { AssetDetail } from "@multica/core/assets";
import { renderWithI18n } from "../test/i18n";
import { isBestOnnxValidated } from "./training-job-artifacts-tab";
import { TrainingJobDetail } from "./training-job-detail";
import { computeYBounds } from "./training-job-metrics-tab";

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  downloadURL: vi.fn(async () => {}),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    chat: () => "/lab/chat",
    training: () => "/lab/training",
    trainingJob: (id: string) => `/lab/training/${id}`,
    assetDetail: (assetId: string, versionId: string) => `/lab/assets/${assetId}?version=${versionId}`,
    issueDetail: (id: string) => `/lab/issues/${id}`,
  }),
}));
vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (path: string) => path,
}));
vi.mock("../layout/collection-page", () => ({
  CollectionPageHeader: ({ title, actions }: { title: string; actions?: React.ReactNode }) => (
    <header>
      <h1>{title}</h1>
      <div>{actions}</div>
    </header>
  ),
}));
vi.mock("../navigation", () => ({
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
  useNavigation: () => ({ push: mocks.push, pathname: "/lab/training/job", searchParams: new URLSearchParams(), hash: "" }),
}));
vi.mock("../platform/download-url", () => ({
  downloadURL: mocks.downloadURL,
}));

const JOB_ID = "00000000-0000-4000-8000-000000000101";
const DATASET_VERSION_ID = "00000000-0000-4000-8000-000000000102";
const OUTPUT_ASSET_ID = "00000000-0000-4000-8000-000000000103";
const OUTPUT_VERSION_ID = "00000000-0000-4000-8000-000000000104";
const VALID_SHA = "a".repeat(64);

const baseRecipe: TrainingRecipe = {
  ...defaultTrainingRecipe(DATASET_VERSION_ID, "yolo_detect"),
  model_spec: "yolo11s",
  hyperparameters: { epochs: 50, batch: 16, imgsz: 640, optimizer: "AdamW", seed: 7, lr0: 0.001 },
  split: { train: 0.8, val: 0.2, test: 0, seed: 7 },
  resources: { device_type: "cpu", gpu_count: 0, cpu_count: 4, node_selector: { zone: "lab-a" }, timeout_seconds: 3600 },
};

const activeWorker = TrainingWorkerSchema.parse({
  id: "worker-1",
  workspace_id: "ws-1",
  node_name: "gpu-node-01",
  state: "active",
  max_parallel_jobs: 2,
  active_jobs: 1,
  gpu_count: 1,
  last_heartbeat_at: new Date().toISOString(),
  hardware: { compute_type: "gpu", cpu_count: 16 },
});

const outputAssetDetail: AssetDetail = {
  asset: {
    id: OUTPUT_ASSET_ID,
    workspaceId: "ws-1",
    projectId: null,
    kind: "model",
    name: "Defect Detector",
    description: "",
    tags: [],
    archivedAt: null,
    createdAt: "2026-12-29T00:00:00Z",
    updatedAt: "2026-12-29T00:00:00Z",
  },
  version: {
    id: OUTPUT_VERSION_ID,
    assetId: OUTPUT_ASSET_ID,
    label: "v1.0.0",
    revision: 1,
    publicationStatus: "published",
    verificationStatus: "verified",
    reviewStatus: "approved",
    summary: "",
    sourceSummary: "",
    manifestDigest: VALID_SHA,
    createdAt: "2026-12-29T00:00:00Z",
    updatedAt: "2026-12-29T00:00:00Z",
  },
  versions: [],
  files: [],
  relations: [],
} as unknown as AssetDetail;

function buildJob(overrides: Record<string, unknown> = {}): TrainingJob {
  return TrainingJobSchema.parse({
    id: JOB_ID,
    workspace_id: "ws-1",
    version: 3,
    status: "running",
    title: "PCB inspection run",
    recipe: baseRecipe,
    recipe_digest: "b".repeat(64),
    dataset_asset_id: "dataset-asset-1",
    dataset_version_id: DATASET_VERSION_ID,
    dataset_manifest_digest: "c".repeat(64),
    dataset_name: "PCB Defects",
    dataset_version_label: "v3",
    dataset_publication_status: "published",
    dataset_verification_status: "verified",
    dataset_review_status: "approved",
    dataset_task_type: "yolo_detect",
    dataset_classes: ["scratch", "dent"],
    worker_id: "worker-1",
    progress_current: 12,
    progress_total: 50,
    progress_stage: "training",
    current_epoch: 12,
    total_epochs: 50,
    updated_at: "2026-12-29T01:00:00Z",
    ...overrides,
  });
}

function renderDetail(
  job: TrainingJob,
  options: {
    locale?: "zh-Hans";
    logs?: TrainingLog[];
    metrics?: TrainingMetric[];
    apiOverrides?: Partial<ApiClient>;
  } = {},
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const apiMock: Partial<ApiClient> = {
    getTrainingJob: vi.fn(async () => job),
    listTrainingWorkers: vi.fn(async () => ({ items: [activeWorker] })),
    trainingMetrics: vi.fn(async () => ({ items: options.metrics ?? [], next_seq: options.metrics?.length ?? 0 })),
    trainingLogs: vi.fn(async () => ({ items: options.logs ?? [], next_seq: options.logs?.length ?? 0 })),
    trainingJobAction: vi.fn(async () => ({ ...job, status: "cancelling" as const, version: job.version + 1 })),
    getAsset: vi.fn(async () => outputAssetDetail),
    listAssetFiles: vi.fn(async () => ({ items: [], nextCursor: "" })),
    mintAssetDownload: vi.fn(async () => ({
      downloadPath: `/api/workspaces/ws-1/assets/${OUTPUT_ASSET_ID}/versions/${OUTPUT_VERSION_ID}/files/file-1/signed-content?actor=00000000-0000-4000-8000-000000000001&exp=1999999999&sig=${VALID_SHA}`,
      expiresAt: "2026-12-29T02:00:00Z",
    })),
    listAgents: vi.fn(async () => []),
    listSquads: vi.fn(async () => []),
    listMembers: vi.fn(async () => []),
    listTrainingDatasets: vi.fn(async () => ({
      items: [
        TrainingDatasetSchema.parse({
          asset_id: "dataset-asset-1",
          version_id: DATASET_VERSION_ID,
          name: "PCB Defects",
          version_label: "v3",
          task_type: "yolo_detect",
          classes: ["scratch", "dent"],
          sample_count: 120,
          eligible: true,
        }),
      ],
      next_cursor: "",
    })),
    trainingCapabilities: vi.fn(async () => ({
      frameworks: ["ultralytics"],
      task_types: ["yolo_detect", "yolo_seg"],
      models: ["yolo11n", "yolo11s", "yolo11m"],
      recipe_schema: {},
      limits: {},
    })),
    trainingPreflight: vi.fn(async (_ws, recipe) => ({
      normalized_recipe: recipe,
      recipe_digest: "d".repeat(64),
      dataset_manifest_digest: "c".repeat(64),
      split_manifest_digest: "e".repeat(64),
      warnings: [],
      errors: [],
      estimate: {
        gpu_memory_bytes: 0,
        cpu_count: 4,
        disk_bytes: 1024 ** 3,
        timeout_seconds: 3600,
        matching_workers: 1,
      },
    })),
    createTrainingProposal: vi.fn(async () =>
      TrainingJobSchema.parse({ id: "retrained-job", status: "proposed", version: 1, recipe_digest: "d".repeat(64) }),
    ),
    ...options.apiOverrides,
  };
  setApiInstance(apiMock as ApiClient);
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <TrainingJobDetail wsId="ws-1" jobId={job.id} />
    </QueryClientProvider>,
    { locale: options.locale },
  );
  return { view, client, apiMock };
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("TrainingJobDetail M2", () => {
  it("localizes old completed jobs and hides stale stages, IDs and manifests (AC8)", async () => {
    const job = buildJob({
      status: "succeeded", progress_stage: "publishing", current_epoch: 0,
      progress_current: 0, progress_total: 0, total_epochs: 100,
    });
    renderDetail(job, { locale: "zh-Hans" });
    expect(await screen.findByText("100/100")).toBeVisible();
    expect(screen.getByText("已完成")).toBeVisible();
    expect(screen.getByText("已发布 · 已核验 · 已审核")).toBeVisible();
    expect(await screen.findByText("在线 · 运行中")).toBeVisible();
    expect(document.body).not.toHaveTextContent(/publishing|发布中|作业 ID|清单摘要/);
    for (const text of [JOB_ID, job.dataset_manifest_digest]) {
      expect(document.body).not.toHaveTextContent(text);
      expect(screen.queryByTitle(text)).toBeNull();
    }
  });

  it("shows live epochs from polled metrics when the job counters lag (AC8)", async () => {
    renderDetail(buildJob({ current_epoch: 0, progress_current: 0, total_epochs: 100, progress_total: 100 }), {
      locale: "zh-Hans",
      metrics: [{ id: "m", job_id: JOB_ID, workspace_id: "ws-1", sequence: 1, epoch: 36, step: 0,
        split: "val", metric_name: "map50", metric_value: 0.7, unit: "ratio", recorded_at: "2026-12-29T01:00:00Z" }],
    });
    expect(await screen.findByText("36/100")).toBeVisible();
    expect(screen.getByText("运行中")).toBeVisible();
    expect(screen.getByText("训练中")).toBeVisible();
  });

  it("hides opaque values in the overview and its tooltips", async () => {
    const id = "12345678-abcd-4321-8282-111122223333";
    const digest = "b".repeat(64);
    renderDetail({ ...buildJob(), dataset_name: "Leaves " + id, dataset_classes: ["SHA-256 " + digest] });
    const overview = await screen.findByRole("region", { name: "Execution overview" });
    const titles = Array.from(overview.querySelectorAll("[title]"), node => node.getAttribute("title"));
    expect([overview.textContent, ...titles].join(" ")).not.toMatch(/SHA-256|12345678-abcd|b{64}/i);
  });

  it("renders four-column overview from job/worker/recipe and handles cancel 409 conflict refresh (AC8, AC12)", async () => {
    const cancelSpy = vi.fn(async () => {
      throw new ApiError("Conflict", 409, "conflict", { error: "version mismatch" });
    });
    const { client } = renderDetail(buildJob(), {
      apiOverrides: { trainingJobAction: cancelSpy },
    });

    await waitFor(() => expect(screen.getByText("PCB inspection run")).toBeVisible());
    const overview = screen.getByRole("region", { name: "Execution overview" });
    expect(within(overview).getByText("12/50")).toBeVisible();
    expect(within(overview).getByText(/PCB Defects/)).toBeVisible();
    expect(within(overview).getByText(/yolo11s/)).toBeVisible();
    expect(within(overview).getByText("gpu-node-01")).toBeVisible();
    expect(within(overview).getByText("zone=lab-a")).toBeVisible();

    expect(client.getQueryCache().find({ queryKey: trainingKeys.workers("ws-1") })).toBeTruthy();
    expect(screen.getByRole("link", { name: /Back to training center/ })).toHaveAttribute("href", "/lab/training");

    const cancelButton = screen.getByRole("button", { name: "Cancel job" });
    fireEvent.click(cancelButton);
    expect(await screen.findByText(/This job changed on the server/)).toBeVisible();
    expect(cancelSpy).toHaveBeenCalledWith("ws-1", JOB_ID, "cancel", { version: 3 });

    const invalidateSpy = vi.spyOn(client, "invalidateQueries");
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: trainingKeys.detail("ws-1", JOB_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: trainingKeys.jobs("ws-1") });
  });

  it("distinguishes pending_cancel_proposal from proposed and reuses TrainingProposalCard (AC8)", async () => {
    renderDetail(
      buildJob({
        status: "running",
        pending_cancel_proposal: {
          id: "cancel-prop-1",
          reason: "Operator requested stop",
          version: 4,
          proposed_by: "agent-1",
          created_at: "2026-12-29T01:05:00Z",
          job_id: JOB_ID,
          status: "pending",
        },
      }),
    );

    await waitFor(() => expect(screen.getByText("Pending cancellation proposal")).toBeVisible());
    expect(screen.queryByText("Pending training proposal")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel job" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Confirm cancellation" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Reject cancellation" })).toBeVisible();
  });

  it("shows structured failure diagnosis, locates error log with focus, and copies recipe with fresh operation_id (AC8, AC10)", async () => {
    const failedJob = buildJob({
      status: "failed",
      progress_stage: "export_onnx",
      error_code: "custom_unmapped_code",
      error_message: "Unexpected runtime failure",
      warnings: ["no_online_worker"],
    });
    const logs = [
      TrainingLogSchema.parse({ id: "l1", job_id: JOB_ID, workspace_id: "ws-1", sequence: 1, level: "error", stage: "training", message: "640: 67%|██  | 2/3", recorded_at: "2026-12-29T00:00:00Z" }),
      TrainingLogSchema.parse({ id: "l2", job_id: JOB_ID, workspace_id: "ws-1", sequence: 2, level: "error", stage: "export", message: "Unexpected runtime failure", recorded_at: "2026-12-29T00:00:01Z" }),
    ];
    const createSpy = vi.fn<ApiClient["createTrainingProposal"]>(async () =>
      TrainingJobSchema.parse({ id: "retrained-job", status: "proposed", version: 1, recipe_digest: "d".repeat(64) }),
    );
    renderDetail(failedJob, {
      logs,
      apiOverrides: { createTrainingProposal: createSpy },
    });

    await waitFor(() => expect(screen.getByText("Failure diagnosis")).toBeVisible());
    expect(screen.getAllByText("Exporting ONNX").length).toBeGreaterThan(0);
    expect(screen.getByText("custom_unmapped_code")).toBeVisible();
    expect(screen.getByText("Unexpected runtime failure")).toBeVisible();
    expect(screen.getByText(/Inspect the error logs and node status/)).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "Locate error log" }));
    const errorLine = await screen.findByText(/\[2\] error export Unexpected runtime failure/);
    expect(errorLine).toHaveFocus();
    const progressLine = screen.getByText(/640: 67%/);
    expect(progressLine).toHaveAttribute("data-log-level", "info");
    expect(progressLine).toHaveTextContent("[1] info Training");

    const copyButtons = screen.getAllByRole("button", { name: "Copy recipe & retrain" });
    fireEvent.click(copyButtons[0]!);
    expect(await screen.findByText("Retrain from copied recipe")).toBeVisible();
    const saveBtn = await waitFor(() => {
      const btn = screen.getByRole("button", { name: "Save proposal" });
      expect(btn).toBeEnabled();
      return btn;
    }, { timeout: 2000 });
    fireEvent.click(saveBtn);
    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    const submitted = createSpy.mock.calls[0]?.[1];
    expect(submitted?.operation_id).toMatch(/^[0-9a-f-]{36}$/i);
    expect(submitted?.recipe.model_spec).toBe("yolo11s");
    expect(failedJob.recipe?.model_spec).toBe("yolo11s");
  });

  it("supports log search, level filter, copy filtered logs, and 2000-line truncation note (AC10)", async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    const logs = Array.from({ length: 2002 }, (_, index) =>
      TrainingLogSchema.parse({
        id: `log-${index + 1}`,
        job_id: JOB_ID,
        workspace_id: "ws-1",
        sequence: index + 1,
        level: index === 2001 ? "error" : "info",
        stage: "train",
        message: index === 2001 ? "boom happened" : `step ${index + 1}`,
        recorded_at: "2026-12-29T00:00:00Z",
      }),
    );

    renderDetail(buildJob(), { logs });
    await waitFor(() => expect(screen.getByRole("tab", { name: "Logs" })).toBeVisible());
    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));

    expect(await screen.findByText(/Earlier log lines were truncated/)).toBeVisible();
    expect(screen.queryByText(/\[1\] info train step 1/)).not.toBeInTheDocument();
    expect(screen.getByText(/\[2002\] error train boom happened/)).toBeVisible();

    fireEvent.change(screen.getByRole("combobox", { name: "Log level" }), { target: { value: "error" } });
    expect(screen.getByText("Showing 1 of 2000 retained lines")).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "Copy filtered logs" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("[2002] error train boom happened"));
  });

  it("validates best.onnx strictly, downloads via asset file list + mintAssetDownload, and opens AssetCollabIssueDialog (AC11)", async () => {
    const succeededJob = buildJob({
      status: "succeeded",
      output_asset_id: OUTPUT_ASSET_ID,
      output_version_id: OUTPUT_VERSION_ID,
      result: {
        artifacts_complete: true,
        evaluation_context: "e".repeat(64),
        split_manifest_digest: "f".repeat(64),
        metrics: { map50_95: 0.72 },
        outputs: [
          { relative_path: "weights/best.onnx", role: "weights", size: 2048, sha256: VALID_SHA },
        ],
        report: { protocol: "ultralytics-v1", device: "cpu", job_id: JOB_ID, status: "succeeded", code_sha256: VALID_SHA, note: "source " + JOB_ID + " " + "a".repeat(32), outputs: [{ sha256: VALID_SHA }] },
      },
    });
    const mintSpy = vi.fn(async () => ({
      downloadPath: `/api/workspaces/ws-1/assets/${OUTPUT_ASSET_ID}/versions/${OUTPUT_VERSION_ID}/files/file-best/signed-content?actor=00000000-0000-4000-8000-000000000001&exp=1999999999&sig=${VALID_SHA}`,
      expiresAt: "2026-12-29T02:00:00Z",
    }));

    renderDetail(succeededJob, {
      apiOverrides: {
        listAssetFiles: vi.fn(async () => ({
          items: [
            {
              id: "file-best",
              relativePath: "weights/best.onnx",
              role: "weights",
              sizeBytes: 2048,
              managed: true,
              sha256: VALID_SHA,
              contentType: "application/octet-stream",
              verificationStatus: "verified",
              mediaWidth: null,
              mediaHeight: null,
            },
          ],
          nextCursor: "",
        })),
        mintAssetDownload: mintSpy,
      },
    });

    await waitFor(() => expect(screen.getByRole("tab", { name: "Artifacts & recipe" })).toBeVisible());
    fireEvent.click(screen.getByRole("tab", { name: "Artifacts & recipe" }));

    expect(await screen.findByText(/best\.onnx · validated/)).toBeVisible();
    expect(document.body).not.toHaveTextContent(/sha-?256|[a-f0-9]{32,}|[a-f0-9]{8}-[a-f0-9-]{27}|"succeeded"/i);
    for (const element of document.querySelectorAll("[title]")) {
      expect(element.getAttribute("title")).not.toMatch(/[a-f0-9]{64}/i);
    }
    expect(screen.getByText("ultralytics-v1")).toBeVisible();
    expect(screen.getByText("Recipe snapshot (read-only)")).toBeVisible();
    expect(document.body).not.toHaveTextContent(/dataset_version_id|base_model_version_id|\bjob_id\b/i);
    expect(screen.getByText(/without modifying this training job's issue link/)).toBeVisible();

    const downloadBtn = await screen.findByRole("button", { name: "Download weights/best.onnx" });
    fireEvent.click(downloadBtn);
    await waitFor(() => expect(mintSpy).toHaveBeenCalledWith("ws-1", OUTPUT_ASSET_ID, OUTPUT_VERSION_ID, "file-best"));
    expect(mocks.downloadURL).toHaveBeenCalledWith(expect.stringContaining("/files/file-best/signed-content?"));

    const createIssueButtons = screen.getAllByRole("button", { name: "Create issue from model asset" });
    await waitFor(() => expect(createIssueButtons[0]).toBeEnabled());
    fireEvent.click(createIssueButtons[0]!);
    expect(await screen.findByRole("dialog")).toBeVisible();
  });

  it("enforces strict best.onnx validation and adaptive Y bounds for small metrics", () => {
    expect(isBestOnnxValidated(buildJob({ status: "running", result: { artifacts_complete: true, outputs: [{ relative_path: "weights/best.onnx", role: "weights", size: 100, sha256: VALID_SHA }] } }))).toBe(false);
    expect(isBestOnnxValidated(buildJob({ status: "succeeded", result: { artifacts_complete: false, outputs: [{ relative_path: "weights/best.onnx", role: "weights", size: 100, sha256: VALID_SHA }] } }))).toBe(false);
    expect(isBestOnnxValidated(buildJob({ status: "succeeded", result: { artifacts_complete: true, outputs: [{ relative_path: "weights/best.onnx", role: "other", size: 100, sha256: VALID_SHA }] } }))).toBe(false);
    expect(isBestOnnxValidated(buildJob({ status: "succeeded", result: { artifacts_complete: true, outputs: [{ relative_path: "weights/best.onnx", role: "weights", size: 100, sha256: VALID_SHA }] } }))).toBe(true);

    for (const [size, sha256] of [[0, VALID_SHA], [100, "a".repeat(63)]]) {
      expect(isBestOnnxValidated(buildJob({ status: "succeeded", result: { artifacts_complete: true, outputs: [{ relative_path: "weights/best.onnx", role: "weights", size, sha256 }] } }))).toBe(false);
    }
    const lrBounds = computeYBounds([0.0001, 0.0005, 0.001]);
    expect(lrBounds.max).toBeLessThan(0.002);
    expect(lrBounds.min).toBeGreaterThanOrEqual(0);
    const singleBounds = computeYBounds([0.005]);
    expect(singleBounds.min).toBeCloseTo(0.0045, 10);
    expect(singleBounds.max).toBeCloseTo(0.0055, 10);
  });

  it("defers error log focus while logs are pending and does not replay when switching tabs back (Medium-1)", async () => {
    let resolveLogs!: (value: { items: TrainingLog[]; next_seq: number }) => void;
    const logsPromise = new Promise<{ items: TrainingLog[]; next_seq: number }>(resolve => {
      resolveLogs = resolve;
    });
    const failedJob = buildJob({
      status: "failed",
      progress_stage: "train",
      error_code: "worker_offline",
      error_message: "Heartbeat timed out",
    });

    renderDetail(failedJob, {
      apiOverrides: {
        trainingLogs: vi.fn(() => logsPromise),
      },
    });

    await waitFor(() => expect(screen.getByRole("button", { name: "Locate error log" })).toBeVisible());
    fireEvent.click(screen.getByRole("button", { name: "Locate error log" }));
    expect(screen.queryByText(/No matching error line/)).not.toBeInTheDocument();

    resolveLogs({
      items: [
        TrainingLogSchema.parse({ id: "l1", job_id: JOB_ID, workspace_id: "ws-1", sequence: 1, level: "info", stage: "train", message: "epoch 1", recorded_at: "2026-12-29T00:00:00Z" }),
        TrainingLogSchema.parse({ id: "l2", job_id: JOB_ID, workspace_id: "ws-1", sequence: 2, level: "error", stage: "train", message: "Heartbeat timed out", recorded_at: "2026-12-29T00:00:01Z" }),
      ],
      next_seq: 2,
    });

    const errorLine = await screen.findByText(/\[2\] error train Heartbeat timed out/);
    await waitFor(() => expect(errorLine).toHaveFocus());

    // Switch away to Metrics and back to Logs: focus and highlight must not replay.
    fireEvent.click(screen.getByRole("tab", { name: "Metrics" }));
    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));

    const reRenderedErrorLine = await screen.findByText(/\[2\] error train Heartbeat timed out/);
    expect(reRenderedErrorLine).not.toHaveFocus();
    expect(reRenderedErrorLine.className).not.toContain("ring-destructive");

    const searchInput = screen.getByRole("searchbox", { name: /Search logs/ });
    fireEvent.change(searchInput, { target: { value: "epoch 1" } });
    expect(searchInput).toHaveValue("epoch 1");
    expect(screen.getByText(/\[1\] info train epoch 1/)).toBeVisible();
    expect(screen.queryByText(/\[2\] error train Heartbeat timed out/)).not.toBeInTheDocument();
  });

  it("resolves controlled download via pathPrefix lookup when best.onnx is beyond the first 100 asset files (Medium-2)", async () => {
    const succeededJob = buildJob({
      status: "succeeded",
      output_asset_id: OUTPUT_ASSET_ID,
      output_version_id: OUTPUT_VERSION_ID,
      result: {
        artifacts_complete: true,
        outputs: [
          { relative_path: "weights/best.onnx", role: "weights", size: 4096, sha256: VALID_SHA },
        ],
        report: {},
      },
    });
    const listFilesSpy = vi.fn(async (_ws: string, _assetId: string, _versionId: string, _cursor?: string, _limit?: number, filters?: { pathPrefix?: string }) => {
      if (filters?.pathPrefix === "weights/best.onnx") {
        return {
          items: [
            {
              id: "file-beyond-100",
              relativePath: "weights/best.onnx",
              role: "weights",
              sizeBytes: 4096,
              managed: true,
              sha256: VALID_SHA,
              contentType: "application/octet-stream",
              verificationStatus: "verified",
              mediaWidth: null,
              mediaHeight: null,
            },
          ],
          nextCursor: "",
        };
      }
      return {
        items: [
          {
            id: "wrong-hash",
            relativePath: "weights/best.onnx",
            role: "weights",
            sizeBytes: 4096,
            managed: true,
            sha256: "b".repeat(64),
            contentType: "image/png",
            verificationStatus: "verified",
            mediaWidth: null,
            mediaHeight: null,
          },
        ],
        nextCursor: "cursor-page-2",
      };
    });
    const mintSpy = vi.fn(async () => ({
      downloadPath: `/api/workspaces/ws-1/assets/${OUTPUT_ASSET_ID}/versions/${OUTPUT_VERSION_ID}/files/file-beyond-100/signed-content?actor=00000000-0000-4000-8000-000000000001&exp=1999999999&sig=${VALID_SHA}`,
      expiresAt: "2026-12-29T02:00:00Z",
    }));

    renderDetail(succeededJob, {
      apiOverrides: {
        listAssetFiles: listFilesSpy,
        mintAssetDownload: mintSpy,
      },
    });

    await waitFor(() => expect(screen.getByRole("tab", { name: "Artifacts & recipe" })).toBeVisible());
    fireEvent.click(screen.getByRole("tab", { name: "Artifacts & recipe" }));

    const downloadBtn = await screen.findByRole("button", { name: "Download weights/best.onnx" });
    fireEvent.click(downloadBtn);

    await waitFor(() =>
      expect(listFilesSpy).toHaveBeenCalledWith("ws-1", OUTPUT_ASSET_ID, OUTPUT_VERSION_ID, "", 100, {
        pathPrefix: "weights/best.onnx",
      }),
    );
    await waitFor(() =>
      expect(mintSpy).toHaveBeenCalledWith("ws-1", OUTPUT_ASSET_ID, OUTPUT_VERSION_ID, "file-beyond-100"),
    );
    expect(mocks.downloadURL).toHaveBeenCalledWith(expect.stringContaining("/files/file-beyond-100/signed-content?"));
  });

  it("renders neutral progress placeholder when both total_epochs and progress_total are zero (Low-1)", async () => {
    renderDetail(
      buildJob({
        status: "proposed",
        progress_current: 0,
        progress_total: 0,
        current_epoch: 0,
        total_epochs: 0,
      }),
    );

    const overview = await screen.findByRole("region", { name: "Execution overview" });
    const progressLabel = within(overview).getByText("Progress");
    expect(progressLabel.nextElementSibling).toHaveTextContent("—");
  });
});
