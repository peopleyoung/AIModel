import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { emptyAssetMetadata, type AssetDetail, type AssetTrainingRun } from "@multica/core/assets";
import { ApiError } from "@multica/core/api";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { AssetTrainingPanel } from "./asset-training";

const mocks = vi.hoisted(() => ({ caps: vi.fn(), approval: vi.fn(), runs: vi.fn(), authorize: vi.fn(), submit: vi.fn(), cancel: vi.fn(), reconcile: vi.fn(), assets: vi.fn(), evaluations: vi.fn() }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", async importOriginal => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...original, useWorkspacePaths: () => original.paths.workspace("ml") };
});
vi.mock("@multica/core/api", async importOriginal => ({ ...await importOriginal<typeof import("@multica/core/api")>(), api: {
  getAssetTrainingCapabilities: mocks.caps, getAssetTrainingApproval: mocks.approval, listAssetTrainingRuns: mocks.runs,
  setAssetTrainingApproval: mocks.authorize, submitAssetTraining: mocks.submit, cancelAssetTraining: mocks.cancel,
  reconcileProcessTrainingRun: mocks.reconcile,
  listAssets: mocks.assets, getAssetEvaluations: mocks.evaluations,
} }));
const digest = "a".repeat(64);
const detail: AssetDetail = {
  asset: { id: "a", workspaceId: "ws", kind: "dataset", name: "Fixed dataset", description: "", ownerId: "u", projectId: null, tags: [], archivedAt: null, createdAt: "2026-11-30", updatedAt: "2026-11-30" },
  version: { id: "v", workspaceId: "ws", assetId: "a", label: "v1", revision: 1, publicationStatus: "published", verificationStatus: "verified", reviewStatus: "unknown", metadata: emptyAssetMetadata, sourceSummary: "Synthetic input", manifestDigest: digest, verifiedAt: "2026-11-30", createdAt: "2026-11-30", publishedAt: "2026-11-30", filesManaged: true }, locations: [], relations: [],
};
const run: AssetTrainingRun = { id: "run", actorId: "u", runnerId: "test", state: "running", specDigest: digest, configSHA256: digest, codeSHA256: digest, environmentSHA256: digest,
  inputs: [{ role: "dataset", assetId: "a", versionId: "v", manifestDigest: digest, approvalId: "approval" }], outputAssetId: null, outputVersionId: null, errorCode: "", cancelReason: "", createdAt: "2026-11-30T00:00:00Z", finishedAt: null };
function authorized() { mocks.approval.mockResolvedValue({ approval: { id: "approval", versionId: "v", manifestDigest: digest, rationale: "Human permitted synthetic input", revokedAt: null } }); }
function enabled() { mocks.caps.mockResolvedValue({ enabled: true, runners: [{ id: "test", codeSHA256: digest, environmentSHA256: digest }] }); }
function mount(admin = true, input = detail, userId = "u") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const navigation: NavigationAdapter = { push: vi.fn(), replace: vi.fn(), back: vi.fn(), pathname: "/ml/assets/a", searchParams: new URLSearchParams(), hash: "", getShareableUrl: p => p };
  renderWithI18n(<QueryClientProvider client={client}><NavigationProvider value={navigation}><AssetTrainingPanel detail={input} admin={admin} userId={userId} /></NavigationProvider></QueryClientProvider>);
  return client;
}
beforeEach(() => {
  vi.clearAllMocks();mocks.caps.mockResolvedValue({ enabled: false, runners: [] });mocks.approval.mockResolvedValue({ approval: null });
  mocks.runs.mockResolvedValue({ items: [], nextCursor: "" });mocks.assets.mockResolvedValue({ items: [], nextCursor: "", appliedFilters: {} });mocks.evaluations.mockResolvedValue({ items: [] });
});
afterEach(() => cleanup());
describe("shared training UI", () => {
  it("explains disabled execution and has no runnable action", async () => {
    authorized();mount();
    expect(await screen.findByText(/Training is not enabled/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Start training" })).not.toBeInTheDocument();
  });
  it("requires an explicit admin rationale and retains errors in the dialog", async () => {
    mocks.authorize.mockRejectedValue(new ApiError("conflict", 409, "Conflict"));mount();
    fireEvent.click(await screen.findByRole("button", { name: "Authorize training" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/annotation review stays unchanged/)).toBeVisible();
    const button = within(dialog).getByRole("button", { name: "Authorize training" });expect(button).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText(/Authorization rationale/), { target: { value: "Human verified permission for training" } });
    fireEvent.click(button);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This version changed");
    expect(mocks.authorize).toHaveBeenCalledWith("ws", "a", "v", digest, true, "Human verified permission for training");
    expect(dialog).toBeVisible();
  });
  it("submits fixed inputs and reuses its token after a lost response", async () => {
    enabled();authorized();mocks.submit.mockRejectedValueOnce(new Error("lost response")).mockResolvedValueOnce(run);mount(false);
    fireEvent.click(await screen.findByRole("button", { name: "Start training" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Candidate model name"), { target: { value: "Candidate" } });
    fireEvent.change(within(dialog).getByLabelText("Training configuration (JSON object)"), { target: { value: "[]" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Start training" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Enter a JSON object");expect(mocks.submit).not.toHaveBeenCalled();
    fireEvent.change(within(dialog).getByLabelText("Training configuration (JSON object)"), { target: { value: '{"epochs":2}' } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Start training" }));
    await waitFor(() => expect(mocks.submit).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Start training" })).toBeEnabled());
    fireEvent.click(within(dialog).getByRole("button", { name: "Start training" }));
    await waitFor(() => expect(mocks.submit).toHaveBeenCalledTimes(2));
    expect(mocks.submit.mock.calls[0]?.[1]).toMatchObject({ dataset: { versionId: "v", manifestDigest: digest }, runnerId: "test", codeSHA256: digest, environmentSHA256: digest, config: { epochs: 2 }, outputName: "Candidate" });
    expect(mocks.submit.mock.calls[0]?.[2]).toBe(mocks.submit.mock.calls[1]?.[2]);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Authorize training" })).not.toBeInTheDocument();
  });
  it("retains cancelling state until the executor confirms stopping", async () => {
    mocks.runs.mockResolvedValue({ items: [run], nextCursor: "" });
    mocks.cancel.mockImplementation(async () => { mocks.runs.mockResolvedValue({ items: [{ ...run, state: "cancelling" }], nextCursor: "" }); });
    mount();
    expect(await screen.findByRole("link", { name: /Dataset · v/ })).toHaveAttribute("href", "/ml/assets/a?version=v");
    fireEvent.click(screen.getByRole("button", { name: "Cancel training" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("remains active until");fireEvent.click(within(dialog).getByRole("button", { name: "Cancel training" }));
    expect(await screen.findByText(/Awaiting cancellation acknowledgement/)).toBeVisible();
    expect(mocks.cancel).toHaveBeenCalledWith("ws", "run");
    expect(screen.queryByRole("button", { name: "Cancel training" })).not.toBeInTheDocument();
  });
  it("shows immutable provenance for members without cancellation rights", async () => {
    mocks.runs.mockResolvedValue({ items: [{ ...run, state: "succeeded", outputAssetId: "candidate", outputVersionId: "model-v" }], nextCursor: "" });mount(false, detail, "other");
    expect(await screen.findByRole("link", { name: "Open candidate model" })).toHaveAttribute("href", "/ml/assets/candidate?version=model-v");
    expect(screen.queryByRole("button", { name: "Cancel training" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("Fixed input and execution digests"));expect(screen.getByText("Configuration SHA-256")).toBeVisible();
  });
  it("checks the same uncertain job without making cancellation appear complete", async () => {
    const processContext: NonNullable<AssetTrainingRun["processContext"]> = {
      processId: "process", planDigest: digest, planReviewId: "review", g3ApproverId: "owner",
      inputApprovalId: "approval", inputApproverId: "owner", inputScopeDigest: digest,
      initiatingAgentId: "agent", initiatingTaskId: "task", initiatingOperationId: "intent",
      bindingId: "binding", bindingRevision: 1, ontologyDigest: digest, behaviorId: "train",
      connectorVersion: "multica.training.submit/v1", resources: { cpus: 2, memoryMiB: 2048, gpus: 0 },
      stopConditions: "Stop after two epochs.",
    };
    mocks.runs.mockResolvedValue({ items: [{ ...run, processContext, state: "cancelling", errorCode: "executor_result_unknown",
      externalJobId: "remote-job", executorState: "running", executorObservedAt: run.createdAt }], nextCursor: "" });
    mocks.reconcile.mockResolvedValue(undefined);
    mount();
    expect(await screen.findByText("The executor outcome is pending verification.")).toBeVisible();
    expect(screen.getByText(/Last verified executor state: Running/)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Check executor again" }));
    expect(await screen.findByText("Executor check queued")).toBeVisible();
    expect(mocks.reconcile).toHaveBeenCalledWith("ws", "run");
    expect(screen.getByText(/Awaiting cancellation acknowledgement/)).toBeVisible();
    expect(screen.queryByRole("link", { name: "Open candidate model" })).not.toBeInTheDocument();
  });
});
