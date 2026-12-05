import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { OntologyExtraction } from "@multica/core/api/ontology-schema";
import { renderWithI18n } from "../test/i18n";
import { ChatOntology } from "./chat-ontology";

vi.mock("@multica/core/api", () => ({
  api: {
    getAgentOntology: vi.fn(),
    getChatOntology: vi.fn(),
    updateChatOntology: vi.fn(),
  },
}));

const extraction: OntologyExtraction = {
  id: "extraction",
  domain: "Annotation",
  stage: "building",
  revision: 15,
  dimensions: 4,
  materials: [],
  result: {},
};

async function openOntology(result: Record<string, unknown>) {
  vi.mocked(api.getAgentOntology).mockResolvedValue({ extraction_enabled: true, binding: { tools: {} } });
  vi.mocked(api.getChatOntology).mockResolvedValue(extraction);
  vi.mocked(api.updateChatOntology).mockResolvedValue({ extraction, result });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithI18n(
    <QueryClientProvider client={client}>
      <ChatOntology workspaceId="workspace" sessionId="chat" agentId="agent" running={false} />
    </QueryClientProvider>,
  );
  await userEvent.click(await screen.findByRole("button", { name: /Business ontology/ }));
}

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

it("shows manual cards and their details beyond the ten-card summary", async () => {
  const parents = Array.from({ length: 13 }, (_, index) => ({
    card_id: `parent-${index}`,
    kind: "c2_parent",
    target: `Child ${index}`,
    question: "Review the parent object",
    proposed_parent: `Parent ${index}`,
    reason: "Inferred from the object names",
    source: `Cluster C${index}`,
  }));
  const names = Array.from({ length: 6 }, (_, index) => ({
    card_id: `name-${index}`,
    kind: "c1_name",
    target: `Name ${index}`,
    question: "Provide an object name",
    reason: "The extracted name failed validation",
    source: `Cluster N${index}`,
  }));
  await openOntology({
    ok: true,
    asks_human: [],
    pending: { high_signal: parents.slice(0, 10).map(({ card_id, question }) => ({ card_id, question })), low_signal_count: 9 },
    manual_cards: [...parents, ...names],
  });

  const review = await screen.findByRole("combobox", { name: "Pending human review (19)" });
  expect(api.updateChatOntology).toHaveBeenCalledWith("chat", { action: "tasks", revision: 15, arguments: { include_manual: true } });
  await userEvent.selectOptions(review, "parent-12");
  expect(screen.getByText("Parent 12")).toBeVisible();
  expect(screen.getByText("Inferred from the object names")).toBeVisible();
  expect(screen.getByText("Cluster C12")).toBeVisible();

  await userEvent.selectOptions(review, "name-5");
  expect(screen.getByText("Provide an object name")).toBeVisible();
  expect(screen.getByText("The extracted name failed validation")).toBeVisible();
  expect(screen.getByText("Cluster N5")).toBeVisible();
});

it("reports an invalid review response while retaining the extraction panel", async () => {
  await openOntology({ ok: true, manual_cards: {} });
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not load extraction decisions.");
  expect(screen.getByRole("button", { name: /Business ontology/ })).toBeVisible();
});
