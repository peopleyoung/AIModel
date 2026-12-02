// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const workspace = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";
const deployment = "00000000-0000-4000-8000-000000000003";
const feedback = "00000000-0000-4000-8000-000000000004";
const operation = "00000000-0000-4000-8000-000000000005";
const digest = "a".repeat(64);
const date = "2026-12-01T10:00:00Z";
const record = {
  id: feedback, actor_id: workspace, operation_id: operation, content_digest: digest, revision: 1,
  basis: {
    deployment_id: deployment, external_id: "external-1", process_id: process, release_id: workspace, g5_review_id: workspace,
    acceptance_id: workspace, acceptance_digest: digest, model_version_id: workspace, model_manifest: digest,
    run_id: workspace, dataset_digest: digest, ontology_version: 1, ontology_digest: digest, objective_digest: digest,
  },
  access_scope: "workspace", kind: "opinion", state: "recorded", summary: "Check more samples", correction: "",
  review: "", corrected_by: "", signal_id: "", observed_at: date, created_at: date, material: null, candidate: null,
  can_correct: true,
};
const client = new ApiClient("https://example.test");

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(Response.json(body))));
}

it("rejects feedback from an unrelated process or an invalid source revision", async () => {
  respond({ deployment_id: deployment, items: [record] });
  await expect(client.listTrainingFeedback(workspace, process, deployment)).resolves.toMatchObject({ items: [{ id: feedback, canCorrect: true }] });

  for (const invalid of [
    { ...record, basis: { ...record.basis, process_id: workspace } },
    { ...record, material: { id: feedback, revision: 0 } },
  ]) {
    respond({ deployment_id: deployment, items: [invalid] });
    await expect(client.listTrainingFeedback(workspace, process, deployment)).rejects.toThrow("Invalid training feedback");
  }
});

it("disables actions for unknown states and rejects receipts for other operations", async () => {
  respond({ deployment_id: deployment, items: [{ ...record, kind: "future_kind", can_review: true }] });
  await expect(client.listTrainingFeedback(workspace, process, deployment)).resolves.toMatchObject({
    items: [{ kind: "unknown", state: "unknown", canCorrect: false, canReview: false }],
  });

  respond({ ...record, operation_id: workspace });
  await expect(client.writeTrainingFeedback(workspace, process, deployment, "", {
    action: "record", kind: "opinion", summary: record.summary, clientToken: operation,
  })).rejects.toThrow("Invalid training feedback receipt");
});
