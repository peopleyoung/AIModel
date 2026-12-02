import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { ontologyCandidateFiles, type OntologyCandidate } from "@multica/core/ontology";
import { ApiError } from "@multica/core/api";
import type { SupportedLocale } from "@multica/core/i18n";
import { renderWithI18n } from "../test/i18n";
import { OntologyCandidateReview } from "./ontology-candidate-review";

vi.mock("./ontology-publication-panel", () => ({ OntologyPublicationPanel: () => <div data-testid="publication-panel" /> }));

const mocks = vi.hoisted(() => ({ get: vi.fn(), create: vi.fn(), revise: vi.fn(), history: vi.fn(), source: vi.fn() }));
vi.mock("@multica/core/api", async original => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { getOntologyCandidate: mocks.get, createOntologyCandidate: mocks.create, reviseOntologyCandidate: mocks.revise, listOntologyCandidateRevisions: mocks.history, getOntologySourceMaterialRevision: mocks.source },
}));

const sourceId = "00000000-0000-4000-8000-000000000003";
const candidate: OntologyCandidate = {
  workspaceId: "ws", extractionId: "run", buildId: "build", inputDigest: "a".repeat(64),
  engineVersion: "0.9.8.4", metamodel: "nuwa-six-model-v1", revision: 1, parentRevision: 0, latestRevision: 1,
  digest: "b".repeat(64), createdBy: "reviewer", createdAt: "2026-12-02T00:00:00Z", reason: "Imported candidate.",
  sources: [{ materialId: sourceId, revision: 1, sha256: "c".repeat(64) }], decisions: [], reviews: [], issues: [],
  artifacts: ontologyCandidateFiles.map(name => ({ name, content: "model_type: rule", sha256: "d".repeat(64) })),
  elements: [{ id: "m3-rule-model.yaml#/rules/0", file: "m3-rule-model.yaml", section: "rules", name: "OwnerRequired", label: "Owner required", digest: "e".repeat(64), data: { name: "OwnerRequired", expr: "owner != null" }, relations: [], capability: "guidance", connector: "", capabilityGap: "connector_not_bound" }],
  findings: [{ code: "evidence_missing", file: "m3-rule-model.yaml", path: "", elementId: "m3-rule-model.yaml#/rules/0", reference: "" }],
  validationState: "blocked", eligibleForG0: false, g0Approved: false, published: false, executionEnabled: false, enforcedConstraints: ["source_access", "revision_match", "validation_gate"],
};

function renderReview(locale: SupportedLocale = "en") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={client}><OntologyCandidateReview wsId="ws" extractionId="run" /></QueryClientProvider>, { locale });
}
beforeEach(() => {
  mocks.get.mockResolvedValue({ candidate });
  mocks.history.mockResolvedValue({ items: [{ revision: 1, createdBy: "reviewer", createdAt: candidate.createdAt, reason: candidate.reason, digest: candidate.digest }], nextBefore: 0 });
});
afterEach(() => { cleanup(); vi.resetAllMocks(); });

it("binds a member review to the saved element and exact snapshot before saving a new revision", async () => {
  mocks.revise.mockResolvedValue({ ...candidate, revision: 2, latestRevision: 2 });
  renderReview();
  await screen.findByText("Owner required");
  const confirmation = screen.getByRole("checkbox", { name: "I reviewed this exact definition and evidence." });
  expect(confirmation).toBeDisabled();
  fireEvent.change(screen.getByLabelText("Review reason"), { target: { value: "The fixed procedure requires an owner." } });
  fireEvent.click(screen.getByRole("checkbox", { name: new RegExp(sourceId) }));
  fireEvent.click(confirmation);
  fireEvent.change(screen.getByLabelText("Revision reason"), { target: { value: "Review the owner rule." } });
  fireEvent.click(screen.getByRole("button", { name: "Save revision and validate" }));
  await waitFor(() => expect(mocks.revise).toHaveBeenCalledWith("ws", "run", expect.objectContaining({
    expectedRevision: 1, clientToken: expect.any(String), reason: "Review the owner rule.",
    reviews: [expect.objectContaining({ elementId: candidate.elements[0]!.id, elementDigest: "e".repeat(64), reviewed: true, evidence: [`${sourceId}@1#${"c".repeat(64)}`] })],
  })));
  expect(screen.getByText("Guidance rule")).toBeInTheDocument();
  expect(screen.getByText("No trusted connector is bound; this declaration cannot execute business operations.")).toBeInTheDocument();
});

it("allows authorized snapshot inspection on a read-only historical revision", async () => {
  mocks.get.mockImplementation(async (_ws: string, _id: string, revision?: number) => ({ candidate: { ...candidate, revision: revision ?? 2, latestRevision: 2 } }));
  mocks.history.mockResolvedValue({ items: [1, 2].map(revision => ({ revision, createdBy: "reviewer", createdAt: candidate.createdAt, reason: "Review history", digest: candidate.digest })), nextBefore: 0 });
  mocks.source.mockResolvedValue({ name: "Repair procedure", materialId: sourceId, revision: 1, sha256: "c".repeat(64), originalSource: "Handbook", sourceVersion: "fixed-revision", content: "An owner must be assigned." });
  renderReview();
  fireEvent.click(await screen.findByRole("button", { name: "Revision 1" }));
  await screen.findByText("Historical revisions are read-only.");
  expect(screen.queryByRole("button", { name: "Save revision and validate" })).not.toBeInTheDocument();
  const open = screen.getByRole("button", { name: "View source snapshot" });
  expect(open).toBeEnabled();
  fireEvent.click(open);
  expect(await screen.findByText("An owner must be assigned.")).toBeVisible();
  expect(mocks.source).toHaveBeenCalledWith("ws", sourceId, 1);
});

it("keeps the draft and original retry token after a failed save", async () => {
  mocks.revise.mockRejectedValueOnce(new Error("Response lost")).mockResolvedValueOnce({ ...candidate, revision: 2, latestRevision: 2 });
  renderReview();
  fireEvent.change(await screen.findByLabelText("Review reason"), { target: { value: "Draft reason to retain." } });
  fireEvent.change(screen.getByLabelText("Revision reason"), { target: { value: "Review the rule." } });
  fireEvent.click(screen.getByRole("button", { name: "Save revision and validate" }));
  await screen.findByRole("alert");
  expect(screen.getByLabelText("Review reason")).toHaveValue("Draft reason to retain.");
  fireEvent.click(screen.getByRole("button", { name: "Save revision and validate" }));
  await waitFor(() => expect(mocks.revise).toHaveBeenCalledTimes(2));
  expect(mocks.revise.mock.calls[1]).toEqual(mocks.revise.mock.calls[0]);
});

it("requires fresh confirmation when evidence or the review reason changes", async () => {
  renderReview();
  fireEvent.change(await screen.findByLabelText("Review reason"), { target: { value: "The fixed source supports this rule." } });
  fireEvent.click(screen.getByRole("checkbox", { name: new RegExp(sourceId) }));
  const confirmation = screen.getByRole("checkbox", { name: "I reviewed this exact definition and evidence." });
  fireEvent.click(confirmation);
  expect(confirmation).toBeChecked();
  fireEvent.change(screen.getByLabelText("Review reason"), { target: { value: "Changed interpretation." } });
  expect(confirmation).not.toBeChecked();
  fireEvent.click(confirmation);
  fireEvent.click(screen.getByRole("checkbox", { name: new RegExp(sourceId) }));
  expect(confirmation).not.toBeChecked();
  expect(confirmation).toBeDisabled();
  expect(screen.getByRole("button", { name: "Revision 1" })).toBeDisabled();
});

it("clears confirmation when candidate source text is edited", async () => {
  mocks.get.mockResolvedValue({ candidate: { ...candidate, reviews: [{ elementId: candidate.elements[0]!.id, elementDigest: "e".repeat(64), reviewed: true, evidence: [`${sourceId}@1#${"c".repeat(64)}`], decisionIds: [], reason: "Reviewed saved content." }] } });
  renderReview();
  const confirmation = await screen.findByRole("checkbox", { name: "I reviewed this exact definition and evidence." });
  expect(confirmation).toBeChecked();
  fireEvent.change(screen.getByLabelText("m3-rule-model.yaml"), { target: { value: "model_type: rule\nrules: []" } });
  expect(confirmation).not.toBeChecked();
  expect(confirmation).toBeDisabled();
  expect(screen.getByRole("status")).toHaveTextContent("Unsaved changes");
});

it("requires explicit creation and leaves a newer revision conflict draft intact", async () => {
  mocks.get.mockResolvedValue({ candidate: null });
  mocks.create.mockResolvedValue(candidate);
  mocks.revise.mockRejectedValue(new ApiError("changed", 409, "Conflict"));
  renderReview();
  const start = await screen.findByRole("button", { name: "Start review" });
  expect(mocks.create).not.toHaveBeenCalled();
  fireEvent.click(start);
  fireEvent.change(await screen.findByLabelText("Revision reason"), { target: { value: "Keep this draft." } });
  fireEvent.click(screen.getByRole("button", { name: "Save revision and validate" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("A newer revision exists");
  expect(screen.getByLabelText("Revision reason")).toHaveValue("Keep this draft.");
  expect(screen.getByRole("button", { name: "Discard draft and reload" })).toBeEnabled();
});

it("reports revoked snapshot access without showing source content", async () => {
  mocks.source.mockRejectedValue(new Error("Forbidden"));
  renderReview();
  fireEvent.click(await screen.findByRole("button", { name: "View source snapshot" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("The exact snapshot is unavailable or access has changed.");
});

it("does not enable writes for an unknown validation state", async () => {
  mocks.get.mockResolvedValue({ candidate: { ...candidate, validationState: "unknown", eligibleForG0: true } });
  renderReview();
  await screen.findByText("Unknown state; eligibility is not established.");
  expect(screen.queryByRole("button", { name: "Save revision and validate" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Record conflict or gap" })).toBeDisabled();
});

it.each([
  { locale: "zh-Hans", expected: "尚未绑定可信连接器，此声明不能执行实际业务操作。" },
  { locale: "fr", expected: "Aucun connecteur de confiance n’est lié ; cette déclaration ne peut exécuter aucune opération métier." },
  { locale: "ja", expected: "信頼されたコネクターが紐付いていないため、この宣言では業務操作を実行できません。" },
  { locale: "ko", expected: "신뢰할 수 있는 커넥터가 연결되지 않아 이 선언으로 업무 작업을 실행할 수 없습니다." },
] as const)("shows execution limitations in $locale", async ({ locale, expected }) => {
  renderReview(locale);
  expect(await screen.findByText(expected)).toBeVisible();
});


it("rechecks source permission on every explicit snapshot open", async () => {
  mocks.source.mockResolvedValueOnce({ name: "Repair procedure", materialId: sourceId, revision: 1, sha256: "c".repeat(64), originalSource: "Handbook", sourceVersion: "1", content: "Previously permitted source." }).mockRejectedValueOnce(new Error("Forbidden"));
  renderReview();
  const open = await screen.findByRole("button", { name: "View source snapshot" });
  fireEvent.click(open);
  await screen.findByText("Previously permitted source.");
  fireEvent.click(open);
  expect(await screen.findByRole("alert")).toHaveTextContent("The exact snapshot is unavailable or access has changed.");
  expect(screen.queryByText("Previously permitted source.")).not.toBeInTheDocument();
  expect(mocks.source).toHaveBeenCalledTimes(2);
});

it("refreshes the latest revision when returning from saved history", async () => {
  mocks.get.mockImplementation(async (_ws: string, _id: string, revision?: number) => ({ candidate: { ...candidate, revision: revision ?? (mocks.get.mock.calls.length > 1 ? 3 : 2), latestRevision: mocks.get.mock.calls.length > 1 ? 3 : 2 } }));
  renderReview();
  fireEvent.click(await screen.findByRole("button", { name: "Revision 1" }));
  await screen.findByText("Historical revisions are read-only.");
  fireEvent.click(screen.getByRole("button", { name: "Latest revision" }));
  await waitFor(() => expect(mocks.get).toHaveBeenCalledTimes(3));
  await screen.findByText("Revision 3");
});
