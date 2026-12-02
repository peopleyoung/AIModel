import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { SupportedLocale } from "@multica/core/i18n";
import type { OntologyRoleBindingInput, OntologyRoleConsumer } from "@multica/core/ontology";
import { renderWithI18n } from "../test/i18n";
import { OntologyRoleBindings } from "./ontology-role-bindings";

const mocks = vi.hoisted(() => ({ bindings: vi.fn(), library: vi.fn(), squads: vi.fn(), agents: vi.fn(), members: vi.fn(), publication: vi.fn(), preview: vi.fn(), save: vi.fn() }));
vi.mock("@multica/core/api", async original => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { listOntologyRoleBindings: mocks.bindings, listOntologyPublicationLibrary: mocks.library, listSquads: mocks.squads, listAgents: mocks.agents, listSquadMembers: mocks.members, getOntologyPublication: mocks.publication, previewOntologyRoleBinding: mocks.preview, saveOntologyRoleBinding: mocks.save },
}));
const consumer: OntologyRoleConsumer = {
  contract: "multica-ontology-role/v1", workspaceId: "ws", squadId: "squad", agentId: "agent", extractionId: "ontology", version: 1,
  contentDigest: "a".repeat(64), contractDigest: "b".repeat(64), role: "Data review", modules: [], connectorVersions: [], compatible: true, executionEnabled: false,
  elements: [{ id: "model", file: "m1-object-model.yaml", section: "aggregates", name: "Model", label: "Model", digest: "c".repeat(64), data: { name: "Model" }, relations: [], capability: "definition", connector: "", capabilityGap: "" }],
};
function renderBindings(locale: SupportedLocale = "en") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={client}><OntologyRoleBindings wsId="ws" /></QueryClientProvider>, { locale });
}
async function configure() {
  fireEvent.click(await screen.findByRole("button", { name: "Configure binding" }));
  await screen.findByRole("option", { name: "Training squad" });
  fireEvent.change(screen.getByLabelText("Squad"), { target: { value: "squad" } });
  await screen.findByRole("option", { name: "Existing reviewer" });
  fireEvent.change(screen.getByLabelText("Existing member agent"), { target: { value: "agent" } });
  fireEvent.change(screen.getByLabelText("Published ontology"), { target: { value: "ontology" } });
  fireEvent.change(screen.getByLabelText("Role name"), { target: { value: "Data review" } });
  await waitFor(() => expect(screen.getByRole("button", { name: "Preview role definitions" })).toBeEnabled());
}
beforeEach(() => {
  mocks.bindings.mockResolvedValue({ items: [], canManage: true });
  mocks.library.mockResolvedValue({ items: [{ extractionId: "ontology", version: 1, name: "Training model" }], nextBefore: "" });
  mocks.squads.mockResolvedValue([{ id: "squad", name: "Training squad", leader_id: "leader" }]);
  mocks.agents.mockResolvedValue([{ id: "agent", name: "Existing reviewer" }, { id: "outsider", name: "Not in this squad" }]);
  mocks.members.mockResolvedValue([{ member_type: "agent", member_id: "agent" }]);
  mocks.publication.mockResolvedValue({ contentDigest: consumer.contentDigest, valid: true, elements: consumer.elements });
  mocks.preview.mockImplementation(async (_ws, input: OntologyRoleBindingInput) => ({ consumer: { ...consumer, role: input.role, modules: input.modules }, consumerDigest: "d".repeat(64), compatible: true }));
  mocks.save.mockRejectedValue(new Error("Conflict"));
});
afterEach(() => { cleanup(); vi.resetAllMocks(); });
it("shows read-only binding access without exposing a save action", async () => {
  mocks.bindings.mockResolvedValue({ items: [], canManage: false });
  renderBindings();
  expect(await screen.findByText("Workspace administrators manage role bindings.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Configure binding" })).not.toBeInTheDocument();
});
it("previews common definitions for an existing member and retains the failed draft and operation identity", async () => {
  renderBindings(); await configure();
  expect(screen.queryByRole("option", { name: "Not in this squad" })).not.toBeInTheDocument();
  expect(screen.getByRole("checkbox", { name: /Model/ })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: /Model/ })).toBeDisabled();
  const save = screen.getByRole("button", { name: "Save binding" });
  expect(save).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "Preview role definitions" }));
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  expect(screen.getByLabelText("Role name")).toHaveValue("Data review");
  await waitFor(() => expect(save).toBeEnabled()); fireEvent.click(save);
  await waitFor(() => expect(mocks.save).toHaveBeenCalledTimes(2));
  expect(mocks.save.mock.calls[1]?.[1]).toEqual(mocks.save.mock.calls[0]?.[1]);
  expect(mocks.save.mock.calls[0]?.[1]).toMatchObject({ squadId: "squad", agentId: "agent", extractionId: "ontology", version: 1, elementIds: ["model"], expectedRevision: 0 });
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.change(screen.getByLabelText("Role name"), { target: { value: "Changed role" } });
  expect(save).toBeDisabled();
});
it("saves only after previewing the selected named module", async () => {
  mocks.save.mockResolvedValue({ id: "saved-binding" });
  renderBindings(); await configure();
  fireEvent.click(screen.getByRole("button", { name: "Group selected definitions into a module" }));
  expect(screen.getByRole("button", { name: "Preview role definitions" })).toBeDisabled();
  fireEvent.change(screen.getByLabelText("Module name"), { target: { value: "Common model" } });
  fireEvent.click(screen.getByRole("button", { name: "Preview role definitions" }));
  const save = screen.getByRole("button", { name: "Save binding" });
  await waitFor(() => expect(save).toBeEnabled()); fireEvent.click(save);
  await waitFor(() => expect(screen.queryByLabelText("Role name")).not.toBeInTheDocument());
  expect(mocks.save).toHaveBeenCalledWith("ws", expect.objectContaining({ modules: [{ name: "Common model", elementIds: ["model"] }] }));
});
it.each<[SupportedLocale, string]>([["en", "Configure binding"], ["zh-Hans", "配置绑定"], ["fr", "Configurer une affectation"], ["ja", "関連付けを設定"], ["ko", "연결 설정"]])("uses localized binding controls in %s", async (locale, name) => {
  renderBindings(locale);
  expect(await screen.findByRole("button", { name })).toBeEnabled();
  expect(document.body.textContent).not.toContain("binding.");
});

it("requires preview again when a read-only behavior mapping changes", async () => {
  mocks.publication.mockResolvedValue({ contentDigest: consumer.contentDigest, valid: true, elements: [...consumer.elements,
    { ...consumer.elements[0], id: "query", name: "Find assets", label: "Find assets", section: "behaviors", data: { type: "query", writes: [] } },
    { ...consumer.elements[0], id: "write", name: "Publish assets", label: "Publish assets", section: "behaviors", data: { type: "command", writes: ["Asset"] } },
  ] });
  renderBindings(); await configure();
  fireEvent.click(screen.getByRole("checkbox", { name: /Find assets/ }));
  fireEvent.click(screen.getByRole("button", { name: "Preview role definitions" }));
  const save = screen.getByRole("button", { name: "Save binding" });
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.change(screen.getByLabelText("Tool mapping: Find assets"), { target: { value: "multica.assets.search/v1" } });
  expect(save).toBeDisabled();
  expect(screen.queryByLabelText("Tool mapping: Publish assets")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Preview role definitions" }));
  await waitFor(() => expect(save).toBeEnabled());
  expect(mocks.preview.mock.calls.at(-1)?.[1]).toMatchObject({ behaviorMappings: [{ behaviorId: "query", connectorVersion: "multica.assets.search/v1" }] });
});
