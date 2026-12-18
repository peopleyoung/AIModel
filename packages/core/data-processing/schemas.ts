import { z } from "zod";
import type {
  DataProcessingJob,
  DataProcessingJobStatus,
  DataProcessingJobType,
  DatasetQualityReport,
  EvaluatedModelMatch,
  LocalEntriesResponse,
  MergePreviewResult,
  ModelSelectionReport,
  VideoProbeResponse,
} from "./types";

const JOB_TYPES = new Set<DataProcessingJobType>([
  "merge",
  "augment",
  "extract_frames",
  "clean",
  "model_preannotate",
]);

const JOB_STATUSES = new Set<DataProcessingJobStatus>([
  "proposed",
  "queued",
  "running",
  "succeeded",
  "failed",
  "cancelled",
  "dismissed",
]);

const recordSchema = z.record(z.string(), z.unknown()).catch({});

export const dataProcessingJobSchema: z.ZodType<DataProcessingJob> = z
  .object({
    id: z.string(),
    workspace_id: z.string(),
    project_id: z.string().optional(),
    chat_session_id: z.string().optional(),
    issue_id: z.string().optional(),
    job_type: z
      .string()
      .transform((v): DataProcessingJobType =>
        JOB_TYPES.has(v as DataProcessingJobType) ? (v as DataProcessingJobType) : "clean",
      ),
    status: z
      .string()
      .transform((v): DataProcessingJobStatus =>
        JOB_STATUSES.has(v as DataProcessingJobStatus) ? (v as DataProcessingJobStatus) : "failed",
      ),
    title: z.string().default(""),
    source_refs: recordSchema.default({}),
    params: recordSchema.default({}),
    preview_summary: recordSchema.default({}),
    target_asset_id: z.string().optional(),
    target_annotation_task_id: z.string().optional(),
    suggested_name: z.string().default(""),
    suggested_version_label: z.string().default(""),
    result_asset_id: z.string().optional(),
    result_version_id: z.string().optional(),
    progress_current: z.number().default(0),
    progress_total: z.number().default(0),
    progress_stage: z.string().default(""),
    report: recordSchema.default({}),
    error_message: z.string().default(""),
    created_by: z.string().default(""),
    created_by_type: z.string().default("member"),
    confirmed_by: z.string().optional(),
    confirmed_at: z.string().optional(),
    started_at: z.string().optional(),
    finished_at: z.string().optional(),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .passthrough();

export const localEntriesResponseSchema: z.ZodType<LocalEntriesResponse> = z
  .object({
    enabled: z.boolean().default(false),
    root_index: z.number().default(0),
    path: z.string().default(""),
    roots: z
      .array(z.object({ index: z.number(), label: z.string() }))
      .default([]),
    entries: z
      .array(
        z.object({
          root_index: z.number().default(0),
          relative_path: z.string().default(""),
          name: z.string().default(""),
          is_dir: z.boolean().default(false),
          kind: z.string().default("file"),
          size_bytes: z.number().default(0),
          mod_time: z.string().default(""),
        }),
      )
      .default([]),
  })
  .passthrough();

export const videoProbeResponseSchema: z.ZodType<VideoProbeResponse> = z
  .object({
    filename: z.string().default(""),
    probe: z.object({
      duration_sec: z.number().default(0),
      fps: z.number().default(0),
      width: z.number().default(0),
      height: z.number().default(0),
      codec: z.string().default(""),
      size_bytes: z.number().default(0),
      estimated_total_frames: z.number().default(0),
      estimated_output_frames: z.number().default(0),
      estimated_output_bytes: z.number().default(0),
    }),
  })
  .passthrough();

export const datasetQualityReportSchema: z.ZodType<DatasetQualityReport> = z
  .object({
    asset_id: z.string().default(""),
    version_id: z.string().default(""),
    total_images: z.number().default(0),
    corrupt_count: z.number().default(0),
    small_count: z.number().default(0),
    blur_count: z.number().default(0),
    exposure_outlier_count: z.number().default(0),
    exact_dup_count: z.number().default(0),
    near_dup_group_count: z.number().default(0),
    near_dup_count: z.number().default(0),
    unannotated_count: z.number().default(0),
    out_of_bounds_ann_count: z.number().default(0),
    recommended_removals: z.number().default(0),
    sample_issues: z
      .array(
        z.object({
          file_id: z.string().default(""),
          relative_path: z.string().default(""),
          reasons: z.array(z.string()).default([]),
          width: z.number().default(0),
          height: z.number().default(0),
          blur_variance: z.number().default(0),
          mean_brightness: z.number().default(0),
        }),
      )
      .default([]),
  })
  .passthrough();

export const mergePreviewResultSchema: z.ZodType<MergePreviewResult> = z
  .object({
    total_source_images: z.number().default(0),
    output_images: z.number().default(0),
    deduped_images: z.number().default(0),
    path_conflicts: z.number().default(0),
    merged_categories: z.array(z.string()).default([]),
    total_annotations: z.number().default(0),
    unannotated_sources: z.array(z.string()).default([]),
    dedup_samples: z.array(z.string()).default([]),
  })
  .passthrough();

const evaluatedModelMatchSchema: z.ZodType<EvaluatedModelMatch> = z
  .object({
    candidate: z.object({
      asset_id: z.string(),
      asset_name: z.string().default(""),
      version_id: z.string(),
      version_label: z.string().default(""),
      framework: z.string().optional(),
      task_type: z.string().optional(),
      format: z.string().optional(),
      classes: z.array(z.string()).default([]),
      review_status: z.string().default("unreviewed"),
      published_at: z.string().default(""),
      has_weights: z.boolean().default(false),
      weights_relative_path: z.string().optional(),
      evaluation_id: z.string().optional(),
      evaluation_split: z.string().optional(),
      eval_metrics: z.record(z.string(), z.number()).optional(),
      metadata_metrics: z.record(z.string(), z.number()).optional(),
    }),
    eligible: z.boolean().default(false),
    reject_reason: z.string().optional(),
    label_match_kind: z.string().default("none"),
    label_mapping: z.record(z.string(), z.string()).default({}),
    missing_labels: z.array(z.string()).default([]),
    ignored_classes: z.array(z.string()).default([]),
    metric_source: z.string().optional(),
    metric_key: z.string().optional(),
    metric_priority: z.number().default(99),
    metric_score: z.number().default(0),
    has_metric: z.boolean().default(false),
  })
  .passthrough();

export const modelSelectionReportSchema: z.ZodType<ModelSelectionReport> = z
  .object({
    selection_mode: z.string().default("best_matching"),
    selected: evaluatedModelMatchSchema.nullable().default(null),
    candidates: z.array(evaluatedModelMatchSchema).default([]),
    rejected_count: z.number().default(0),
  })
  .passthrough();
