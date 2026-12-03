import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { OntologyExtraction, OntologySourceMaterial } from "@multica/core/ontology";
import { renderWithI18n } from "../test/i18n";
import { OntologyExtractionPanel } from "./ontology-extraction-panel";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

vi.mock("@multica/core/paths", async (importOriginal) => {
  const paths = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...paths, useWorkspacePaths: () => paths.paths.workspace("test") };
});

const navigation: NavigationAdapter = {
  push: vi.fn(), replace: vi.fn(), back: vi.fn(), pathname: "/test/ontology",
  searchParams: new URLSearchParams(), hash: "", getShareableUrl: (path) => path,
};

const mocks = vi.hoisted(() => ({ list: vi.fn(), start: vi.fn(), command: vi.fn(), candidate: vi.fn(), history: vi.fn() }));
vi.mock("@multica/core/api", async importOriginal => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { listOntologyExtractions: mocks.list, createOntologyExtraction: mocks.start, commandOntologyExtraction: mocks.command, getOntologyCandidate: mocks.candidate, listOntologyCandidateRevisions: mocks.history },
}));

const material: OntologySourceMaterial = {
  id: "source-1", workspaceId: "ws", latestRevision: 2, name: "Repair procedure", materialType: "procedure",
  originalSource: "Handbook", sourceVersion: "2026-12", codeNature: "not_code", accessScope: "workspace",
  sha256: "a".repeat(64), createdBy: "member", createdAt: "2026-12-02T00:00:00Z", contentSummary: "",
};
const extraction: OntologyExtraction = {
  id: "run-1", workspaceId: "ws", taskId: "", buildId: "build-1", inputDigest: "b".repeat(64),
  sources: [{ materialId: material.id, revision: 1, sha256: "c".repeat(64) }], state: "waiting_for_answer",
  createdAt: material.createdAt, engineVersion: "0.9.8.4", metamodel: "nuwa-six-model-v1", errorCode: "",
  stages: [], cards: [{ id: "card-1", kind: "semantic", revision: 1, inputDigest: "b".repeat(64), prompt: "Clarify the repair term.", expect: { type: "object" } }],
  artifacts: [], gaps: [], decisions: [], embedding: null, reviewProposal: null,
};

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  renderWithI18n(<QueryClientProvider client={client}><NavigationProvider value={navigation}><OntologyExtractionPanel wsId="ws" materials={[material]} canMaintain={false} /></NavigationProvider></QueryClientProvider>);
  return client;
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.list.mockResolvedValue([]);
  mocks.candidate.mockResolvedValue({ candidate: null });
  mocks.history.mockResolvedValue({ items: [], nextBefore: 0 });
  mocks.start.mockRejectedValue(new Error("lost response"));
  mocks.command.mockResolvedValue(extraction);
});
afterEach(cleanup);

it("uses the original submission token after a lost response", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Start extraction" }));
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: "Start extraction" }));
  await waitFor(() => expect(mocks.start).toHaveBeenCalledTimes(2));
  expect(mocks.start.mock.calls[1]).toEqual(mocks.start.mock.calls[0]);
});

it("shows the durable embedding identity and requires gateway confirmation before cancellation", async () => {
  mocks.list.mockResolvedValue([{ ...extraction, state: "cancel_requested", cards: [], embedding: {
    id: "embedding-job-1", model: "semantic-r1", revision: "2026-12-01", inputDigest: "d".repeat(64), state: "running",
  } }]);
  mount();
  expect(await screen.findByText(/semantic-r1/)).toBeVisible();
  expect(screen.getByText(/embedding-job-1/)).toBeVisible();
  expect(screen.getByText(/2026-12-01/)).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("Cancellation requested");
  expect(screen.queryByRole("button", { name: "Cancel extraction" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Build candidate" })).not.toBeInTheDocument();
  expect(screen.getByText(/configured embedding gateway/)).toBeVisible();
});

it("treats a malformed submission response as failure", async () => {
  mocks.start.mockResolvedValue(null);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Start extraction" }));
  expect(await screen.findByRole("alert")).toBeVisible();
});

it("rejects JSON arrays before sending a structured answer", async () => {
  mocks.list.mockResolvedValue([extraction]);
  mount();
  fireEvent.change(await screen.findByLabelText("Structured answer (JSON)"), { target: { value: "[]" } });
  fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Source evidence" } });
  fireEvent.click(screen.getByRole("checkbox", { name: /source-1@1#/ }));
  fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Enter a valid JSON object.");
  expect(mocks.command).not.toHaveBeenCalled();
});

it("clears answer drafts when a different card revision arrives", async () => {
  mocks.list.mockResolvedValue([extraction]);
  const client = mount();
  fireEvent.change(await screen.findByLabelText("Structured answer (JSON)"), { target: { value: '{"term":"old draft"}' } });
  fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Old rationale" } });
  client.setQueryData(["ontology", "ws", "extractions"], [{ ...extraction, cards: [{ ...extraction.cards[0], revision: 2 }] }]);
  await waitFor(() => expect(screen.getByLabelText("Reason")).toHaveValue(""));
  expect(screen.getByLabelText("Structured answer (JSON)")).toHaveValue("{}");
});


it("requires human confirmation of the current answer before submission", async () => {
  const template = { digest: "d".repeat(64), approve: true, ledgers: { "names.jsonl": [{ name: "Repair order" }] }, resolutions: {} };
  mocks.list.mockResolvedValue([{ ...extraction, cards: [{ ...extraction.cards[0], kind: "human_review", expect: { type: "object", default: template } }] }]);
  mount();
  const button = await screen.findByRole("button", { name: "Confirm step" });
  expect(button).toBeDisabled();
  expect(screen.getByText(/does not publish the ontology/)).toBeVisible();
  fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Checked the fixed source." } });
  fireEvent.click(screen.getByRole("checkbox", { name: /source-1@1#/ }));
  expect(button).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "I reviewed these exact candidates and resolutions." }));
  fireEvent.change(screen.getByLabelText("Structured answer (JSON)"), { target: { value: JSON.stringify(template) } });
  expect(button).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "I reviewed these exact candidates and resolutions." }));
  fireEvent.click(button);
  await waitFor(() => expect(mocks.command).toHaveBeenCalledWith("ws", "run-1", "answer", expect.objectContaining({ answer: template })));
});

it("does not offer an answer form for an unknown card kind", async () => {
  mocks.list.mockResolvedValue([{ ...extraction, cards: [{ ...extraction.cards[0], kind: "unknown" }] }]);
  mount();
  await screen.findByRole("button", { name: "Cancel extraction" });
  expect(screen.queryByRole("button", { name: "Submit answer" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Confirm step" })).not.toBeInTheDocument();
});

it("shows completed candidate contents without enabling publication", async () => {
  mocks.list.mockResolvedValue([{ ...extraction, state: "candidate_ready", cards: [], artifacts: [
    { name: "m1-object-model.yaml", sha256: "d".repeat(64), content: "aggregates: RepairOrder" },
  ] }]);
  mount();
  expect(await screen.findByText("m1-object-model.yaml")).toBeVisible();
  fireEvent.click(screen.getByText("m1-object-model.yaml"));
  expect(screen.getByText("aggregates: RepairOrder")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Build candidate" })).not.toBeInTheDocument();
});
