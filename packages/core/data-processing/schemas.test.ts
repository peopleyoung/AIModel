// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  dataProcessingJobSchema,
  datasetQualityReportSchema,
  modelSelectionReportSchema,
} from "./schemas";
import type { DataProcessingJob, ModelSelectionReport } from "./types";

describe("data-processing schemas", () => {
  it("parses valid jobs and falls back safely for unknown enums", () => {
    const job = parseWithFallback<DataProcessingJob | null>(
      {
        id: "job-1",
        workspace_id: "ws-1",
        job_type: "future_unknown_type",
        status: "future_unknown_status",
        title: "扩充 3 倍",
        progress_current: 10,
        progress_total: 30,
      },
      dataProcessingJobSchema,
      null,
      { endpoint: "test" },
    );
    expect(job).not.toBeNull();
    expect(job?.job_type).toBe("clean");
    expect(job?.status).toBe("failed");
    expect(job?.progress_current).toBe(10);
  });

  it("parses model selection report with best candidate", () => {
    const report = parseWithFallback<ModelSelectionReport>(
      {
        selection_mode: "best_matching",
        rejected_count: 1,
        selected: {
          candidate: {
            asset_id: "m-1",
            asset_name: "PCB-YOLOv8",
            version_id: "v-1",
            version_label: "v1.2",
            classes: ["露铜", "脏污"],
            has_weights: true,
          },
          eligible: true,
          label_match_kind: "exact",
          label_mapping: { 露铜: "copper", 脏污: "stain" },
          metric_key: "mAP50_95",
          metric_score: 0.87,
          has_metric: true,
        },
        candidates: [],
      },
      modelSelectionReportSchema,
      { selection_mode: "best_matching", selected: null, candidates: [], rejected_count: 0 },
      { endpoint: "test" },
    );
    expect(report.selected?.candidate.asset_name).toBe("PCB-YOLOv8");
    expect(report.selected?.metric_score).toBe(0.87);
  });

  it("handles malformed quality report safely", () => {
    const rep = parseWithFallback(
      "bad-payload",
      datasetQualityReportSchema,
      {
        asset_id: "",
        version_id: "",
        total_images: 0,
        corrupt_count: 0,
        small_count: 0,
        blur_count: 0,
        exposure_outlier_count: 0,
        exact_dup_count: 0,
        near_dup_group_count: 0,
        near_dup_count: 0,
        unannotated_count: 0,
        out_of_bounds_ann_count: 0,
        recommended_removals: 0,
        sample_issues: [],
      },
      { endpoint: "test" },
    );
    expect(rep.total_images).toBe(0);
  });
});
