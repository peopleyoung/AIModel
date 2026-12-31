// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { setSchemaLogger } from "./schema";
import { defaultTrainingRecipe } from "./training-schemas";
import { trainingJobsOptions, trainingKeys, trainingWorkerOnboardingOptions, trainingWorkerOptions, trainingWorkerOnboardingsOptions } from "./training-queries";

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
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); setSchemaLogger({ warn: vi.fn(), info: vi.fn(), debug: vi.fn(), error: vi.fn() }); });

describe("training client", () => {
  it("polls active onboarding records, stops at terminal states, and stops after command expiry", () => {
    const polling = trainingWorkerOnboardingOptions(id, "onboarding-1").refetchInterval as (query: { state: { status?: string; data?: { state?: string; mode?: string; bootstrapCodeExpiresAt?: string | null; createdAt?: string } } }) => number | false;
    const active = { state: { data: { state: "running", mode: "ssh", createdAt: "2026-12-25T00:00:00Z" } } };
    const succeeded = { state: { data: { state: "succeeded", mode: "ssh", createdAt: "2026-12-25T00:00:00Z" } } };
    const expiredCommand = { state: { data: { state: "pending", mode: "command", createdAt: "2020-01-01T00:00:00Z", bootstrapCodeExpiresAt: "2020-01-01T00:15:00Z" } } };
    const failedRequest = { state: { status: "error" } };
    expect(polling(active)).toBe(1800);
    expect(polling(succeeded)).toBe(false);
    expect(polling(expiredCommand)).toBe(false);
    expect(polling(failedRequest)).toBe(false);
  });

  it("polls pending onboarding history slowly and keeps checking a real worker heartbeat", () => {
    const historyPolling = trainingWorkerOnboardingsOptions(id).refetchInterval as (query: { state: { data?: { items?: { state: string; mode?: string; bootstrapCodeExpiresAt?: string | null; createdAt?: string }[] } } }) => number | false;
    expect(historyPolling({ state: { data: { items: [{ state: "pending" }] } } })).toBe(30_000);
    expect(historyPolling({ state: { data: { items: [{ state: "pending", mode: "command", bootstrapCodeExpiresAt: "2020-01-01T00:15:00Z", createdAt: "2020-01-01T00:00:00Z" }] } } })).toBe(false);
    const cancelled = { state: "cancelled", errorMessage: "token_revoke_pending" };
    expect(historyPolling({ state: { data: { items: [cancelled] } } })).toBe(30_000);
    cancelled.errorMessage = "";
    expect(historyPolling({ state: { data: { items: [cancelled] } } })).toBe(false);
    expect(historyPolling({ state: { data: { items: [{ state: "succeeded" }] } } })).toBe(false);
    const workerPolling = trainingWorkerOptions(id, "worker-1").refetchInterval as (query: { state: { data?: { state?: string; last_heartbeat_at?: string | null } } }) => number | false;
    expect(workerPolling({ state: { data: { state: "pending", last_heartbeat_at: null } } })).toBe(5000);
    expect(workerPolling({ state: { data: { state: "active", last_heartbeat_at: new Date().toISOString() } } })).toBe(15_000);
    const inactiveWorkerPolling = trainingWorkerOptions(id, "worker-1", false).refetchInterval as (query: unknown) => number | false;
    expect(inactiveWorkerPolling({ state: {} })).toBe(false);
  });

  it("checks a previously online worker more often after its heartbeat becomes stale", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-26T00:00:00Z"));
    const polling = trainingWorkerOptions(id, "worker-1").refetchInterval as (query: { state: { data?: { state?: string; last_heartbeat_at?: string | null } } }) => number | false;
    const freshWorker = { state: { data: { state: "active", last_heartbeat_at: new Date().toISOString() } } };

    expect(polling(freshWorker)).toBe(15_000);
    vi.setSystemTime(new Date("2026-12-26T00:01:00.001Z"));
    expect(polling(freshWorker)).toBe(5000);
  });

  it("uses the workspace-session onboarding routes and converts the SSH request at the API boundary", async () => {
    const response = {
      id: "onboarding-1",
      workspace_id: id,
      worker_id: null,
      mode: "ssh",
      state: "pending",
      target_host: "10.0.0.42",
      target_port: 22,
      node_name: "GPU node",
      labels: { zone: "lab" },
      max_parallel_jobs: 1,
      host_data_dir: "/srv/aimodel/training",
      current_step: "",
      steps: [],
      detected_hardware: {},
      error_code: "",
      error_message: "",
      bootstrap_code_expires_at: "2026-12-25T00:15:00Z",
      bootstrap_code: "one-time-secret-code",
      container_logs_tail: "",
      created_at: "2026-12-25T00:00:00Z",
      updated_at: "2026-12-25T00:00:00Z",
      finished_at: "",
      install_command: "curl -fsSL 'https://platform.test/install.sh?code=one-time' | sudo bash",
    };
    const fetch = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async () => new Response(JSON.stringify(response), { status: 200 }));
    vi.stubGlobal("fetch", fetch);
    const client = new ApiClient("");
    const signal = new AbortController().signal;
    const input = {
      mode: "ssh" as const,
      targetHost: "10.0.0.42",
      targetPort: 22,
      nodeName: "GPU node",
      labels: { zone: "lab" },
      maxParallelJobs: 1,
      sshUser: "ubuntu",
      sshPassword: "ephemeral-secret",
    };

    const createController = new AbortController();
    const created = await client.createTrainingWorkerOnboarding(id, input, createController.signal);
    await client.trainingWorkerOnboardingConfig(id, signal);
    await client.listTrainingWorkerOnboardings(id, signal);
    await client.getTrainingWorkerOnboarding(id, "onboarding/one", signal);
    await client.cancelTrainingWorkerOnboarding(id, "onboarding/one");

    expect(created.id).toBe("onboarding-1");
    expect(created.installCommand).toContain("one-time");
    expect(created).not.toHaveProperty("bootstrapCode");
    expect(created.bootstrapCodeExpiresAt).toBe("2026-12-25T00:15:00Z");
    expect(fetch.mock.calls.map(([url, init]) => [url, init?.method ?? "GET"])).toEqual([
      [`/api/workspaces/${id}/training/workers/onboarding`, "POST"],
      [`/api/workspaces/${id}/training/workers/onboarding/config`, "GET"],
      [`/api/workspaces/${id}/training/workers/onboarding`, "GET"],
      [`/api/workspaces/${id}/training/workers/onboarding/onboarding%2Fone`, "GET"],
      [`/api/workspaces/${id}/training/workers/onboarding/onboarding%2Fone/cancel`, "POST"],
    ]);
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({
      mode: "ssh",
      target_host: "10.0.0.42",
      target_port: 22,
      node_name: "GPU node",
      labels: { zone: "lab" },
      max_parallel_jobs: 1,
      ssh_user: "ubuntu",
      ssh_password: "ephemeral-secret",
      trust_on_first_use: true,
    });
    expect(fetch.mock.calls[1]?.[1]?.signal).toBe(signal);
    expect(fetch.mock.calls[0]?.[1]?.signal).toBe(createController.signal);
    expect(fetch.mock.calls[3]?.[1]?.signal).toBe(signal);
  });

  it("deletes one onboarding record and rejects an unexpected response body", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ items: [] })));
    vi.stubGlobal("fetch", fetch);
    const client = new ApiClient("");
    await expect(client.deleteTrainingWorkerOnboarding(id, "attempt/one")).resolves.toBeUndefined();
    expect(fetch).toHaveBeenCalledWith(
      `/api/workspaces/${id}/training/workers/onboarding/attempt%2Fone`,
      expect.objectContaining({ method: "DELETE" }),
    );
    await expect(client.deleteTrainingWorkerOnboarding(id, "attempt/two")).rejects.toThrow("Invalid training response");
  });

  it("omits trust_on_first_use from command-mode onboarding requests", async () => {
    const fetch = respond({});
    const client = new ApiClient("");
    await ignoreMalformedResponse(client.createTrainingWorkerOnboarding(id, { mode: "command", nodeName: "GPU node" }));

    const body = JSON.parse(String(fetch.mock.calls[0]?.[1]?.body)) as Record<string, unknown>;
    expect(body.mode).toBe("command");
    expect(body).not.toHaveProperty("trust_on_first_use");
  });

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
      () => client.deriveYOLOTrainingDataset(wsId, assetId, id),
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
      ["POST", `${workspacePath}/training/datasets/asset%2Fone/versions/${id}/derive-yolo`],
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

  it("keeps dataset format in responses and defaults malformed or legacy values", async () => {
    respond({ items: [
      { asset_id: id, version_id: id, format: "coco" },
      { asset_id: id, version_id: id, format: 17 },
      { asset_id: id, version_id: id },
    ], next_cursor: "" });
    const client = new ApiClient("");
    const result = await client.listTrainingDatasets(id);
    expect(result.items.map(item => item.format)).toEqual(["coco", "", ""]);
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

it("uses workspace-wide job filters and sends no queue instruction on proposal creation", async () => {
  const summary = { proposed: 0, active: 10, succeeded: 5, failed: 2 };
  const fetch = respond({ items: [], next_cursor: "", summary });
  const client = new ApiClient("");
  const filters = { q: "A & B", device_type: "gpu", created_by_type: "agent", status: "active", limit: 50, cursor: "second" } as const;
  expect((await client.listTrainingJobs(id, filters)).summary).toEqual(summary);
  expect(fetch.mock.calls[0]?.[0]).toBe(`/api/workspaces/${id}/training/jobs?q=A+%26+B&device_type=gpu&created_by_type=agent&status=active&limit=50&cursor=second`);
  expect(trainingJobsOptions(id, filters).queryKey).not.toEqual(trainingJobsOptions(id, { ...filters, q: "" }).queryKey);

  const create = respond({ id: "created", status: "proposed" });
  await client.createTrainingProposal(id, { recipe: defaultTrainingRecipe(id), operation_id: "retry", title: "Run" });
  expect(JSON.parse(String(create.mock.calls[0]?.[1]?.body))).not.toHaveProperty("auto_queue");
});
