// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import type { TrainingJob } from "../api/training-schemas";
import { trainingKeys } from "../api/training-queries";
import { onTrainingJobUpdated } from "./use-realtime-sync";

const wsId = "workspace-1";
const jobId = "job-1";

function cachedJob(status: TrainingJob["status"], version: number, progressCurrent = 0): TrainingJob {
  return { id: jobId, status, version, progress_current: progressCurrent } as TrainingJob;
}

function listKey() {
  return trainingKeys.list(wsId);
}

describe("training_job:updated realtime handling", () => {
  it.each(["succeeded", "failed", "cancelled"] as const)(
    "invalidates active detail and list caches when the job becomes %s",
    status => {
      const client = new QueryClient();
      const invalidate = vi.spyOn(client, "invalidateQueries");
      const detail = trainingKeys.detail(wsId, jobId);
      const list = listKey();
      client.setQueryData(detail, cachedJob("running", 2));
      client.setQueryData(list, { items: [cachedJob("running", 2)], next_cursor: "" });

      onTrainingJobUpdated(client, wsId, { job_id: jobId, status, version: 3 });

      expect(client.getQueryData<TrainingJob>(detail)).toMatchObject({ status, version: 3 });
      expect(client.getQueryData<{ items: TrainingJob[] }>(list)?.items[0]).toMatchObject({ status, version: 3 });
      expect(invalidate).toHaveBeenCalledWith({ queryKey: detail, exact: true, refetchType: "active" });
      const listRefresh = invalidate.mock.calls.find(([filters]) => filters?.predicate !== undefined)?.[0];
      expect(listRefresh).toMatchObject({ refetchType: "active" });
      expect(listRefresh?.predicate?.({ queryKey: list } as never)).toBe(true);
      client.clear();
    },
  );

  it("patches repeated progress events in an active list without invalidating detail or list", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const list = listKey();
    client.setQueryData(list, { items: [cachedJob("running", 2)], next_cursor: "" });

    for (const [version, progress] of [[2, 1], [3, 2], [4, 3]]) {
      onTrainingJobUpdated(client, wsId, {
        job_id: jobId,
        status: "running",
        version,
        progress_current: progress,
      });
    }

    expect(client.getQueryData<{ items: TrainingJob[] }>(list)?.items[0]).toMatchObject({
      status: "running",
      version: 4,
      progress_current: 3,
    });
    expect(invalidate).not.toHaveBeenCalled();
    client.clear();
  });

  it("ignores out-of-order events with a lower version", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const detail = trainingKeys.detail(wsId, jobId);
    const list = listKey();
    client.setQueryData(detail, cachedJob("succeeded", 7, 9));
    client.setQueryData(list, { items: [cachedJob("succeeded", 7, 9)], next_cursor: "" });

    onTrainingJobUpdated(client, wsId, {
      job_id: jobId,
      status: "running",
      version: 6,
      progress_current: 1,
      last_metric_seq: 1,
    });

    expect(client.getQueryData<TrainingJob>(detail)).toMatchObject({ status: "succeeded", version: 7, progress_current: 9 });
    expect(client.getQueryData<{ items: TrainingJob[] }>(list)?.items[0]).toMatchObject({ status: "succeeded", version: 7, progress_current: 9 });
    expect(invalidate).not.toHaveBeenCalled();
    client.clear();
  });

  it("ignores malformed event payloads", () => {
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    onTrainingJobUpdated(client, wsId, { job_id: "", last_metric_seq: Number.NaN });
    expect(invalidate).not.toHaveBeenCalled();
    expect(client.getQueryCache().getAll()).toHaveLength(0);
    client.clear();
  });
});
