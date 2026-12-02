// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { AssetTrainingRunSchema, AssetTrainingCapabilitiesSchema, type AssetTrainingSpec } from "./asset-training-schemas";
import { assetTrainingCapabilitiesOptions, assetTrainingApprovalOptions } from "../assets/queries";

const id = "00000000-0000-4000-8000-000000000001";
const digest = "a".repeat(64);
const run = { id, actor_id: id, runner_id: "test", state: "queued", spec_digest: digest, config_sha256: digest, code_sha256: digest, environment_sha256: digest,
  inputs: [{ role: "dataset", asset_id: id, version_id: id, manifest_digest: digest, approval_id: id }], created_at: "2026-11-30T00:00:00Z" };
const spec: AssetTrainingSpec = { runnerId: "test", dataset: { versionId: id, manifestDigest: digest }, codeSHA256: digest, environmentSHA256: digest, config: { epochs: 2 }, outputName: "candidate", timeoutSeconds: 300 };
function respond(body: unknown) {
  const fetch = vi.fn().mockImplementation(async () => new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
afterEach(() => vi.unstubAllGlobals());
describe("training API contract", () => {
  it("keeps unknown states conservative and defaults capabilities off", () => {
    expect(AssetTrainingRunSchema.parse({ ...run, state: "future" }).state).toBe("unknown");
    expect(AssetTrainingCapabilitiesSchema.parse({})).toEqual({ enabled: false, runners: [] });
    expect(AssetTrainingCapabilitiesSchema.parse({ enabled: true, runners: [] }).enabled).toBe(false);
    expect(AssetTrainingRunSchema.parse(run)).toMatchObject({ outputAssetId: null, outputVersionId: null, finishedAt: null });
  });
  it("validates malformed responses at every new boundary", async () => {
    respond({ malformed: true });
    const api = new ApiClient("https://api.example.test");
    expect((await api.getAssetTrainingCapabilities(id)).enabled).toBe(false);
    await expect(api.getAssetTrainingApproval(id, id, id)).rejects.toThrow("Invalid training approval");
    await expect(api.setAssetTrainingApproval(id, id, id, digest, true, "human permission")).rejects.toThrow("Invalid training approval");
    await expect(api.listAssetTrainingRuns(id)).rejects.toThrow("Invalid training runs");
    await expect(api.listProcessTrainingRuns(id, id)).rejects.toThrow("Invalid process training runs");
    await expect(api.getAssetTrainingRun(id, id)).rejects.toThrow("Invalid training run");
    await expect(api.submitAssetTraining(id, spec, id)).rejects.toThrow("Invalid training submission");
    await expect(api.getAssetEvaluations(id, id, id)).rejects.toThrow("Invalid asset evaluation");
  });
  it("validates process identity and keeps future run states unknown", async () => {
    const api = new ApiClient("https://api.example.test");
    const other = "00000000-0000-4000-8000-000000000002";
    const processContext = { process_id: id, plan_digest: digest, plan_review_id: id, g3_approver_id: id,
      input_approval_id: id, input_approver_id: id, input_scope_digest: digest, initiating_agent_id: id,
      initiating_task_id: id, initiating_operation_id: id, binding_id: id, binding_revision: 1,
      ontology_digest: digest, behavior_id: "behavior", connector_version: "multica.training.submit/v1",
      resources: { cpus: 2, memory_mib: 2048, gpus: 0 }, stop_conditions: "Stop after two epochs." };
    const response = { workspace_id: id, process_id: id, items: [{ ...run, state: "future", process_context: processContext, external_job_id: "job",
      executor_state: "future-executor-state", executor_observed_at: run.created_at }], next_cursor: "next" };
    const fetch = respond(response);
    await expect(api.listProcessTrainingRuns(id, id, "before")).resolves.toMatchObject({ items: [{ state: "unknown", externalJobId: "job", executorState: "unknown", executorObservedAt: run.created_at,
      processContext: { processId: id, planDigest: digest, g3ApproverId: id, inputApproverId: id } }], nextCursor: "next" });
    expect(String(fetch.mock.calls[0]?.[0])).toContain(`/workspaces/${id}/training-processes/${id}/runs`);
    respond({ ...response, workspace_id: other });
    await expect(api.listProcessTrainingRuns(id, id)).rejects.toThrow("Invalid process training runs");
    respond({ ...response, items: [{ ...run, process_context: { ...processContext, process_id: other } }] });
    await expect(api.listProcessTrainingRuns(id, id)).rejects.toThrow("Invalid process training runs");
  });
  it("pins references and idempotency token in a workspace scoped request", async () => {
    const fetch = respond(run);
    const api = new ApiClient("https://api.example.test");
    const out = await api.submitAssetTraining(id, { ...spec, baseModel: spec.dataset, evaluation: spec.dataset, evaluationSplit: "test", evaluationProtocol: "fixed", evaluationCodeSHA256: digest }, id);
    expect(out.inputs[0]).toMatchObject({ versionId: id, manifestDigest: digest, approvalId: id });
    const init: RequestInit | undefined = fetch.mock.calls[0]?.[1];
    expect(JSON.parse(String(init?.body))).toMatchObject({ client_token: id, spec: { dataset: { version_id: id, manifest_digest: digest }, base_model: { version_id: id }, evaluation: { version_id: id }, evaluation_split: "test", code_sha256: digest, environment_sha256: digest, config: { epochs: 2 } } });
    expect(String(fetch.mock.calls[0]?.[0])).toContain(`/workspaces/${id}/asset-training/runs`);
  });
  it("rejects mismatched resource responses and revoked authorization", async () => {
    const api = new ApiClient("https://api.example.test");
    respond({ ...run, runner_id: "other" });
    await expect(api.submitAssetTraining(id, spec, id)).rejects.toThrow();
    respond(run);
    await expect(api.getAssetTrainingRun(id, "00000000-0000-4000-8000-000000000002")).rejects.toThrow();
    respond({ approval: { id, version_id: id, manifest_digest: digest, actor_id: id, rationale: "approved", created_at: run.created_at, revoked_at: run.created_at } });
    await expect(api.setAssetTrainingApproval(id, id, id, digest, true, "reason")).rejects.toThrow();
  });
  it("scopes keys, filters and cancel requests to the selected workspace", async () => {
    expect(assetTrainingCapabilitiesOptions("a").queryKey).not.toEqual(assetTrainingCapabilitiesOptions("b").queryKey);
    expect(assetTrainingApprovalOptions("a", id, id).queryKey).not.toEqual(assetTrainingApprovalOptions("b", id, id).queryKey);
    const fetch = respond({ items: [run], next_cursor: "next" });
    const api = new ApiClient("https://api.example.test");
    expect((await api.listAssetTrainingRuns(id, id, "before")).nextCursor).toBe("next");
    expect(String(fetch.mock.calls[0]?.[0])).toContain(`version_id=${id}&cursor=before`);
    const cancel = vi.fn().mockImplementation(async () => new Response(null, { status: 204 }));vi.stubGlobal("fetch", cancel);
    await api.cancelAssetTraining(id, id);
    expect(cancel).toHaveBeenCalledWith(expect.stringContaining(`/asset-training/runs/${id}/cancel`), expect.objectContaining({ method: "POST" }));
    await api.reconcileProcessTrainingRun(id, id);
    expect(cancel).toHaveBeenCalledWith(expect.stringContaining(`/asset-training/runs/${id}/reconcile`), expect.objectContaining({ method: "POST" }));
  });
});
