import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import { ApiClient } from "@multica/core/api/client";
import { trainingKeys } from "@multica/core/api/training-queries";
import { renderWithI18n } from "../test/i18n";
import { TrainingWorkersTab } from "./training-workers-tab";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
const member = vi.hoisted(() => ({ role: "admin" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => member }));

const worker = {
  id: "worker-1",
  workspace_id: "workspace-1",
  node_name: "gpu-worker",
  state: "active" as "active" | "draining" | "revoked",
  worker_version: "worker-1.0",
  labels: { zone: "lab" },
  hardware: { ordered_indices: [0], available_indices: [0], gpus: [{ index: 0, model: "GPU Model", memory_bytes: 16, free_memory_bytes: 8 }], p2p_matrix: [], host_memory_bytes: 0, disk_free_bytes: 0, p2p_summary: "1 GPU", pretrained_cache: ["yolo11n"], recent_error: "" },
  gpu_count: 1,
  max_parallel_jobs: 2,
  active_jobs: 1,
  token_generation: 1,
  protocol_version: 1,
  last_heartbeat_at: "2026-12-23T00:00:00Z",
  last_claim_at: null,
  registered_at: "2026-12-23T00:00:00Z",
  updated_at: "2026-12-23T00:00:00Z",
  revoked_at: null,
};

const configDefaults = {
  trainingWorkerOnboardingConfig: async () => ({ offlineBundlesAvailable: false, pretrainedWeightsAvailable: false }),
};

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  renderWithI18n(<QueryClientProvider client={client}><TrainingWorkersTab /></QueryClientProvider>);
  return client;
}

function closeTokenDialog(dialog: HTMLElement) {
  const close = within(dialog).getAllByText("Close").find(element => element.tagName === "BUTTON");
  if (!close) throw new Error("token dialog close button was not found");
  fireEvent.click(close);
}

afterEach(() => {
  member.role = "admin";
  cleanup();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("TrainingWorkersTab", () => {
  it("shows a one-time token and clears it when the dialog closes", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [worker] }));
    const registerTrainingWorker = vi.fn(async () => ({ worker, token: "registration-secret" }));
    const rotateTrainingWorkerToken = vi.fn(async () => ({ worker, token: "rotated-secret" }));
    setApiInstance({ ...configDefaults, listTrainingWorkers, listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })), registerTrainingWorker, rotateTrainingWorkerToken } as unknown as ApiClient);
    mount();

    fireEvent.change(screen.getByRole("textbox", { name: "Node name" }), { target: { value: "gpu-worker" } });
    fireEvent.click(screen.getByRole("button", { name: "Register worker" }));
    expect(await screen.findByText("registration-secret")).toBeVisible();
    const registrationDialog = await screen.findByRole("dialog", { name: "One-time worker token" });
    closeTokenDialog(registrationDialog);
    await waitFor(() => expect(screen.queryByText("registration-secret")).not.toBeInTheDocument());

    fireEvent.click(await screen.findByRole("button", { name: "Rotate token" }));
    expect(await screen.findByText("rotated-secret")).toBeVisible();
    const rotationDialog = await screen.findByRole("dialog", { name: "One-time worker token" });
    closeTokenDialog(rotationDialog);
    await waitFor(() => expect(screen.queryByText("rotated-secret")).not.toBeInTheDocument());
  });

  it("drains and resumes a worker with the shared drain endpoint action", async () => {
    const current = { ...worker };
    const listTrainingWorkers = vi.fn(async () => ({ items: [current] }));
    const trainingWorkerAction = vi.fn(async (_wsId: string, _workerId: string, action: string) => {
      current.state = action === "drain" ? "draining" : "active";
      return current;
    });
    setApiInstance({ ...configDefaults, listTrainingWorkers, listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })), trainingWorkerAction } as unknown as ApiClient);
    mount();

    fireEvent.click(await screen.findByRole("button", { name: "Drain" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Resume" })).toBeVisible());
    expect(trainingWorkerAction).toHaveBeenLastCalledWith("workspace-1", "worker-1", "drain");
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Drain" })).toBeVisible());
    expect(trainingWorkerAction).toHaveBeenLastCalledWith("workspace-1", "worker-1", "resume");
  });

  it("shows CPU worker capacity in the compute device column", async () => {
    const cpuWorker = { ...worker, id: "cpu-worker-1", node_name: "cpu-worker", gpu_count: 0, hardware: { ...worker.hardware, compute_type: "cpu", cpu_count: 8, ordered_indices: [], available_indices: [], gpus: [] } };
    setApiInstance({ ...configDefaults, listTrainingWorkers: vi.fn(async () => ({ items: [cpuWorker] })), listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })) } as unknown as ApiClient);
    mount();
    expect(await screen.findByText("8 CPU")).toBeVisible();
    expect(screen.getByRole("columnheader", { name: "Compute device" })).toBeVisible();
  });

  it("requires confirmation before revocation", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [worker] }));
    const trainingWorkerAction = vi.fn(async () => worker);
    setApiInstance({ ...configDefaults, listTrainingWorkers, listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })), trainingWorkerAction } as unknown as ApiClient);
    mount();

    fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Revoke this worker? Active work on it will be cancelled.")).toBeVisible();
    expect(trainingWorkerAction).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(trainingWorkerAction).toHaveBeenCalledWith("workspace-1", "worker-1", "revoke"));
  });

  it("copies a one-time token with the legacy copy command when the clipboard API is unavailable", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [worker] }));
    const registerTrainingWorker = vi.fn(async () => ({ worker, token: "fallback-secret" }));
    setApiInstance({ ...configDefaults, listTrainingWorkers, listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })), registerTrainingWorker } as unknown as ApiClient);
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    const execCommandDescriptor = Object.getOwnPropertyDescriptor(document, "execCommand");
    const execCommand = vi.fn(() => true);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
    Object.defineProperty(document, "execCommand", { configurable: true, value: execCommand });

    try {
      mount();
      fireEvent.change(screen.getByRole("textbox", { name: "Node name" }), { target: { value: "gpu-worker" } });
      fireEvent.click(screen.getByRole("button", { name: "Register worker" }));
      expect(await screen.findByText("fallback-secret")).toBeVisible();
      fireEvent.click(screen.getByRole("button", { name: "Copy token" }));

      expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
      expect(execCommand).toHaveBeenCalledWith("copy");
      expect(document.querySelector("textarea[readonly]")).toBeNull();
    } finally {
      if (clipboardDescriptor) Object.defineProperty(navigator, "clipboard", clipboardDescriptor);
      else Reflect.deleteProperty(navigator, "clipboard");
      if (execCommandDescriptor) Object.defineProperty(document, "execCommand", execCommandDescriptor);
      else Reflect.deleteProperty(document, "execCommand");
    }
  });

  it("hides rotation for revoked workers and blocks invalid slot counts", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [{ ...worker, state: "revoked" as const }] }));
    const registerTrainingWorker = vi.fn(async () => ({ worker, token: "unused-secret" }));
    const rotateTrainingWorkerToken = vi.fn(async () => ({ worker, token: "unused-rotation" }));
    setApiInstance({ ...configDefaults, listTrainingWorkers, listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })), registerTrainingWorker, rotateTrainingWorkerToken } as unknown as ApiClient);
    mount();

    expect(await screen.findByText("Revoked")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Rotate token" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Node name" }), { target: { value: "new-worker" } });
    fireEvent.change(screen.getByRole("spinbutton", { name: "Occupied slots" }), { target: { value: "65" } });
    expect(screen.getByRole("alert")).toHaveTextContent("Worker slots must be a whole number from 1 to 64.");
    expect(screen.getByRole("button", { name: "Register worker" })).toBeDisabled();
    expect(registerTrainingWorker).not.toHaveBeenCalled();
    expect(rotateTrainingWorkerToken).not.toHaveBeenCalled();
  });

  it("disables deletion during onboarding and token cleanup", async () => {
    const items = [
      { id: "pending", state: "pending" },
      { id: "running", state: "running" },
      { id: "cleanup", state: "cancelled", errorMessage: "token_revoke_pending" },
      { id: "unknown", state: "unknown" },
    ];
    setApiInstance(Object.assign(new ApiClient(""), configDefaults, {
      listTrainingWorkers: async () => ({ items: [] }),
      listTrainingWorkerOnboardings: async () => ({ items }),
    }));
    mount();
    const buttons = await screen.findAllByRole("button", { name: "Delete" });
    expect(buttons).toHaveLength(4);
    expect(screen.getByText("Wait for onboarding and token cleanup to finish.")).toBeVisible();
    for (const button of buttons) {
      expect(button).toBeDisabled();
      expect(button).toHaveAccessibleDescription("Wait for onboarding and token cleanup to finish.");
    }
  });

  it("confirms history deletion, retains failed attempts for retry and refreshes the empty list", async () => {
    const record = { id: "done", nodeName: "gpu-worker", state: "succeeded", mode: "command" };
    const list = vi.fn().mockResolvedValueOnce({ items: [record] }).mockResolvedValue({ items: [] });
    const remove = vi.fn().mockRejectedValueOnce(new Error("Cleanup in progress")).mockResolvedValue(undefined);
    setApiInstance(Object.assign(new ApiClient(""), configDefaults, {
      listTrainingWorkers: async () => ({ items: [worker] }),
      listTrainingWorkerOnboardings: list,
      deleteTrainingWorkerOnboarding: remove,
    }));
    const client = mount();
    const detailKey = trainingKeys.onboarding("workspace-1", record.id);
    client.setQueryData(detailKey, record);
    const history = screen.getByRole("region", { name: "Recent onboarding attempts" });
    const button = await within(history).findByRole("button", { name: "Delete" });
    expect(within(history).getByRole("heading")).toHaveTextContent("1");
    fireEvent.click(button);
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    fireEvent.click(button);
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("This only deletes the onboarding record. The worker and its token are unaffected.");
    expect(remove).not.toHaveBeenCalled();
    const confirm = within(dialog).getByRole("button", { name: "Delete" });
    fireEvent.click(confirm);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Cleanup in progress");
    expect(list).toHaveBeenCalledTimes(1);
    expect(button).toBeInTheDocument();
    expect(client.getQueryData(detailKey)).toEqual(record);
    fireEvent.click(confirm);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    expect(remove).toHaveBeenLastCalledWith("workspace-1", "done");
    expect(list).toHaveBeenCalledTimes(2);
    expect(client.getQueryData(detailKey)).toBeUndefined();
    expect(await within(history).findByText("No worker onboarding attempts yet.")).toBeVisible();
    expect(within(history).getByRole("heading")).toHaveTextContent("0");
    expect(screen.getByRole("button", { name: "gpu-worker" })).toBeVisible();
  });

  it("renders expired onboarding history, opens its status, and refreshes history when closed", async () => {
    const expired = {
      id: "onboarding-expired",
      workspaceId: "workspace-1",
      workerId: null,
      mode: "command",
      state: "pending",
      targetHost: "",
      targetPort: 0,
      nodeName: "edge-node",
      labels: {},
      maxParallelJobs: 1,
      hostDataDir: "/srv/aimodel/training",
      currentStep: "",
      steps: [],
      detectedHardware: { gpus: [], orderedIndices: [], availableIndices: [], p2pMatrix: [], hostMemoryBytes: 0, diskFreeBytes: 0, p2pSummary: "", pretrainedCache: [], recentError: "" },
      errorCode: "",
      errorMessage: "",
      bootstrapCodeExpiresAt: "2026-12-25T00:00:00Z",
      containerLogsTail: "",
      createdAt: "2026-12-24T23:45:00Z",
      updatedAt: "2026-12-24T23:45:00Z",
      finishedAt: "",
    };
    const listOnboardings = vi.fn(async () => ({ items: [expired] }));
    const getOnboarding = vi.fn(async () => expired);
    setApiInstance({
      ...configDefaults,
      listTrainingWorkers: vi.fn(async () => ({ items: [] })),
      listTrainingWorkerOnboardings: listOnboardings,
      getTrainingWorkerOnboarding: getOnboarding,
    } as unknown as ApiClient);
    mount();

    const history = await screen.findByRole("region", { name: "Recent onboarding attempts" });
    const viewStatus = await within(history).findByRole("button", { name: "View status" });
    expect(within(history).getByText(/Expired/)).toBeVisible();
    fireEvent.click(viewStatus);
    expect(await screen.findByText("This one-time install command is shown only when created and cannot be viewed again in this session.")).toBeVisible();
    expect(getOnboarding).toHaveBeenCalledWith("workspace-1", "onboarding-expired", expect.anything());
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(listOnboardings).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Close" })).not.toBeInTheDocument());
  });

  it("distinguishes command history entries that have no node name or target host", async () => {
    const unnamed = (id: string) => ({
      id,
      workspaceId: "workspace-1",
      workerId: null,
      mode: "command",
      state: "pending",
      targetHost: "",
      targetPort: 0,
      nodeName: "",
      labels: {},
      maxParallelJobs: 1,
      hostDataDir: "/srv/aimodel/training",
      currentStep: "",
      steps: [],
      detectedHardware: { gpus: [], orderedIndices: [], availableIndices: [], p2pMatrix: [], hostMemoryBytes: 0, diskFreeBytes: 0, p2pSummary: "", pretrainedCache: [], recentError: "" },
      errorCode: "",
      errorMessage: "",
      bootstrapCodeExpiresAt: null,
      containerLogsTail: "",
      createdAt: "2026-12-24T23:45:00Z",
      updatedAt: "2026-12-24T23:45:00Z",
      finishedAt: "",
    });
    setApiInstance({
      ...configDefaults,
      listTrainingWorkers: vi.fn(async () => ({ items: [] })),
      listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [unnamed("worker-a-1111"), unnamed("worker-b-2222")] })),
    } as unknown as ApiClient);
    mount();

    const history = await screen.findByRole("region", { name: "Recent onboarding attempts" });
    expect(await within(history).findByText("Waiting for target node · worker-a")).toBeVisible();
    expect(within(history).getByText("Waiting for target node · worker-b")).toBeVisible();
    expect(within(history).getAllByText(/Waiting for target node ·/)).toHaveLength(2);
  });

  it("updates a pending command to expired when its code reaches the expiry time", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-26T00:00:00Z"));
    const expiresAt = new Date(Date.now() + 1000).toISOString();
    const pending = {
      id: "onboarding-expiring",
      mode: "command",
      state: "pending",
      bootstrapCodeExpiresAt: expiresAt,
      createdAt: new Date(Date.now() - 60_000).toISOString(),
      nodeName: "edge-node",
      targetHost: "",
    };
    setApiInstance({
      ...configDefaults,
      listTrainingWorkers: vi.fn(async () => ({ items: [] })),
      listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [pending] })),
    } as unknown as ApiClient);
    mount();

    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    const history = screen.getByRole("region", { name: "Recent onboarding attempts" });
    expect(within(history).getByText(/Command line · Waiting for the target node/)).toBeVisible();

    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(within(history).getByText("Command line · Expired")).toBeVisible();
  });
});

it.each(["owner", "admin", "member"])("gates readiness and onboarding for %s", async role => {
  member.role = role;
  const config = vi.fn(async () => ({ offlineBundlesAvailable: true, pretrainedWeightsAvailable: false }));
  const history = vi.fn(async () => ({ items: [] }));
  setApiInstance({
    trainingWorkerOnboardingConfig: config,
    listTrainingWorkerOnboardings: history,
    listTrainingWorkers: async () => ({ items: [worker] }),
  } as unknown as ApiClient);
  mount();
  expect(await screen.findByText("gpu-worker")).toBeVisible();
  if (role === "member") {
    expect(config).not.toHaveBeenCalled();
    expect(history).not.toHaveBeenCalled();
    expect(screen.queryByText("Platform artifact availability")).toBeNull();
    expect(screen.queryByText("Register worker")).toBeNull();
  } else {
    const readiness = await screen.findByRole("region", { name: "Platform artifact availability" });
    expect(within(readiness).getByText("Available")).toBeVisible();
    expect(within(readiness).getByText("Not available")).toBeVisible();
    expect(config).toHaveBeenCalledTimes(1);
    expect(history).toHaveBeenCalledTimes(1);
  }
});
