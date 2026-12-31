import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { setApiInstance, type ApiClient } from "@multica/core/api";
import { TrainingJobSchema, TrainingWorkerSchema, type TrainingJobFilters } from "@multica/core/api/training-schemas";
import { NavigationProvider } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { TrainingPage } from "./training-page";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", async importOriginal => {
  const real = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...real, useWorkspacePaths: () => real.paths.workspace("lab") };
});
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: "member" }) }));

const job = TrainingJobSchema.parse({ id: "job-id", workspace_id: "ws", title: "Field study", status: "running", dataset_task_type: "yolo_seg" });
const summary = { proposed: 7, active: 131, succeeded: 12, failed: 1 };
const list = { items: [job], summary, next_cursor: "second" };

function mount(listTrainingJobs: ApiClient["listTrainingJobs"], desktop = false) {
  const push = vi.fn();
  const adapter = {
    push, replace: vi.fn(), back: vi.fn(), pathname: "/lab/training", hash: "", searchParams: new URLSearchParams(),
    getShareableUrl: (path: string) => "https://app.example.test" + path, openInNewTab: desktop ? vi.fn() : undefined,
  };
  const listTrainingWorkers = vi.fn(async () => ({ items: [TrainingWorkerSchema.parse({
    id: "node", node_name: "CPU node", state: "active", last_heartbeat_at: new Date().toISOString(),
    hardware: { compute_type: "cpu", cpu_count: 8 }, max_parallel_jobs: 2, active_jobs: 1,
  })] }));
  setApiInstance({
    listTrainingJobs, listTrainingWorkers, getTrainingJob: vi.fn(async () => job),
    trainingMetrics: async () => ({ items: [], next_seq: 0 }), trainingLogs: async () => ({ items: [], next_seq: 0 }),
  } as unknown as ApiClient);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const page = (id?: string) => <QueryClientProvider client={client}>
    <NavigationProvider value={adapter}><TrainingPage jobId={id} /></NavigationProvider>
  </QueryClientProvider>;
  const view = renderWithI18n(page());
  return { push, listTrainingWorkers, detail: () => view.rerender(page(job.id)) };
}

afterEach(cleanup);

it.each([false, true])("opens deep links and navigates back via the platform adapter (desktop %s)", async desktop => {
  const { push, detail } = mount(async () => list, desktop);
  const prefix = desktop ? "https://app.example.test" : "";
  const link = await screen.findByRole("link", { name: /Field study/ });
  expect(link).toHaveAttribute("href", prefix + "/lab/training/job-id");
  fireEvent.click(link);
  expect(push).toHaveBeenCalledWith("/lab/training/job-id");
  detail();
  const back = await screen.findByRole("link", { name: "Back to training center" });
  expect(back).toHaveAttribute("href", prefix + "/lab/training");
  expect(screen.getAllByText("No data for this metric yet.")).toHaveLength(6);
  expect(screen.getByText(/producer merges box and mask/)).toBeVisible();
  fireEvent.click(back);
  expect(push).toHaveBeenCalledWith("/lab/training");
});

it("localizes the status filter and list row while preserving wire values", async () => {
  const completed = TrainingJobSchema.parse({ ...job, status: "succeeded", progress_stage: "publishing", total_epochs: 100 });
  mount(async () => ({ ...list, items: [completed] }));
  const row = await screen.findByRole("link", { name: /Field study/ });
  expect(row).toHaveTextContent("Succeeded");
  expect(row).toHaveTextContent("100/100");
  expect(row).not.toHaveTextContent(/publishing/i);
  expect(screen.getByRole("option", { name: "Running" })).toHaveValue("running");
});

it("moves focus with the arrow keys and shares the capacity query with the nodes tab", async () => {
  const { listTrainingWorkers } = mount(async () => list);
  const user = userEvent.setup();
  const jobs = await screen.findByRole("tab", { name: "Training jobs" });
  const nodes = screen.getByRole("tab", { name: "Compute nodes" });
  const capacity = await screen.findByRole("button", { name: /Online nodes 1 · CPU 8 · GPU 0 · Slots 1\/2/ });
  jobs.focus();
  await user.keyboard("{ArrowRight}");
  expect(nodes).toHaveFocus();
  expect(nodes).toHaveAttribute("aria-selected", "true");
  expect(await screen.findByText("CPU node")).toBeVisible();
  await user.keyboard("{ArrowLeft}");
  expect(jobs).toHaveAttribute("aria-selected", "true");
  fireEvent.click(capacity);
  expect(nodes).toHaveAttribute("aria-selected", "true");
  expect(listTrainingWorkers).toHaveBeenCalledTimes(1);
});

it("filters the entire workspace, toggles KPIs and clears the cursor on edits", async () => {
  const fetch = vi.fn(async (_ws: string, filters?: TrainingJobFilters) => {
    if (filters?.q) return { items: [], next_cursor: "", summary };
    if (filters?.cursor) return { ...list, items: [{ ...job, id: "other", title: "Next job" }], next_cursor: "" };
    return list;
  });
  mount(fetch);
  expect(await screen.findByRole("heading", { name: "Model training center" })).toBeVisible();
  await screen.findByText("Field study");
  const active = screen.getByRole("button", { name: /Running or queued/ });
  expect(active).toHaveTextContent("131");
  expect(active).toHaveAttribute("aria-pressed", "false");
  fireEvent.click(active);
  expect(active).toHaveAttribute("aria-pressed", "true");
  fireEvent.change(screen.getByRole("combobox", { name: "Compute device" }), { target: { value: "gpu" } });
  fireEvent.change(screen.getByRole("combobox", { name: "All sources" }), { target: { value: "agent" } });
  fireEvent.click(await screen.findByRole("button", { name: "Next page" }));
  expect(await screen.findByText("Next job")).toBeVisible();
  expect(fetch).toHaveBeenLastCalledWith("ws", expect.objectContaining({ status: "active", device_type: "gpu", created_by_type: "agent", cursor: "second", limit: 50 }));
  fireEvent.click(active);
  expect(active).toHaveAttribute("aria-pressed", "false");
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: " West " } });
  expect(await screen.findByText("No matching jobs.")).toBeVisible();
  expect(fetch.mock.calls.at(-1)?.[1]).toMatchObject({ q: "West", cursor: undefined, status: undefined });
  fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
  expect(await screen.findByText("Field study")).toBeVisible();
  expect(screen.getByRole("searchbox")).toHaveValue("");
});

it("keeps previous rows on a failed page load and retries that cursor", async () => {
  const fetch = vi.fn().mockResolvedValueOnce(list).mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValue({ ...list, next_cursor: "", items: [{ ...job, id: "b", title: "Recovered" }] });
  mount(fetch);
  expect(screen.getByRole("status")).toHaveTextContent("Loading...");
  fireEvent.click(await screen.findByRole("button", { name: "Next page" }));
  expect(screen.getByText("Loading next page...")).toBeVisible();
  const retry = await screen.findByRole("button", { name: "Retry" });
  expect(screen.getByText("Field study")).toBeVisible();
  fireEvent.click(retry);
  await waitFor(() => expect(screen.getByText("Recovered")).toBeVisible());
  expect(fetch).toHaveBeenLastCalledWith("ws", expect.objectContaining({ cursor: "second" }));
});

it("distinguishes a workspace without jobs from empty search results", async () => {
  mount(async () => ({ items: [], next_cursor: "", summary: null }));
  expect(await screen.findByText("No training jobs found.")).toBeVisible();
  expect(screen.queryByText("Clear filters")).toBeNull();
});
