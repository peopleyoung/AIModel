import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { TrainingRelease } from "@multica/core/ontology";
import { renderWithI18n } from "../test/i18n";
import { TrainingDeploymentPanel } from "./training-deployment";

const mocks = vi.hoisted(() => ({ list: vi.fn(), observe: vi.fn() }));
vi.mock("@multica/core/api", async original => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { listTrainingDeployments: mocks.list, observeTrainingDeployment: mocks.observe },
}));
afterEach(() => { cleanup(); vi.resetAllMocks(); });

it("recovers the original operation without offering a second submission", async () => {
  const release: TrainingRelease = {
    workspaceId: "ws", processId: "process", current: null, previous: null, reviews: [],
    state: "waiting", blockedReason: "g4_required", canEdit: false, canRequest: false,
  };
  const pending = {
    id: "original-deployment", state: "unknown", blockedReason: "connector_unreachable",
    plan: { workspaceId: "ws", processId: "process", target: { environment: "production", service: "detector" }, spec: { batches: [10, 100] } },
    coverage: 10, batchIndex: 0, externalId: "", observation: null,
  };
  const recovered = {
    ...pending, state: "ready", blockedReason: "", externalId: "provider-id",
    observation: { coverage: 10, observedAt: "2026-12-01T10:00:00Z", healthEvidence: "health-report-1" },
  };
  mocks.list.mockResolvedValue({ ...release, items: [pending], canObserve: true, canSubmit: false });
  mocks.observe.mockImplementation(async () => {
    mocks.list.mockResolvedValue({ ...release, items: [recovered], canObserve: true, canSubmit: false });
    return recovered;
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithI18n(<QueryClientProvider client={client}><TrainingDeploymentPanel release={release} disabled={false} /></QueryClientProvider>);
  const panel = await screen.findByRole("region", { name: "Production deployment" });
  const check = await within(panel).findByRole("button", { name: "Check service status" });
  expect(within(panel).getByRole("status")).toHaveTextContent("Result unconfirmed");
  fireEvent.click(check);
  expect(await within(panel).findByText("Service ready at this coverage")).toBeVisible();
  expect(within(panel).getByText("health-report-1")).toBeVisible();
  expect(mocks.observe).toHaveBeenCalledWith("ws", "process", "original-deployment");
  expect(within(panel).queryByRole("button", { name: "Submit deployment" })).toBeNull();
});
