import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { defaultTrainingRecipe, TrainingJobSchema } from "@multica/core/api/training-schemas";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { TrainingProposalCard } from "./training-proposal-card";

vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ trainingJob: (id: string) => `/training/${id}` }) }));
vi.mock("../navigation", () => ({ AppLink: ({ children, href }: { children: React.ReactNode; href: string }) => <a href={href}>{children}</a> }));

const jobId = "00000000-0000-4000-8000-000000000021";
const versionId = "00000000-0000-4000-8000-000000000022";
const recipeDigest = "b".repeat(64);
function makeJob(overrides: Record<string, unknown> = {}) {
  return TrainingJobSchema.parse({
    id: jobId,
    status: "proposed",
    version: 9,
    title: "Object detection",
    recipe: defaultTrainingRecipe(versionId),
    recipe_digest: recipeDigest,
    dataset_asset_id: "asset-1",
    dataset_version_id: versionId,
    dataset_manifest_digest: "a".repeat(64),
    dataset_name: "Road signs",
    dataset_version_label: "v4",
    dataset_classes: ["sign"],
    pending_cancel_proposal: null,
    ...overrides,
  });
}

function mount(job: ReturnType<typeof makeJob>) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const view = renderWithI18n(<QueryClientProvider client={client}><TrainingProposalCard workspaceId="workspace-1" job={job} /></QueryClientProvider>);
  return { client, ...view };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("TrainingProposalCard", () => {
  it("rechecks an allowed hyperparameter adjustment and confirms with both optimistic locks", async () => {
    const preflight = vi.fn(async (_wsId: string, recipe: unknown) => ({ normalized_recipe: recipe, recipe_digest: recipeDigest, dataset_manifest_digest: "a".repeat(64), split_manifest_digest: "c".repeat(64), warnings: [], errors: [], estimate: { gpu_memory_bytes: 1, cpu_count: 1, disk_bytes: 1, timeout_seconds: 60, matching_workers: 1 } }));
    const action = vi.fn(async () => makeJob({ status: "queued", version: 10 }));
    setApiInstance({ trainingPreflight: preflight, trainingJobAction: action } as unknown as ApiClient);
    mount(makeJob());

    fireEvent.change(screen.getByRole("spinbutton", { name: "Epochs" }), { target: { value: "120" } });
    const confirm = screen.getByRole("button", { name: "Confirm training" });
    expect(confirm).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(preflight).toHaveBeenCalledTimes(1));
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() => expect(action).toHaveBeenCalledTimes(1));
    expect(action).toHaveBeenCalledWith("workspace-1", jobId, "confirm", expect.objectContaining({ version: 9, recipe_digest: recipeDigest, recipe: expect.objectContaining({ hyperparameters: expect.objectContaining({ epochs: 120 }) }) }));
  });

  it("preflights a CPU recipe with the requested core count", async () => {
    const preflight = vi.fn(async (_wsId: string, recipe: unknown) => ({ normalized_recipe: recipe, recipe_digest: recipeDigest, dataset_manifest_digest: "a".repeat(64), split_manifest_digest: "c".repeat(64), warnings: [], errors: [], estimate: { gpu_memory_bytes: 0, cpu_count: 6, disk_bytes: 1, timeout_seconds: 60, matching_workers: 1 } }));
    setApiInstance({ trainingPreflight: preflight } as unknown as ApiClient);
    mount(makeJob());

    fireEvent.change(screen.getByRole("combobox", { name: "Compute device" }), { target: { value: "cpu" } });
    fireEvent.change(screen.getByRole("spinbutton", { name: "CPU" }), { target: { value: "6" } });
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));

    await waitFor(() => expect(preflight).toHaveBeenCalledTimes(1));
    expect(preflight.mock.calls[0]?.[1]).toMatchObject({ resources: { device_type: "cpu", gpu_count: 0, cpu_count: 6 } });
    expect(screen.getByText(/CPU threads 6/)).toBeVisible();
    expect(screen.getByText(/CPU training is supported/)).toBeVisible();
  });

  it("dismisses a proposal with its job version", async () => {
    const action = vi.fn(async () => makeJob({ status: "cancelled", version: 10 }));
    setApiInstance({ trainingJobAction: action } as unknown as ApiClient);
    mount(makeJob());
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(action).toHaveBeenCalledWith("workspace-1", jobId, "dismiss", { version: 9 }));
    expect(screen.queryByText(/Queued and waiting for an available worker\./)).not.toBeInTheDocument();
  });

  it("resets drafts when switching job ids with the same version and digest", async () => {
    setApiInstance({ trainingPreflight: vi.fn(async () => ({ normalized_recipe: defaultTrainingRecipe(versionId), recipe_digest: recipeDigest, dataset_manifest_digest: "a".repeat(64), split_manifest_digest: "c".repeat(64), warnings: [], errors: [], estimate: { gpu_memory_bytes: 1, cpu_count: 1, disk_bytes: 1, timeout_seconds: 60, matching_workers: 1 } })) } as unknown as ApiClient);
    const view = mount(makeJob());
    fireEvent.change(screen.getByRole("spinbutton", { name: "Epochs" }), { target: { value: "120" } });
    expect(screen.getByRole("spinbutton", { name: "Epochs" })).toHaveValue(120);

    view.rerender(<QueryClientProvider client={view.client}><TrainingProposalCard workspaceId="workspace-1" job={makeJob({ id: "00000000-0000-4000-8000-000000000023" })} /></QueryClientProvider>);

    await waitFor(() => expect(screen.getByRole("spinbutton", { name: "Epochs" })).toHaveValue(100));
  });

  it("confirms or rejects the pending cancellation proposal using its version", async () => {
    for (const choice of [
      { label: "Confirm cancellation", action: "confirm" },
      { label: "Reject cancellation", action: "reject" },
    ] as const) {
      cleanup();
      const decision = vi.fn(async () => makeJob({ status: choice.action === "confirm" ? "cancelling" : "queued", pending_cancel_proposal: null }));
      setApiInstance({ decideTrainingCancellation: decision } as unknown as ApiClient);
      mount(makeJob({ status: "queued", pending_cancel_proposal: { id: "proposal-1", reason: "worker maintenance", version: 4, proposed_by: "agent-1", created_at: "2026-12-23T00:00:00Z", job_id: jobId, status: "proposed" } }));
      fireEvent.click(screen.getByRole("button", { name: choice.label }));
      await waitFor(() => expect(decision).toHaveBeenCalledWith("workspace-1", jobId, "proposal-1", choice.action, 4));
    }
  });
});
