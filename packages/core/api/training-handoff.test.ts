// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const workspace = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";
const hash = "a".repeat(64);
const handoff = {
  id: workspace, process_id: process, process_revision: 1, objective_digest: hash,
  stage: "data_preparation", g1_review_id: workspace, g1_approver_id: workspace,
  squad_id: workspace, extraction_id: workspace, ontology_version: 1, ontology_digest: hash,
  consumer_contract: "multica-ontology-role/v1", contract_digest: hash,
  recipient_role: { binding_id: workspace, revision: 1, agent_id: workspace, role: "Data preparation", consumer_digest: hash },
  recipient_user_id: workspace, asked_by: workspace, task_id: workspace, next_work: "Verify delivery",
  created_at: "2026-12-02T00:00:00Z", state: "offered", can_decide: true,
};
const client = new ApiClient("https://example.test");

function respond(item: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
    workspace_id: workspace, process_id: process, items: [item],
  }))));
}
afterEach(() => vi.unstubAllGlobals());

it("keeps unknown handoff stages read-only and rejects a different process", async () => {
  respond({ ...handoff, stage: "future" });
  await expect(client.listTrainingHandoffs(workspace, process)).resolves.toMatchObject({ items: [{ stage: "unknown", canDecide: false }] });
  respond({ ...handoff, process_id: workspace });
  await expect(client.listTrainingHandoffs(workspace, process)).rejects.toThrow("Invalid training handoff history");
  respond(handoff);
  await expect(client.listTrainingHandoffs(workspace, process)).resolves.toMatchObject({
    items: [{ state: "offered", canDecide: true, g1ReviewId: workspace }],
  });
});
