import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithI18n } from "../test/i18n";
import { OntologyPublicationPanel } from "./ontology-publication-panel";
import type { SupportedLocale } from "@multica/core/i18n";
import type { OntologyCandidate, OntologyPublicationReview } from "@multica/core/ontology";
const mocks = vi.hoisted(() => ({ reviews: vi.fn(), versions: vi.fn(), prepare: vi.fn(), decide: vi.fn() }));
vi.mock("@multica/core/api", async original => ({ ...await original<typeof import("@multica/core/api")>(), api: { listOntologyPublicationReviews: mocks.reviews, listOntologyPublications: mocks.versions, requestOntologyPublication: mocks.prepare, decideOntologyPublication: mocks.decide } }));
const candidate: OntologyCandidate = { workspaceId: "ws", extractionId: "run", buildId: "build", inputDigest: "a".repeat(64), engineVersion: "fixed-engine", metamodel: "v6", revision: 2, latestRevision: 2, parentRevision: 1, digest: "b".repeat(64), createdAt: "2026-12-02T00:00:00Z", createdBy: "human", reason: "Reviewed", sources: [], decisions: [], artifacts: [], reviews: [], issues: [], elements: [], findings: [], validationState: "valid", eligibleForG0: true, g0Approved: false, published: false, executionEnabled: false, enforcedConstraints: [] };
const review: OntologyPublicationReview = { id: "review", workspaceId: "ws", extractionId: "run", checkpoint: "G0", action: "publish", contentDigest: "c".repeat(64), ontologyVersion: candidate.digest, connectorVersions: [], targetState: "published", scope: { workspaceId: "ws", extractionId: "run", sharing: "definitions_only" }, operationId: "operation", requestedBy: "human", policyRevision: 1, candidateRevision: 2, candidateDigest: candidate.digest, baseVersion: 0, changes: [], state: "pending", canDecide: true, waitingForReviewer: false, expiresAt: "2027-01-01T00:00:00Z", events: [{ sequence: 1, operationId: "operation", actorId: "human", origin: "human", state: "pending", reason: "Requested", createdAt: "2026-12-02T00:00:00Z" }] };
function renderPanel(disabled = false, locale: SupportedLocale = "en") { const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }); return renderWithI18n(<QueryClientProvider client={client}><OntologyPublicationPanel wsId="ws" extractionId="run" candidate={candidate} disabled={disabled} /></QueryClientProvider>, { locale }); }
beforeEach(() => { mocks.reviews.mockResolvedValue({ items: [review], nextBefore: "" }); mocks.versions.mockResolvedValue({ items: [], nextBefore: 0 }); });
afterEach(() => { cleanup(); vi.resetAllMocks(); });
it("requires an explicit reason and exact-content confirmation before publishing", async () => {
 mocks.decide.mockRejectedValue(new Error("Conflict"));
 renderPanel();
 const approve = await screen.findByRole("button", { name: "Approve and publish" });
 expect(approve).toBeDisabled();
 fireEvent.change(screen.getByLabelText("G0 decision reason"), { target: { value: "The domain owner checked definitions and impact." } });
 fireEvent.click(screen.getByRole("checkbox", { name: "I reviewed this exact candidate, differences and capability limits." }));
 fireEvent.click(approve);
 await waitFor(() => expect(mocks.decide).toHaveBeenCalledWith("ws", "run", "review", expect.objectContaining({ contentDigest: review.contentDigest, expectedEvent: 1, confirmed: true })));
 expect(await screen.findByRole("alert")).toBeInTheDocument();
 expect(screen.getByLabelText("G0 decision reason")).toHaveValue("The domain owner checked definitions and impact.");
});
it("blocks approval while the displayed candidate has unsaved edits", async () => {
 renderPanel(true);
 expect(await screen.findByRole("button", { name: "Approve and publish" })).toBeDisabled();
 expect(screen.getByRole("button", { name: "Request G0 review" })).toBeDisabled();
});

it.each([
 ["en", "Approve and publish"], ["zh-Hans", "通过并发布"], ["fr", "Approuver et publier"], ["ja", "承認して公開"], ["ko", "승인 및 게시"],
] as const)("exposes localized approval controls in %s", async (locale, label) => {
 renderPanel(false, locale);
 expect(await screen.findByRole("button", { name: label, exact: true })).toBeDisabled();
 expect(document.body.textContent).not.toContain("publication.");
});
