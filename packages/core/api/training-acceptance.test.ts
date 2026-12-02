// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const [workspace, process, run, version, asset, report] = [1, 2, 3, 4, 5, 6].map(i => `00000000-0000-4000-8000-00000000000${i}`);
const hash = "a".repeat(64);
const evidence = {
  id: report, run_id: run, model_version_id: version, model_manifest: hash,
  dataset: { version_id: version, manifest_digest: hash }, split: "test", protocol: "Fixed protocol",
  code_sha256: hash, environment_sha256: hash, device: "CPU", status: "completed", source: "executor_reported",
  recorded_at: "2026-12-02T00:00:00Z", metrics: { recall: 0.95 }, comparison_digest: hash, digest: hash,
};
const view = {
  workspace_id: workspace, process_id: process, run_id: run, state: "ready", evaluations: [evidence],
  model: {
    asset_id: asset, model_version_id: version, manifest_digest: hash,
    files: [{ relative_path: "weights.bin", role: "weights", sha256: hash, size_bytes: 17 }],
  },
  test_basis: { asset_id: asset, dataset: evidence.dataset, split: "test", protocol: evidence.protocol },
  can_record: true, can_request: true,
};
const client = new ApiClient("https://example.test");

function respond(value: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify(value))));
}
afterEach(() => vi.unstubAllGlobals());

it("keeps future acceptance states and evaluation sources conservative", async () => {
  respond({ ...view, state: "future", evaluations: [{ ...evidence, source: "unrecognized" }] });
  await expect(client.trainingRunAcceptance(workspace!, process!, run!)).resolves.toMatchObject({
    state: "unknown", canRecord: false, canRequest: false, accepted: null,
    evaluations: [{ source: "unknown", comparisonDigest: "" }],
  });
});

it("validates run identity and metrics before exposing a training evaluation", async () => {
  respond({ ...view, evaluations: [{ ...evidence, run_id: workspace }] });
  await expect(client.trainingRunAcceptance(workspace!, process!, run!)).rejects.toThrow("Invalid training acceptance");
  respond({ ...view, evaluations: [{ ...evidence, metrics: { recall: "Infinity" } }] });
  await expect(client.trainingRunAcceptance(workspace!, process!, run!)).rejects.toThrow("Invalid training acceptance");
  respond(view);
  await expect(client.trainingRunAcceptance(workspace!, process!, run!)).resolves.toMatchObject({
    state: "ready", canRequest: true, evaluations: [{ source: "executor_reported", metrics: { recall: 0.95 } }],
  });
});

it("rejects iteration histories with mismatched lineage or an incomplete proposal", async () => {
  const client = new ApiClient("https://example.test");
  respond({ workspace_id: workspace, process_id: process, items: [] });
  await expect(client.listTrainingIterations(workspace!, process!)).resolves.toMatchObject({ incoming: null, canConfirm: false });
  respond({ workspace_id: workspace, process_id: run, items: [], can_confirm: true });
  await expect(client.listTrainingIterations(workspace!, process!)).rejects.toThrow("Invalid training iteration history");
  respond({ workspace_id: workspace, process_id: process, items: [{ id: version, process_id: process, name: "Incomplete" }], can_confirm: true });
  await expect(client.listTrainingIterations(workspace!, process!)).rejects.toThrow("Invalid training iteration history");
  respond({ id: version, process_id: process, successor_id: run });
  await expect(client.confirmTrainingIteration(workspace!, process!, version!, { proposalDigest: hash, clientToken: report! }))
    .rejects.toThrow("Invalid training iteration confirmation");
});
