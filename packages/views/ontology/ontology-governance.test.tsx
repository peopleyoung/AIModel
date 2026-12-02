import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { renderWithI18n } from "../test/i18n";
import { OntologyGovernance } from "./ontology-governance";
const mocks = vi.hoisted(() => ({ policies: vi.fn(), save: vi.fn(), members: vi.fn(), library: vi.fn() }));
vi.mock("@multica/core/api", async original => ({ ...await original<typeof import("@multica/core/api")>(), api: { getStageReviewPolicies: mocks.policies, setStageReviewPolicy: mocks.save, listMembers: mocks.members, listOntologyPublicationLibrary: mocks.library } }));
function renderGovernance() { const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }); return renderWithI18n(<QueryClientProvider client={client}><OntologyGovernance wsId="ws" /></QueryClientProvider>); }
beforeEach(() => { mocks.library.mockResolvedValue({ items: [], nextBefore: "" }); mocks.members.mockResolvedValue([{ user_id: "person", name: "Domain reviewer", email: "reviewer@example.test" }]); mocks.policies.mockResolvedValue({ canManage: true, items: ["G0", "G1", "G2", "G3", "G4", "G5"].map(checkpoint => ({ checkpoint, revision: 1, reviewerIds: [], eligibleIds: [] })) }); });
afterEach(() => { cleanup(); vi.resetAllMocks(); });
it("uses the same eligible person independently across checkpoints and preserves failed selections", async () => {
 mocks.save.mockRejectedValue(new Error("conflict")); renderGovernance();
 fireEvent.click(screen.getByText("Stage review responsibility"));
 const gate = await screen.findByRole("group", { name: "G2" });
 const checkbox = within(gate).getByRole("checkbox", { name: /Domain reviewer/ });
 fireEvent.click(checkbox); fireEvent.click(within(gate).getByRole("button", { name: "Save reviewers" }));
 await waitFor(() => expect(mocks.save).toHaveBeenCalledWith("ws", "G2", 1, ["person"]));
 expect(await within(gate).findByRole("alert")).toBeInTheDocument(); expect(checkbox).toBeChecked();
 expect(within(screen.getByRole("group", { name: "G0" })).getByRole("checkbox")).not.toBeChecked();
});
it("keeps policy editing unavailable without management permission", async () => {
 mocks.policies.mockResolvedValue({ canManage: false, items: [{ checkpoint: "G0", revision: 1, reviewerIds: ["person"], eligibleIds: ["person"] }] }); renderGovernance(); fireEvent.click(screen.getByText("Stage review responsibility"));
 const gate = await screen.findByRole("group", { name: "G0" }); expect(within(gate).getByRole("checkbox")).toBeDisabled(); expect(screen.queryByRole("button", { name: "Save reviewers" })).not.toBeInTheDocument();
});
