import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../test/i18n";
import { OntologyMaterialsPage } from "./ontology-materials-page";

import { NavigationProvider, type NavigationAdapter } from "../navigation";

vi.mock("@multica/core/paths", async (importOriginal) => {
  const paths = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...paths, useWorkspacePaths: () => paths.paths.workspace("test") };
});

const navigation: NavigationAdapter = {
  push: vi.fn(), replace: vi.fn(), back: vi.fn(), pathname: "/test/ontology",
  searchParams: new URLSearchParams(), hash: "", getShareableUrl: (path) => path,
};

vi.mock("./training-processes", () => ({ TrainingProcesses: () => <div data-testid="training-processes" /> }));
vi.mock("./ontology-role-bindings", () => ({ OntologyRoleBindings: () => <div data-testid="ontology-role-bindings" /> }));

vi.mock("./ontology-governance", () => ({ OntologyGovernance: () => <div data-testid="ontology-governance" /> }));

const mocks = vi.hoisted(() => ({ list: vi.fn(), revision: vi.fn(), create: vi.fn(), add: vi.fn(), extractions: vi.fn(), command: vi.fn(), start: vi.fn(), workspace: "ws" }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => mocks.workspace }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign((selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "owner" } }), { getState: () => ({ user: { id: "owner" } }) }),
}));
vi.mock("@multica/core/api", async importOriginal => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: {
    listOntologySourceMaterials: mocks.list,
    getOntologySourceMaterialRevision: mocks.revision,
    createOntologySourceMaterial: mocks.create,
    addOntologySourceMaterialRevision: mocks.add,
    listOntologyExtractions: mocks.extractions,
    createOntologyExtraction: mocks.start,
    commandOntologyExtraction: mocks.command,
    listMembers: vi.fn(async () => [{ user_id: "owner", role: "owner" }]),
  },
}));

const material = {
  id: "material", workspaceId: "ws", latestRevision: 2, name: "Repair procedure",
  materialType: "procedure", originalSource: "Maintainer handbook", sourceVersion: "2026-12",
  codeNature: "not_code", accessScope: "workspace", sha256: "a".repeat(64),
  createdBy: "owner", createdAt: "2026-12-01T00:00:00Z",
};
const snapshot = {
  ...material, materialId: material.id, revision: 2, projectResourceId: "", content: "Current procedure.",
};

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const result = renderWithI18n(<QueryClientProvider client={client}><NavigationProvider value={navigation}><OntologyMaterialsPage /></NavigationProvider></QueryClientProvider>);
  return { ...result, client };
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.workspace = "ws";
  mocks.list.mockResolvedValue({ items: [material], nextCursor: "" });
  mocks.extractions.mockResolvedValue([]);
  mocks.start.mockResolvedValue(null);
  mocks.command.mockResolvedValue(null);
  mocks.revision.mockImplementation(async (_ws: string, _id: string, revision: number) => ({ ...snapshot, revision, content: revision === 1 ? "Earlier procedure." : snapshot.content }));
});
afterEach(cleanup);

it("retrieves an earlier immutable snapshot without changing the latest version", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair procedure/ }));
  expect(await screen.findByText("Current procedure.")).toBeVisible();
  fireEvent.change(screen.getByRole("spinbutton", { name: "Version" }), { target: { value: "1" } });
  expect(await screen.findByText("Earlier procedure.")).toBeVisible();
  await waitFor(() => expect(mocks.revision).toHaveBeenCalledWith("ws", "material", 1));
  expect(mocks.add).not.toHaveBeenCalled();
});

it("preserves the exact draft and access scope after a failed append", async () => {
  mocks.list.mockResolvedValue({ items: [{ ...material, accessScope: "maintainers" }], nextCursor: "" });
  mocks.revision.mockResolvedValue({ ...snapshot, accessScope: "maintainers" });
  mocks.add.mockRejectedValue(new ApiError("Conflict", 409, "Conflict"));
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair procedure/ }));
  await screen.findByText("Current procedure.");
  fireEvent.click(screen.getByRole("button", { name: "Add version" }));
  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByLabelText("Access scope")).toHaveValue("maintainers");
  fireEvent.change(within(dialog).getByLabelText("Fixed snapshot content"), { target: { value: "Revised procedure." } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Save snapshot" }));
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("This material changed");
  expect(within(dialog).getByLabelText("Fixed snapshot content")).toHaveValue("Revised procedure.");
  expect(mocks.add).toHaveBeenCalledWith("ws", "material", expect.objectContaining({ expectedRevision: 2, accessScope: "maintainers", content: "Revised procedure." }));
  expect(dialog).toBeVisible();
});

it("does not request or reveal materials with an unknown access scope", async () => {
  mocks.list.mockResolvedValue({ items: [{ ...material, accessScope: "future_scope" }], nextCursor: "" });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair procedure/ }));
  expect(await screen.findByRole("alert")).toHaveTextContent("This snapshot is unavailable");
  expect(mocks.revision).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "Add version" })).toBeDisabled();
});

it("loads later material pages and clears the previous preview", async () => {
  mocks.list.mockImplementation(async (_ws: string, cursor: string) => cursor
    ? { items: [{ ...material, id: "next-material", name: "Next material" }], nextCursor: "" }
    : { items: [material], nextCursor: "next" });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair procedure/ }));
  await screen.findByText("Current procedure.");
  fireEvent.click(screen.getByRole("button", { name: "Next page" }));
  expect(await screen.findByRole("button", { name: /Next material/ })).toBeVisible();
  expect(mocks.list).toHaveBeenCalledWith("ws", "next");
  expect(screen.queryByText("Current procedure.")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Previous page" }));
  expect(await screen.findByRole("button", { name: /Repair procedure/ })).toBeVisible();
});
