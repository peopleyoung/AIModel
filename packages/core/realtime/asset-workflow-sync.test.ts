// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { assetKeys } from "../assets/queries";
import { issueKeys } from "../issues/queries";
import { dataProcessingKeys } from "../data-processing/queries";
import { annotationKeys } from "../annotations/queries";
import { trainingKeys } from "../api/training-queries";
import {
  MAX_TRAINING_JOB_STATUS_CACHE_SIZE,
  clearTrainingJobStatusCache,
  getTrainingJobStatusCacheSize,
  invalidateActiveAssetWorkflowQueries,
  onAssetChanged,
  onDataJobUpdated,
  onTrainingJobUpdated,
} from "./use-realtime-sync";

describe("asset workflow realtime sync", () => {
  let qc: QueryClient;
  const wsId = "ws-1";

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    clearTrainingJobStatusCache();
  });

  afterEach(() => {
    qc.clear();
    clearTrainingJobStatusCache();
    vi.restoreAllMocks();
  });

  it("invalidates active asset lists and workflow queries on issue updates", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    invalidateActiveAssetWorkflowQueries(qc, wsId);

    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: assetKeys.lists(wsId),
        refetchType: "active",
      }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: assetKeys.workflows(wsId),
        refetchType: "active",
      }),
    );
  });

  it("handles asset:changed with and without issue_id", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");

    onAssetChanged(qc, wsId, {
      asset_id: "asset-1",
      version_id: "ver-1",
      issue_id: "issue-1",
    });

    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: assetKeys.lists(wsId),
        refetchType: "active",
      }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["assets", wsId, "detail", "asset-1"],
        refetchType: "active",
      }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.assets(wsId, "issue-1"),
        refetchType: "active",
      }),
    );

    spy.mockClear();

    onAssetChanged(qc, wsId, { asset_id: "asset-2" });
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.all(wsId),
        refetchType: "active",
      }),
    );
  });

  it("debounces via schedule callback when provided", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    const scheduled: Array<{ key: string; fn: () => void }> = [];
    const schedule = (key: string, fn: () => void) => {
      scheduled.push({ key, fn });
    };

    onAssetChanged(qc, wsId, { asset_id: "asset-1", issue_id: "issue-9" }, schedule);
    expect(spy).not.toHaveBeenCalled();
    expect(scheduled).toHaveLength(1);

    scheduled[0]!.fn();
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.assets(wsId, "issue-9"),
        refetchType: "active",
      }),
    );
  });

  it("triggers zero asset/issue refreshes on training_job:updated with status_changed=false", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");

    onTrainingJobUpdated(qc, wsId, {
      job_id: "job-1",
      status: "running",
      status_changed: false,
      issue_id: "issue-1",
      current_epoch: 5,
      total_epochs: 100,
      last_metric_seq: 12,
    });

    const assetCalls = spy.mock.calls.filter(([arg]) => {
      const key = (arg as { queryKey?: readonly unknown[] })?.queryKey;
      return key?.[0] === "assets" || (key?.[0] === "issues" && key?.[4] === "assets");
    });
    expect(assetCalls).toHaveLength(0);
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: trainingKeys.sequence(wsId, "job-1", "metrics"),
        refetchType: "active",
      }),
    );
  });

  it("refreshes active assets and issue assets on training_job:updated with status_changed=true", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");

    onTrainingJobUpdated(qc, wsId, {
      job_id: "job-2",
      status: "succeeded",
      status_changed: true,
      issue_id: "issue-2",
    });

    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: assetKeys.lists(wsId),
        refetchType: "active",
      }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.assets(wsId, "issue-2"),
        refetchType: "active",
      }),
    );
  });

  it("handles cold-cache training_job:updated fallback without visiting /training", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");

    // First cold observation (no cached TrainingJob in QueryClient, no status_changed flag)
    onTrainingJobUpdated(qc, wsId, {
      job_id: "job-cold",
      status: "running",
      issue_id: "issue-cold",
    });
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.assets(wsId, "issue-cold"),
        refetchType: "active",
      }),
    );

    // Subsequent same-status progress frame -> 0 asset/issue refreshes
    spy.mockClear();
    onTrainingJobUpdated(qc, wsId, {
      job_id: "job-cold",
      status: "running",
      issue_id: "issue-cold",
      current_epoch: 2,
    });
    const progressAssetCalls = spy.mock.calls.filter(([arg]) => {
      const key = (arg as { queryKey?: readonly unknown[] })?.queryKey;
      return key?.[0] === "assets" || (key?.[0] === "issues" && key?.[4] === "assets");
    });
    expect(progressAssetCalls).toHaveLength(0);

    // Status transition to succeeded -> refreshes assets and issue assets
    spy.mockClear();
    onTrainingJobUpdated(qc, wsId, {
      job_id: "job-cold",
      status: "succeeded",
      issue_id: "issue-cold",
    });
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: issueKeys.assets(wsId, "issue-cold"),
        refetchType: "active",
      }),
    );
  });

  it("refreshes both target_asset_id and result_asset_id on data_job:updated terminal status but not on running progress", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");

    onDataJobUpdated(qc, wsId, {
      id: "djob-1",
      status: "running",
      target_asset_id: "asset-target-1",
      result_asset_id: null,
      issue_id: "issue-3",
    });
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: dataProcessingKeys.all(wsId), refetchType: "active" }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: annotationKeys.all(wsId), refetchType: "active" }),
    );
    const runningAssetCalls = spy.mock.calls.filter(([arg]) => {
      const key = (arg as { queryKey?: readonly unknown[] })?.queryKey;
      return key?.[0] === "assets" || (key?.[0] === "issues" && key?.[4] === "assets");
    });
    expect(runningAssetCalls).toHaveLength(0);

    spy.mockClear();
    onDataJobUpdated(qc, wsId, {
      id: "djob-1",
      status: "succeeded",
      target_asset_id: "asset-target-1",
      result_asset_id: "asset-result-1",
      issue_id: "issue-3",
    });
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: assetKeys.lists(wsId), refetchType: "active" }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["assets", wsId, "detail", "asset-result-1"], refetchType: "active" }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["assets", wsId, "detail", "asset-target-1"], refetchType: "active" }),
    );
    expect(spy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: issueKeys.assets(wsId, "issue-3"), refetchType: "active" }),
    );
  });

  it("caps trainingJobStatusCache size at MAX_TRAINING_JOB_STATUS_CACHE_SIZE", () => {
    for (let i = 0; i < MAX_TRAINING_JOB_STATUS_CACHE_SIZE + 50; i += 1) {
      onTrainingJobUpdated(qc, wsId, {
        job_id: `job-cap-${i}`,
        status: "running",
        status_changed: false,
      });
    }
    expect(getTrainingJobStatusCacheSize()).toBe(MAX_TRAINING_JOB_STATUS_CACHE_SIZE);
    clearTrainingJobStatusCache();
    expect(getTrainingJobStatusCacheSize()).toBe(0);
  });
});
