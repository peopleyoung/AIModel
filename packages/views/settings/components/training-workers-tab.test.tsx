import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { renderWithI18n } from "../../test/i18n";
import { TrainingWorkersTab } from "./training-workers-tab";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: "admin" }) }));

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
  cleanup();
  vi.restoreAllMocks();
});

describe("TrainingWorkersTab", () => {
  it("shows a one-time token and clears it when the dialog closes", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [worker] }));
    const registerTrainingWorker = vi.fn(async () => ({ worker, token: "registration-secret" }));
    const rotateTrainingWorkerToken = vi.fn(async () => ({ worker, token: "rotated-secret" }));
    setApiInstance({ listTrainingWorkers, registerTrainingWorker, rotateTrainingWorkerToken } as unknown as ApiClient);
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
    setApiInstance({ listTrainingWorkers, trainingWorkerAction } as unknown as ApiClient);
    mount();

    fireEvent.click(await screen.findByRole("button", { name: "Drain" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Resume" })).toBeVisible());
    expect(trainingWorkerAction).toHaveBeenLastCalledWith("workspace-1", "worker-1", "drain");
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Drain" })).toBeVisible());
    expect(trainingWorkerAction).toHaveBeenLastCalledWith("workspace-1", "worker-1", "resume");
  });

  it("requires confirmation before revocation", async () => {
    const listTrainingWorkers = vi.fn(async () => ({ items: [worker] }));
    const trainingWorkerAction = vi.fn(async () => worker);
    setApiInstance({ listTrainingWorkers, trainingWorkerAction } as unknown as ApiClient);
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
    setApiInstance({ listTrainingWorkers, registerTrainingWorker } as unknown as ApiClient);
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
    setApiInstance({ listTrainingWorkers, registerTrainingWorker, rotateTrainingWorkerToken } as unknown as ApiClient);
    mount();

    expect(await screen.findByText("revoked")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Rotate token" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Node name" }), { target: { value: "new-worker" } });
    fireEvent.change(screen.getByRole("spinbutton", { name: "Occupied slots" }), { target: { value: "65" } });
    expect(screen.getByRole("alert")).toHaveTextContent("Worker slots must be a whole number from 1 to 64.");
    expect(screen.getByRole("button", { name: "Register worker" })).toBeDisabled();
    expect(registerTrainingWorker).not.toHaveBeenCalled();
    expect(rotateTrainingWorkerToken).not.toHaveBeenCalled();
  });
});
