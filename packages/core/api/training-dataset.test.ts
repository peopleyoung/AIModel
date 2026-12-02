// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
const ws = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";
afterEach(() => vi.unstubAllGlobals());
function respond(value: unknown) { const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify(value), { status: 200 }))); vi.stubGlobal("fetch", fetch); return fetch; }
it("rejects malformed and foreign G2 responses and keeps unknown states read-only", async () => {
 const client = new ApiClient("https://example.test");
 respond({ workspace_id: ws, process_id: process, state: "future_state", current: null, inputs: [], checks: [], reviews: [], can_edit: true, can_request: true, blocked_reason: "" });
 expect(await client.getTrainingDataset(ws, process)).toMatchObject({ state: "unknown", canEdit: false, canRequest: false });
 respond({ workspace_id: process, process_id: process, state: "ready", current: null, inputs: [], checks: [], reviews: [], can_edit: true, can_request: true, blocked_reason: "" });
 expect(await client.getTrainingDataset(ws, process)).toBeNull();
 respond({ state: "frozen", can_edit: true });
 expect(await client.getTrainingDataset(ws, process)).toBeNull();
});
const hash = "a".repeat(64);
const ref = { version_id: ws, manifest_digest: hash };
const wireInput = { dataset: ref, delivery: { revision: "human-1", evidence: "Latest checked manual export", latest_confirmed: true, pending_changes: false }, expected_revision: 0, client_token: process, reason: "Fix reviewed data" };
const inventory = { role: "dataset", asset_id: ws, version_id: ws, manifest_digest: hash, files: [{ id: ws, relative_path: "sample.bin", role: "data", size_bytes: 5, sha256: hash, content_type: "" }], publication_status: "published", verification_status: "verified", review_status: "unknown", training_authorized: false, import_receipt: "not_supplied", metadata: { classes: ["defect"], task_type: "classification" }, review_manifest: { schema: "multica-dataset-review/v1", classes: ["defect"], samples: [{ path: "sample.bin", split: "train", state: "negative", annotations: [] }] } };
const current = { revision: 1, objective_digest: hash, input: wireInput, inputs: [inventory], content_digest: hash, delivered_by: ws, delivered_at: "2026-12-02T00:00:00Z" };
const payload = { workspace_id: ws, process_id: process, current, inputs: [inventory], checks: [], reviews: [], state: "ready", can_edit: true, can_request: true, blocked_reason: "" };
const pending = { id: ws, workspace_id: ws, process_id: process, created_at: current.delivered_at, state: "pending", content_digest: hash, can_decide: true, waiting_for_reviewer: false, expires_at: "2026-12-20T00:00:00Z", evidence: current, events: [{ sequence: 1, operation_id: process, actor_id: ws, origin: "human", state: "pending", reason: "Requested", created_at: current.delivered_at }] };
it("binds manual deliveries to exact version manifests and parses fixed files and independent evidence", async () => {
 const fetch = respond(payload); const client = new ApiClient("https://example.test");
 const input = { dataset: { versionId: ws, manifestDigest: hash }, baseModel: undefined, evaluation: undefined, delivery: { revision: "human-1", evidence: "Latest checked manual export", latestConfirmed: true, pendingChanges: false }, expectedRevision: 0, clientToken: process, reason: "Fix reviewed data" };
 const saved = await client.saveTrainingDataset(ws, process, input);
 expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual(wireInput);
 expect(saved).toMatchObject({ canRequest: true, current: { deliveredBy: ws, inputs: [{ files: [{ relativePath: "sample.bin", sha256: hash }], reviewStatus: "unknown", trainingAuthorized: false }] } });
 respond({ ...payload, checks: [{ code: "future_check", role: "dataset", path: "sample.bin" }], can_request: true });
 expect(await client.getTrainingDataset(ws, process)).toMatchObject({ canRequest: false });
 respond({ ...payload, reviews: [{ ...pending, process_id: ws }] }); expect(await client.getTrainingDataset(ws, process)).toBeNull();
});
it("rejects mismatched review evidence and decision identities", async () => {
 const client = new ApiClient("https://example.test"); const request = { expectedRevision: 1, contentDigest: hash, clientToken: ws };
 respond(pending); expect(await client.requestTrainingDatasetReview(ws, process, request)).toMatchObject({ canDecide: true, evidence: { contentDigest: hash } });
 respond({ ...pending, evidence: { ...current, content_digest: "b".repeat(64) } }); expect(await client.requestTrainingDatasetReview(ws, process, request)).toBeNull();
 respond({ ...pending, id: process }); expect(await client.decideTrainingDatasetReview(ws, process, ws, { action: "approve", contentDigest: hash, expectedEvent: 1, clientToken: ws, reason: "Reviewed", confirmed: true })).toBeNull();
 respond({ ...pending, state: "future_state", events: [{ ...pending.events[0], state: "future_state" }] }); expect(await client.requestTrainingDatasetReview(ws, process, request)).toMatchObject({ state: "unknown", canDecide: false });
 respond({ items: [current], next_before: 0 }); expect(await client.listTrainingDatasetHistory(ws, process)).toMatchObject({ items: [{ input: { dataset: { versionId: ws } } }] });
 respond({ items: [{ ...current, input: {} }] }); expect(await client.listTrainingDatasetHistory(ws, process)).toBeNull();
});
it("blocks G2 actions on future inventory contracts even when server flags are true", async () => {
 const client = new ApiClient("https://example.test");
 const future = { ...inventory, verification_status: "future_verified" };
 respond({ ...payload, inputs: [future] }); expect(await client.getTrainingDataset(ws, process)).toMatchObject({ canRequest: false });
 respond({ ...pending, evidence: { ...current, inputs: [{ ...inventory, review_manifest: { ...inventory.review_manifest, schema: "future/v2" } }] } });
 expect(await client.requestTrainingDatasetReview(ws, process, { expectedRevision: 1, contentDigest: hash, clientToken: ws })).toMatchObject({ canDecide: false });
});

it("keeps future sample states, splits and task types from enabling G2 decisions", async () => {
 const client = new ApiClient("https://example.test");
 for (const future of [
  { ...inventory, metadata: { ...inventory.metadata, task_type: "future_task" } },
  { ...inventory, review_manifest: { ...inventory.review_manifest, samples: [{ ...inventory.review_manifest.samples[0], state: "future_reviewed" }] } },
  { ...inventory, review_manifest: { ...inventory.review_manifest, samples: [{ ...inventory.review_manifest.samples[0], split: "future_split" }] } },
 ]) {
  respond({ ...payload, inputs: [future], reviews: [pending] });
  expect(await client.getTrainingDataset(ws, process)).toMatchObject({ canRequest: false, reviews: [{ canDecide: false }] });
  respond({ ...pending, evidence: { ...current, inputs: [future] } });
  expect(await client.requestTrainingDatasetReview(ws, process, { expectedRevision: 1, contentDigest: hash, clientToken: ws })).toMatchObject({ canDecide: false });
 }
});

it("rejects foreign and malformed annotation revisions when syncing for G2", async () => {
 const client = new ApiClient("https://example.test");
 const revision = { workflow_id: ws, snapshot_digest: hash, source_revision: "2 / 2026-12-02T12:00:00Z", sample_count: 2, unmarked_count: 1 };
 const fetch = respond(revision);
 await expect(client.syncPreannotationReview(ws, process, ws)).resolves.toMatchObject({ workflowId: ws, snapshotDigest: hash, sampleCount: 2, unmarkedCount: 1 });
 expect(String(fetch.mock.calls[0]?.[0])).toContain(`/training-processes/${process}/dataset/preannotation/${ws}/sync`);
 respond({ ...revision, workflow_id: process });
 await expect(client.syncPreannotationReview(ws, process, ws)).rejects.toThrow("Invalid preannotation revision");
 respond({ ...revision, unmarked_count: 3 });
 await expect(client.syncPreannotationReview(ws, process, ws)).rejects.toThrow("Invalid preannotation revision");
});
