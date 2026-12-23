// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { setSchemaLogger } from "./schema";
import { defaultTrainingRecipe } from "./training-schemas";
import { trainingJobsOptions, trainingKeys } from "./training-queries";

const id = "00000000-0000-4000-8000-000000000001";
async function ignoreMalformedResponse(operation: Promise<unknown>) {
  try {
    await operation;
  } catch {
    // The request path is under test. The empty mock response is intentionally malformed.
  }
}
function respond(body: unknown) {
  const fetch = vi.fn().mockImplementation(async () => new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
afterEach(() => { vi.unstubAllGlobals(); setSchemaLogger({ warn: vi.fn(), info: vi.fn(), debug: vi.fn(), error: vi.fn() }); });

describe("training client", () => {
  it("uses exact /api routes, encoded path parameters, methods, and query parameters for training endpoints", async () => {
    const fetch = respond({});
    const client = new ApiClient("");
    const wsId = "workspace /one";
    const workerId = "worker/one";
    const jobId = "job/one";
    const proposalId = "proposal/one";
    const assetId = "asset/one";
    const workspacePath = "/api/workspaces/workspace%20%2Fone";
    const workerPath = `${workspacePath}/training/workers/worker%2Fone`;
    const jobPath = `${workspacePath}/training/jobs/job%2Fone`;
    const recipe = defaultTrainingRecipe(id);
    const workerInput = {
      node_name: "worker",
      labels: { pool: "gpu" },
      max_parallel_jobs: 1,
      hardware: { ordered_indices: [], gpus: [], p2p_matrix: [], host_memory_bytes: 0, disk_free_bytes: 0 },
    };
    const proposalInput = { recipe, operation_id: "operation-1", title: "Training proposal" };

    const operations = [
      () => client.trainingCapabilities(wsId),
      () => client.listTrainingDatasets(wsId, "cursor /next", "project /one"),
      () => client.listTrainingWorkers(wsId),
      () => client.registerTrainingWorker(wsId, workerInput),
      () => client.getTrainingWorker(wsId, workerId),
      () => client.rotateTrainingWorkerToken(wsId, workerId),
      () => client.trainingWorkerAction(wsId, workerId, "drain"),
      () => client.trainingWorkerAction(wsId, workerId, "resume"),
      () => client.trainingWorkerAction(wsId, workerId, "revoke"),
      () => client.trainingPreflight(wsId, recipe),
      () => client.listTrainingJobs(wsId, { chat_session_id: id, issue_id: id }),
      () => client.createTrainingProposal(wsId, proposalInput),
      () => client.getTrainingJob(wsId, jobId),
      () => client.trainingMetrics(wsId, jobId, 7),
      () => client.trainingLogs(wsId, jobId, 11),
      () => client.trainingJobAction(wsId, jobId, "confirm", { version: 3 }),
      () => client.trainingJobAction(wsId, jobId, "dismiss", { version: 3 }),
      () => client.trainingJobAction(wsId, jobId, "cancel", { version: 3 }),
      () => client.decideTrainingCancellation(wsId, jobId, proposalId, "confirm", 4),
      () => client.decideTrainingCancellation(wsId, jobId, proposalId, "reject", 4),
      () => client.createDatasetTraining(wsId, assetId, id, { ...proposalInput, auto_queue: true }),
    ];
    for (const operation of operations) await ignoreMalformedResponse(operation());

    const expected = [
      ["GET", `${workspacePath}/training/capabilities`],
      ["GET", `${workspacePath}/training/datasets?limit=100&cursor=cursor+%2Fnext&project_id=project+%2Fone`],
      ["GET", `${workspacePath}/training/workers`],
      ["POST", `${workspacePath}/training/workers`],
      ["GET", workerPath],
      ["POST", `${workerPath}/rotate-token`],
      ["POST", `${workerPath}/drain`],
      ["POST", `${workerPath}/drain`],
      ["POST", `${workerPath}/revoke`],
      ["POST", `${workspacePath}/training/preflight`],
      ["GET", `${workspacePath}/training/jobs?chat_session_id=${id}&issue_id=${id}`],
      ["POST", `${workspacePath}/training/jobs`],
      ["GET", jobPath],
      ["GET", `${jobPath}/metrics?after_seq=7&limit=1000`],
      ["GET", `${jobPath}/logs?after_seq=11&limit=1000`],
      ["POST", `${jobPath}/confirm`],
      ["POST", `${jobPath}/dismiss`],
      ["POST", `${jobPath}/cancel`],
      ["POST", `${jobPath}/cancel-proposals/proposal%2Fone/confirm`],
      ["POST", `${jobPath}/cancel-proposals/proposal%2Fone/reject`],
      ["POST", `${workspacePath}/datasets/asset%2Fone/versions/${id}/training`],
    ] as const;
    expect(fetch).toHaveBeenCalledTimes(expected.length);
    for (const [index, [method, path]] of expected.entries()) {
      const [url, init] = fetch.mock.calls[index] ?? [];
      expect(url).toBe(path);
      expect(path.startsWith("/api/workspaces/")).toBe(true);
      expect(init?.method ?? "GET").toBe(method);
    }

    expect(trainingJobsOptions("a", { issue_id: id }).queryKey).not.toEqual(trainingJobsOptions("b", { issue_id: id }).queryKey);
    expect(trainingKeys.detail("a", id)).not.toEqual(trainingKeys.detail("b", id));
  });

  it("posts the optional recipe digest lock and only queues on explicit dataset confirmation", async () => {
    const fetch = respond({ id: "job-1", status: "queued" });
    const client = new ApiClient("");
    await client.trainingJobAction(id, "job-1", "confirm", { version: 4, recipe_digest: "digest-1" });
    expect(fetch.mock.calls[0]?.[1]?.method).toBe("POST");
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({ version: 4, recipe_digest: "digest-1" });

    const recipe = { framework: "ultralytics" as const, task_type: "yolo_detect" as const, model_spec: "yolo11n" as const, pretrained: true, dataset_version_id: id, split: { train: 0.8, val: 0.2, test: 0, seed: 1 }, hyperparameters: { epochs: 5, batch: 8, imgsz: 640 as const, optimizer: "auto" as const, seed: 1 }, resources: { gpu_count: 1, node_selector: {}, timeout_seconds: 3600 } };
    await client.createDatasetTraining(id, "asset-1", id, { recipe, operation_id: "operation-1", title: "Proposal", auto_queue: false });
    expect(String(fetch.mock.calls[1]?.[0])).toBe(`/api/workspaces/${id}/datasets/asset-1/versions/${id}/training`);
    expect(JSON.parse(String(fetch.mock.calls[1]?.[1]?.body))).toMatchObject({ auto_queue: false });
    await client.createDatasetTraining(id, "asset-1", id, { recipe, operation_id: "operation-2", title: "Confirmed", auto_queue: true });
    expect(JSON.parse(String(fetch.mock.calls[2]?.[1]?.body))).toMatchObject({ auto_queue: true });
  });

  it("degrades malformed lists and rejects malformed job detail without crashing", async () => {
    respond({ items: [{ status: "running" }], next_cursor: 4 });
    const client = new ApiClient("https://api.example.test");
    expect((await client.listTrainingJobs(id)).items).toEqual([]);
    await expect(client.getTrainingJob(id, id)).rejects.toThrow("Invalid training response");
  });

  it("does not log a one-time credential when its response is malformed", async () => {
    const secret = "one-time-private-token";
    respond({ token: secret, worker: {} });
    const warn = vi.fn();
    setSchemaLogger({ warn, info: vi.fn(), debug: vi.fn(), error: vi.fn() });
    const client = new ApiClient("https://api.example.test");
    await expect(client.registerTrainingWorker(id, { node_name: "worker", labels: {}, max_parallel_jobs: 1, hardware: { ordered_indices: [], gpus: [], p2p_matrix: [], host_memory_bytes: 0, disk_free_bytes: 0 } })).rejects.toThrow();
    expect(JSON.stringify(warn.mock.calls)).not.toContain(secret);
  });
});
