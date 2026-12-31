import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ApiError, setApiInstance, type ApiClient } from "@multica/core/api";
import { trainingKeys } from "@multica/core/api/training-queries";
import {
  TrainingDatasetSchema, TrainingJobSchema, TrainingWorkerSchema, type TrainingRecipe,
} from "@multica/core/api/training-schemas";
import { renderWithI18n } from "../test/i18n";
import { TrainingCreateDrawer } from "./training-create-drawer";

const push = vi.hoisted(() => vi.fn());
vi.mock("../navigation", () => ({ useNavigation: () => ({ push }) }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ trainingJob: (id: string) => "/lab/training/" + id }) }));

const dataset = TrainingDatasetSchema.parse({
  version_id: "00000000-0000-4000-8000-000000000021", name: "Plants", version_label: "v2",
  task_type: "yolo_seg", classes: ["leaf"], eligible: true, sample_count: 30,
});
const proposal = TrainingJobSchema.parse({ id: "created", status: "proposed", version: 4, recipe_digest: "digest" });
function preview(recipe: TrainingRecipe, matching = 0) {
  return {
    normalized_recipe: recipe, recipe_digest: "digest", dataset_manifest_digest: "data", split_manifest_digest: "split",
    warnings: [], errors: [], estimate: { matching_workers: matching, gpu_memory_bytes: 0, cpu_count: 4, disk_bytes: 1024 ** 3, timeout_seconds: 3600 },
  };
}

async function open(hasGPU = false, check = vi.fn<ApiClient["trainingPreflight"]>(async (_, recipe) => preview(recipe)), initialDatasetId?: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const list = vi.fn(async (_ws: string, cursor?: string) => cursor
    ? { items: [dataset], next_cursor: "" }
    : { items: [{ ...dataset, name: "Draft", version_id: "other", eligible: false, blocking_reasons: ["not_verified"] }], next_cursor: "more" });
  const create = vi.fn<ApiClient["createTrainingProposal"]>(async () => proposal);
  const confirm = vi.fn<ApiClient["trainingJobAction"]>(async () => ({ ...proposal, status: "queued" as const, version: 5 }));
  setApiInstance({
    listTrainingDatasets: list, trainingCapabilities: async () => ({ models: ["yolo11s", "yolo11m"] }),
    trainingPreflight: check, createTrainingProposal: create, trainingJobAction: confirm,
  } as unknown as ApiClient);
  const now = Date.now();
  const gpu = TrainingWorkerSchema.parse({
    id: "gpu", state: "active", last_heartbeat_at: new Date(now).toISOString(), max_parallel_jobs: 1, gpu_count: 1,
    hardware: { compute_type: "gpu", available_indices: [0], gpus: [{ index: 0, free_memory_bytes: 16 * 1024 ** 3 }] },
  });
  const drawer = (gpuAvailable: boolean, time: number) => (
    <QueryClientProvider client={client}>
      <TrainingCreateDrawer initialDatasetId={initialDatasetId} wsId="ws" workers={gpuAvailable ? [gpu] : []} now={time} />
    </QueryClientProvider>
  );
  const { rerender } = renderWithI18n(drawer(hasGPU, now));
  fireEvent.click(screen.getByRole("button", { name: "New training job" }));
  if (!initialDatasetId) {
    expect(await screen.findByRole("radio", { name: /Draft/ })).toBeDisabled();
    expect(screen.getByText("Verification required")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    fireEvent.click(await screen.findByRole("radio", { name: /Plants/ }));
  } else {
    expect(await screen.findByRole("radio", { name: /Plants/ })).toBeChecked();
  }
  expect(list).toHaveBeenCalledWith("ws", "more", "", 10);
  return { check, create, confirm, client, updateWorkers: (gpuAvailable: boolean, elapsed: number) => rerender(drawer(gpuAvailable, now + elapsed)) };
}
it("preselects a derived dataset found after the first cursor", async () => {
  const { check } = await open(false, undefined, dataset.version_id);
  await checked();
  expect(check).toHaveBeenCalledWith("ws", expect.objectContaining({ dataset_version_id: dataset.version_id }));
});

const button = (name: string) => screen.getByRole("button", { name });
const field = (name: string) => screen.getByRole("spinbutton", { name });
const save = () => button("Save proposal");
const checked = () => waitFor(() => expect(save()).toBeEnabled(), { timeout: 2200 });

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

it("defaults to CPU, invalidates stale checks, and only checks valid explicit GPU requests", async () => {
  const { check } = await open();
  expect(field("CPU cores")).toHaveValue(4);
  expect(screen.getByText(/CPU training/)).toBeVisible();
  await checked();
  expect(check).toHaveBeenLastCalledWith("ws", expect.objectContaining({
    model_spec: "yolo11s", task_type: "yolo_seg", resources: expect.objectContaining({ device_type: "cpu", cpu_count: 4, gpu_count: 0 }),
  }));
  fireEvent.click(button("GPU"));
  expect(save()).toBeDisabled();
  expect(field("GPU count")).toHaveValue(1);
  fireEvent.change(field("GPU count"), { target: { value: "9" } });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)); });
  expect(check).toHaveBeenCalledTimes(1);
  expect(save()).toBeDisabled();
  fireEvent.change(field("GPU count"), { target: { value: "8" } });
  await checked();
  expect(check.mock.calls[1]?.[1].resources).toMatchObject({ device_type: "gpu", gpu_count: 8 });
  expect(check.mock.calls[1]?.[1].resources).not.toHaveProperty("cpu_count");
  expect(screen.getByText(/wait in the queue/)).toBeVisible();
  fireEvent.click(button("GPU"));
  expect(field("GPU count")).toHaveValue(8);
  expect(save()).toBeEnabled();
});

it("falls back from the hardware suggestion when authoritative GPU matching returns zero", async () => {
  const { check } = await open(true);
  expect(field("GPU count")).toHaveValue(1);
  await checked();
  expect(check.mock.calls.map(([, input]) => input.resources.device_type)).toEqual(["gpu", "cpu"]);
  expect(field("CPU cores")).toHaveValue(4);
});

it("never enables an edited recipe from a late result or a check containing errors", async () => {
  let resolveOld: (() => void) | undefined;
  const check = vi.fn<ApiClient["trainingPreflight"]>()
    .mockImplementationOnce((_, recipe) => new Promise(resolve => { resolveOld = () => resolve(preview(recipe)); }))
    .mockImplementation(async (_, recipe) => ({ ...preview(recipe), errors: ["Invalid inputs"] }));
  await open(false, check);
  await waitFor(() => expect(check).toHaveBeenCalledTimes(1));
  fireEvent.change(field("Epochs"), { target: { value: "2" } });
  await act(async () => resolveOld?.());
  expect(save()).toBeDisabled();
  expect(await screen.findByText("Invalid inputs")).toBeVisible();
  expect(save()).toBeDisabled();
});

it("offers a retry when the normalized recipe refers to another dataset version", async () => {
  const check = vi.fn<ApiClient["trainingPreflight"]>()
    .mockImplementationOnce(async (_, recipe) => preview({ ...recipe, dataset_version_id: "00000000-0000-4000-8000-000000000022" }))
    .mockImplementation(async (_, recipe) => preview(recipe));
  await open(false, check);
  const retry = await screen.findByRole("button", { name: "Retry" });
  expect(save()).toBeDisabled();
  fireEvent.click(retry);
  await checked();
  expect(check).toHaveBeenCalledTimes(2);
});

it("deduplicates 409 details and keeps stale or ineligible recipes blocked", async () => {
  const reason = { code: "files_missing", message: "Files missing", count: 2 };
  const check = vi.fn<ApiClient["trainingPreflight"]>().mockRejectedValue(
    new ApiError("Blocked", 409, "Conflict", { code: "dataset_ineligible", error: "Blocked", reasons: [reason, reason, null] }),
  );
  await open(false, check);
  expect(await screen.findByText(/Files missing/)).toBeVisible();
  expect(save()).toBeDisabled();
});

it("saves only a proposal and retries an identical request with the same operation ID", async () => {
  const { create, confirm, client } = await open();
  create.mockRejectedValueOnce(new Error("disconnected"));
  await checked();
  fireEvent.click(save());
  expect(await screen.findByText(/Submission could not be verified/)).toBeVisible();
  fireEvent.click(save());
  await waitFor(() => expect(push).toHaveBeenCalledWith("/lab/training/created"));
  expect(create.mock.calls[1]).toEqual(create.mock.calls[0]);
  expect(create.mock.calls[0]?.[1].operation_id).toBeTruthy();
  expect(confirm).not.toHaveBeenCalled();
  expect(client.getQueryData(trainingKeys.detail("ws", "created"))).toEqual(proposal);
});

it("shows the queue summary before creation and confirms the same version only once after a lost response", async () => {
  const { create, confirm } = await open();
  confirm.mockRejectedValueOnce(new Error("disconnected"));
  await checked();
  fireEvent.click(button("Review and queue"));
  expect(screen.getByText(/scheduling queue/)).toBeVisible();
  expect(screen.getByText(/CPU × 4/)).toBeVisible();
  expect(create).not.toHaveBeenCalled();
  fireEvent.click(button("Confirm and queue now"));
  expect(await screen.findByText(/Submission could not be verified/)).toBeVisible();
  expect(confirm).toHaveBeenCalledWith("ws", "created", "confirm", { version: 4, recipe_digest: "digest" });
  create.mockResolvedValueOnce({ ...proposal, status: "queued" });
  fireEvent.click(button("Confirm and queue now"));
  await waitFor(() => expect(push).toHaveBeenCalledWith("/lab/training/created"));
  expect(create.mock.calls[0]).toEqual(create.mock.calls[1]);
  expect(confirm).toHaveBeenCalledTimes(1);
});

it.each([false, true])("keeps the reviewed device when the hardware recommendation flips (initial GPU: %s)", async hasGPU => {
  const check = vi.fn<ApiClient["trainingPreflight"]>(async (_, recipe) => preview(recipe, 1));
  const { create, confirm, updateWorkers } = await open(hasGPU, check);
  const device = hasGPU ? "gpu" : "cpu";
  const summary = hasGPU ? /GPU × 1/ : /CPU × 4/;
  await checked();
  fireEvent.click(button("Review and queue"));
  expect(screen.getByText(summary)).toBeVisible();

  await act(async () => {
    // A fresh GPU arrives, or the previous GPU's heartbeat expires.
    updateWorkers(true, hasGPU ? 60_000 : 1_000);
  });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)); });
  expect(check).toHaveBeenCalledTimes(1);
  expect(screen.getByText(summary)).toBeVisible();
  expect(button("Confirm and queue now")).toBeEnabled();

  fireEvent.click(button("Confirm and queue now"));
  await waitFor(() => expect(push).toHaveBeenCalledWith("/lab/training/created"));
  expect(create).toHaveBeenCalledWith("ws", expect.objectContaining({
    recipe: expect.objectContaining({ resources: expect.objectContaining({ device_type: device }) }),
  }));
  expect(confirm).toHaveBeenCalledWith("ws", "created", "confirm", { version: 4, recipe_digest: "digest" });
});

it("allows changing the reviewed device after returning to edit", async () => {
  const { check } = await open();
  await checked();
  fireEvent.click(button("Review and queue"));
  fireEvent.click(button("Edit settings"));
  expect(button("CPU")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(button("GPU"));
  expect(save()).toBeDisabled();
  await checked();
  expect(check.mock.calls.map(([, recipe]) => recipe.resources.device_type)).toEqual(["cpu", "gpu"]);
  expect(button("GPU")).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByText(/wait in the queue/)).toBeVisible();
});

it("rotates operation IDs on edits and advises refresh on a recipe conflict", async () => {
  const { create } = await open();
  create.mockRejectedValueOnce(new Error("disconnected")).mockRejectedValueOnce(new ApiError("Conflict", 409, "Conflict", { code: "training_conflict" }));
  await checked();
  fireEvent.click(save());
  await screen.findByText(/Submission could not be verified/);
  fireEvent.change(screen.getByRole("textbox", { name: "Job title" }), { target: { value: "Another" } });
  fireEvent.click(save());
  expect(await screen.findByText(/Refresh and check/)).toBeVisible();
  expect(save()).toBeDisabled();
  expect(create.mock.calls[0]?.[1].operation_id).not.toEqual(create.mock.calls[1]?.[1].operation_id);
});
