import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { emptyAssetMetadata } from "@multica/core/assets";
import type { TrainingDataset, TrainingDatasetRevision, TrainingDatasetReview } from "@multica/core/ontology";
import { renderWithI18n } from "../test/i18n";
import { TrainingDatasetPanel } from "./training-dataset";
const mocks = vi.hoisted(() => ({ get: vi.fn(), history: vi.fn(), reviews: vi.fn(), decide: vi.fn(), request: vi.fn(), save: vi.fn(), assets: vi.fn(), versions: vi.fn() }));
vi.mock("@multica/core/api", async original => ({ ...await original<typeof import("@multica/core/api")>(), api: { getTrainingDataset: mocks.get, listTrainingDatasetHistory: mocks.history, listTrainingDatasetReviews: mocks.reviews, decideTrainingDatasetReview: mocks.decide, requestTrainingDatasetReview: mocks.request, saveTrainingDataset: mocks.save, listAssets: mocks.assets, listAssetVersions: mocks.versions } }));
const reference = { versionId: "version", manifestDigest: "a".repeat(64) };
const inventory = { lineage: [], role: "dataset" as const, assetId: "asset", ...reference, files: [{ id: "file", relativePath: "train.bin", role: "data", sizeBytes: 4, sha256: "b".repeat(64), contentType: "" }], publicationStatus: "published", verificationStatus: "verified", reviewStatus: "unknown", trainingAuthorized: false, importReceipt: "not_supplied", metadata: { ...emptyAssetMetadata, classes: ["defect"] }, reviewManifest: { schema: "multica-dataset-review/v1", classes: ["defect"], samples: [{ path: "train.bin", state: "negative", split: "train", annotations: [] }] } };
const revision: TrainingDatasetRevision = { revision: 1, objectiveDigest: "c".repeat(64), input: { dataset: reference, baseModel: undefined, evaluation: undefined, delivery: { revision: "export-1", evidence: "Manually retrieved latest human corrections", latestConfirmed: true, pendingChanges: false }, expectedRevision: 0, clientToken: "operation", reason: "Reviewed export" }, inputs: [inventory], contentDigest: "d".repeat(64), deliveredBy: "owner", deliveredAt: "2026-12-02T00:00:00Z" };
const review: TrainingDatasetReview = { id: "review", workspaceId: "ws", processId: "process", createdAt: "2026-12-02T00:00:00Z", state: "pending", contentDigest: revision.contentDigest, canDecide: true, waitingForReviewer: false, expiresAt: "2026-12-20T00:00:00Z", evidence: revision, events: [{ sequence: 1, operationId: "operation", actorId: "owner", origin: "human", state: "pending", reason: "G2 requested", createdAt: revision.deliveredAt }] };
const data: TrainingDataset = { workspaceId: "ws", processId: "process", current: revision, inputs: [inventory], checks: [], reviews: [review], state: "pending", canEdit: true, canRequest: false, blockedReason: "" };
beforeEach(() => { mocks.get.mockResolvedValue(data); mocks.history.mockResolvedValue({ items: [], nextBefore: 0 }); mocks.reviews.mockResolvedValue({ items: [], nextBefore: "" }); mocks.decide.mockRejectedValue(new Error("Response lost")); mocks.save.mockRejectedValue(new Error("Response lost")); mocks.assets.mockResolvedValue({ items: [{ asset: { id: "asset", name: "Repair images" } }], nextCursor: "" }); mocks.versions.mockResolvedValue({ items: [{ id: "version", label: "v1", manifestDigest: reference.manifestDigest }], nextCursor: "" }); });
afterEach(() => { cleanup(); vi.resetAllMocks(); });
function mount(locale: "en" | "zh-Hans" = "en") { const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }); renderWithI18n(<QueryClientProvider client={client}><TrainingDatasetPanel wsId="ws" processId="process" /></QueryClientProvider>, { locale }); return client; }
it("requires exact G2 confirmation and preserves decision identity after a lost response", async () => {
 mount(); const approve = await screen.findByRole("button", { name: "Approve and freeze data" }); expect(approve).toBeDisabled();
 fireEvent.change(screen.getByLabelText("G2 decision reason"), { target: { value: "Verified latest export and fixed content" } });
 fireEvent.click(screen.getByRole("checkbox", { name: /I confirm the exact input versions/ }));
 fireEvent.click(approve); await screen.findByRole("alert"); await waitFor(() => expect(approve).toBeEnabled()); fireEvent.click(approve);
 await waitFor(() => expect(mocks.decide).toHaveBeenCalledTimes(2)); expect(mocks.decide.mock.calls[1]).toEqual(mocks.decide.mock.calls[0]);
 expect(mocks.decide.mock.calls[0]?.[3]).toMatchObject({ action: "approve", contentDigest: revision.contentDigest, expectedEvent: 1, confirmed: true });
 fireEvent.change(screen.getByLabelText("G2 decision reason"), { target: { value: "Changed reason" } }); expect(approve).toBeDisabled();
 expect(screen.getAllByText("Not authorized").length).toBeGreaterThan(0);
});
it("displays scoped data blockers and keeps approval unavailable", async () => {
 mocks.get.mockResolvedValue({ ...data, state: "waiting", blockedReason: "data_checks_failed", checks: [{ code: "leakage", role: "dataset", path: "train.bin" }] }); mount();
 expect(await screen.findByText(/Identical content appears in both training and evaluation/)).toHaveTextContent("train.bin");
 expect(screen.queryByRole("button", { name: "Approve and freeze data" })).not.toBeInTheDocument(); expect(screen.getByRole("button", { name: "Request G2 review" })).toBeDisabled();
});
it("shows Chinese G2 evidence, confirmation and recovery controls", async () => {
 mount("zh-Hans"); expect(await screen.findByRole("button", { name: "批准并冻结数据" })).toBeDisabled();
 expect(screen.getByRole("checkbox", { name: /我确认以上确切输入版本/ })).toBeInTheDocument(); expect(screen.getByRole("button", { name: "刷新数据检查" })).toBeInTheDocument();
});
it("pages earlier reviews from the persisted review timestamp rather than its first event", async () => {
 const reviews = Array.from({ length: 26 }, (_, index) => ({ ...review, id: `review-${index}`, createdAt: `2026-12-02T00:${String(index).padStart(2, "0")}:00Z` }));
 mocks.get.mockResolvedValue({ ...data, reviews }); mocks.reviews.mockResolvedValue({ items: [], nextBefore: "" }); mount();
 fireEvent.click(await screen.findByText("Older G2 reviews"));
 fireEvent.click(screen.getByRole("button", { name: "Next page" }));
 await waitFor(() => expect(mocks.reviews).toHaveBeenCalledWith("ws", "process", `${reviews.at(-1)?.createdAt}|${reviews.at(-1)?.id}`));
});
it("preserves a manual delivery draft and idempotency token on failed save", async () => {
 mount(); fireEvent.click(await screen.findByRole("button", { name: "Select data and record delivery" }));
 fireEvent.change(screen.getByLabelText("Revision reason"), { target: { value: "New checked delivery" } });
 fireEvent.click(screen.getByRole("checkbox", { name: /I have obtained the latest human-reviewed export/ }));
 const save = screen.getByRole("button", { name: "Save data revision" }); fireEvent.click(save); await screen.findByRole("alert"); await waitFor(() => expect(save).toBeEnabled()); fireEvent.click(save);
 await waitFor(() => expect(mocks.save).toHaveBeenCalledTimes(2)); expect(mocks.save.mock.calls[1]).toEqual(mocks.save.mock.calls[0]);
 expect(mocks.save.mock.calls[0]?.[2]).toMatchObject({ expectedRevision: 1, dataset: reference, delivery: { latestConfirmed: true } });
 expect(screen.getByLabelText("Revision reason")).toHaveValue("New checked delivery");
});
