import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { emptyAssetMetadata, type AssetDetail } from "@multica/core/assets";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { DatasetTrainingDialog } from "./dataset-training-dialog";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ trainingJob: (id: string) => `/training/${id}` }) }));
vi.mock("../navigation", () => ({ AppLink: ({ children, href }: { children: React.ReactNode; href: string }) => <a href={href}>{children}</a> }));

const digest = "a".repeat(64);
function detail(versionId = "00000000-0000-4000-8000-000000000001", status: "approved" | "pending" = "approved"): AssetDetail {
  return {
    asset: { id: "00000000-0000-4000-8000-000000000010", workspaceId: "workspace-1", kind: "dataset", name: "Dataset", description: "", ownerId: "member-1", projectId: null, tags: [], archivedAt: null, createdAt: "2026-12-01", updatedAt: "2026-12-01" },
    version: { id: versionId, workspaceId: "workspace-1", assetId: "00000000-0000-4000-8000-000000000010", label: "v1", revision: 1, publicationStatus: "published", verificationStatus: "verified", reviewStatus: status, metadata: emptyAssetMetadata, sourceSummary: "Dataset files", manifestDigest: digest, verifiedAt: "2026-12-01", createdAt: "2026-12-01", publishedAt: "2026-12-01", filesManaged: true },
    locations: [], relations: [], datasetExport: { available: false, formats: [] },
  };
}

function mockApi() {
  const trainingPreflight = vi.fn(async (_wsId: string, recipe: unknown) => ({ normalized_recipe: recipe, recipe_digest: digest, dataset_manifest_digest: digest, split_manifest_digest: digest, warnings: ["no_online_worker"], errors: [], estimate: { gpu_memory_bytes: 8, cpu_count: 4, disk_bytes: 100, timeout_seconds: 60, matching_workers: 0 } }));
  const createDatasetTraining = vi.fn(async (_wsId: string, _assetId: string, versionId: string, _input: unknown) => ({ id: `job-${versionId}`, dataset_version_id: versionId, status: "proposed", version: 1, recipe: _input && typeof _input === "object" && "recipe" in _input ? (_input as { recipe: unknown }).recipe : null, recipe_digest: digest }));
  const trainingJobAction = vi.fn(async (_wsId: string, id: string) => ({ id, dataset_version_id: id, status: "queued", version: 2 }));
  setApiInstance({ trainingPreflight, createDatasetTraining, trainingJobAction } as unknown as ApiClient);
  return { trainingPreflight, createDatasetTraining, trainingJobAction };
}

function mount(input: AssetDetail) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const view = renderWithI18n(<QueryClientProvider client={client}><DatasetTrainingDialog detail={input} /></QueryClientProvider>);
  return { client, ...view };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("DatasetTrainingDialog", () => {
  it("only permits an approved published version and queues after a fresh preflight", async () => {
    const api = mockApi();
    const unapproved = mount(detail(undefined, "pending"));
    expect(screen.getByRole("button", { name: "Start training" })).toBeDisabled();
    expect(screen.getByText("Training requires a published, verified, approved dataset version.")).toBeVisible();
    unapproved.unmount();

    mount(detail());
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    const queue = screen.getByRole("button", { name: "Start training" });
    expect(queue).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(api.trainingPreflight).toHaveBeenCalledTimes(1));
    expect(await screen.findByText(/No online worker currently matches this recipe/)).toBeVisible();
    expect(queue).toBeEnabled();
    fireEvent.click(queue);
    await waitFor(() => expect(api.createDatasetTraining).toHaveBeenCalledTimes(1));
    expect(api.createDatasetTraining.mock.calls[0]?.[1]).toBe("00000000-0000-4000-8000-000000000010");
    expect(api.createDatasetTraining.mock.calls[0]?.[2]).toBe("00000000-0000-4000-8000-000000000001");
    expect(api.createDatasetTraining.mock.calls[0]?.[3]).toMatchObject({ auto_queue: false, recipe: { dataset_version_id: "00000000-0000-4000-8000-000000000001" } });
    fireEvent.click(await screen.findByRole("button", { name: "Confirm and queue now" }));
    await waitFor(() => expect(api.trainingJobAction).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole("button", { name: "Confirm and queue now" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Training proposal · job-/)).not.toBeInTheDocument();
    expect(screen.getByText(/Queued and waiting for an available worker\./)).toBeVisible();
    expect(screen.getByRole("link", { name: "Training jobs" })).toHaveAttribute("href", "/training/job-00000000-0000-4000-8000-000000000001");
    expect(api.trainingJobAction).toHaveBeenCalledTimes(1);
  });

  it("clears preflight when the selected version changes", async () => {
    const api = mockApi();
    const view = mount(detail());
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(api.trainingPreflight).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("button", { name: "Start training" })).toBeEnabled();

    view.rerender(<QueryClientProvider client={view.client}><DatasetTrainingDialog detail={detail("00000000-0000-4000-8000-000000000002")} /></QueryClientProvider>);
    await waitFor(() => expect(screen.getByRole("button", { name: "Start training" })).toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(api.trainingPreflight).toHaveBeenCalledTimes(2));
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    await waitFor(() => expect(api.createDatasetTraining).toHaveBeenCalledTimes(1));
    expect(api.createDatasetTraining.mock.calls[0]?.[2]).toBe("00000000-0000-4000-8000-000000000002");
  });

  it("shows confirm errors and keeps the proposed job available for retry", async () => {
    const api = mockApi();
    api.trainingJobAction.mockRejectedValueOnce(new Error("confirmation failed"));
    mount(detail());
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(api.trainingPreflight).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    await waitFor(() => expect(api.createDatasetTraining).toHaveBeenCalledTimes(1));
    fireEvent.click(await screen.findByRole("button", { name: "Confirm and queue now" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("confirmation failed");
    expect(screen.getByRole("button", { name: "Confirm and queue now" })).toBeEnabled();
  });

  it("resets the created proposal and confirmation state when recipe settings change", async () => {
    const api = mockApi();
    mount(detail());
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    fireEvent.click(screen.getByRole("button", { name: "Check settings" }));
    await waitFor(() => expect(api.trainingPreflight).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByRole("button", { name: "Start training" }));
    await waitFor(() => expect(api.createDatasetTraining).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("button", { name: "Confirm and queue now" })).toBeVisible();

    fireEvent.change(screen.getByRole("spinbutton", { name: "Epochs" }), { target: { value: "42" } });

    expect(screen.queryByRole("button", { name: "Confirm and queue now" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start training" })).toBeDisabled();
    expect(screen.queryByText(/Training proposal · job-/)).not.toBeInTheDocument();
  });
});
