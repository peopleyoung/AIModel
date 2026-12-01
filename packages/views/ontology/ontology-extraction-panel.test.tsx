import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { OntologyExtraction, OntologySourceMaterial } from "@multica/core/ontology";
import { renderWithI18n } from "../test/i18n";
import { OntologyExtractionPanel } from "./ontology-extraction-panel";

const mocks = vi.hoisted(() => ({ list: vi.fn(), start: vi.fn(), command: vi.fn() }));
vi.mock("@multica/core/api", async importOriginal => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { listOntologyExtractions: mocks.list, createOntologyExtraction: mocks.start, commandOntologyExtraction: mocks.command },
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
  stages: [], cards: [{ id: "card-1", revision: 1, inputDigest: "b".repeat(64), prompt: "Clarify the repair term.", expect: { type: "object" } }],
  artifacts: [], gaps: [], decisions: [], embedding: null,
};

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  renderWithI18n(<QueryClientProvider client={client}><OntologyExtractionPanel wsId="ws" materials={[material]} canMaintain={false} /></QueryClientProvider>);
  return client;
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.list.mockResolvedValue([]);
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
