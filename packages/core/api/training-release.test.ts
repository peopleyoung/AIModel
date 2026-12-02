// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const ws = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";
const release = "00000000-0000-4000-8000-000000000003";
const review = "00000000-0000-4000-8000-000000000004";
const digest = "a".repeat(64);
const date = "2026-12-01T10:00:00Z";
const plan = {
  workspace_id: ws, process_id: process, id: release, revision: 1, content_digest: digest,
  changed_by: ws, created_at: date, reason: "First production rollout",
  run_id: ws, acceptance_review_id: ws, acceptance_digest: digest, model_asset_id: ws,
  model_version_id: ws, model_manifest: digest, ontology_version: 1, ontology_digest: digest, objective_digest: digest,
  target: {
    environment: "production", service: "detector", connector_version: "test/v1", policy_digest: digest,
    credentials_ready: true, monitoring_ready: true, rollback_ready: true, validation_criteria: "Healthy for 5 minutes",
    rollback_model_manifest: digest, rollback_program_digest: digest, rollback_configuration_digest: digest,
  },
  spec: {
    target: "detector", program_digest: digest, configuration_digest: digest, batches: [10, 100],
    validation_policy: "healthy-for-5m", rollback_deployment: "previous", impact: "10% initial traffic",
    rollback_plan: "Restore previous deployment",
  },
};
const userDecision = { sequence: 1, actor_id: ws, operation_id: ws, origin: "human", state: "pending", reason: "Requested", created_at: date };
const pending = { id: review, state: "pending", evidence: plan, can_decide: true, expires_at: date, events: [userDecision] };
const view = { workspace_id: ws, process_id: process, state: "pending", current: plan, previous: null,
  reviews: [pending], blocked_reason: "g5_required", can_edit: true, can_request: false };
const client = new ApiClient("https://example.test");

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(Response.json(body))));
}

it("requires the matching release, ready target and latest human decision", async () => {
  respond(view);
  await expect(client.trainingRelease(ws, process)).resolves.toMatchObject({ state: "pending", reviews: [{ canDecide: true }] });

  respond({ ...view, blocked_reason: "future_blocker", reviews: [pending] });
  await expect(client.trainingRelease(ws, process)).resolves.toMatchObject({
    blockedReason: "unknown", canEdit: false, canRequest: false, reviews: [{ canDecide: false }],
  });
  respond({ ...view, state: "approved", blocked_reason: "", reviews: [] });
  await expect(client.trainingRelease(ws, process)).resolves.toMatchObject({ state: "unknown", canRequest: false });
  respond({ ...view, reviews: [{ ...pending, evidence: { ...plan, workspace_id: process } }] });
  await expect(client.trainingRelease(ws, process)).rejects.toThrow("Invalid training release");
  respond({ ...view, current: { ...plan, spec: { ...plan.spec, batches: [90, 10, 100] } } });
  await expect(client.trainingRelease(ws, process)).rejects.toThrow("Invalid training release");
});

it("rejects a review receipt with an unrelated operation identity", async () => {
  respond({ ...pending, state: "approved", events: [
    userDecision, { ...userDecision, sequence: 2, operation_id: process, state: "approved" },
  ] });
  await expect(client.decideTrainingRelease(ws, process, review, {
    action: "approve", contentDigest: digest, expectedEvent: 1, clientToken: release, reason: "Checked rollback", confirmed: true,
  })).rejects.toThrow("Invalid G5 decision");
});
