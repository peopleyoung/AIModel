export type DataProcessingJobType =
  | "merge"
  | "augment"
  | "extract_frames"
  | "clean"
  | "model_preannotate";

export type DataProcessingJobStatus =
  | "proposed"
  | "queued"
  | "running"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "dismissed";

export type AugmentOp =
  | "horizontal_flip"
  | "vertical_flip"
  | "rotate_90"
  | "rotate_180"
  | "rotate_270"
  | "brightness"
  | "contrast"
  | "gamma";

export interface DataProcessingJob {
  id: string;
  workspace_id: string;
  project_id?: string;
  chat_session_id?: string;
  issue_id?: string;
  job_type: DataProcessingJobType;
  status: DataProcessingJobStatus;
  title: string;
  source_refs: Record<string, unknown>;
  params: Record<string, unknown>;
  preview_summary: Record<string, unknown>;
  target_asset_id?: string;
  target_annotation_task_id?: string;
  suggested_name: string;
  suggested_version_label: string;
  result_asset_id?: string;
  result_version_id?: string;
  progress_current: number;
  progress_total: number;
  progress_stage: string;
  report: Record<string, unknown>;
  error_message: string;
  created_by: string;
  created_by_type: string;
  confirmed_by?: string;
  confirmed_at?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
  updated_at: string;
}

export interface LocalDirRoot {
  index: number;
  label: string;
}

export interface LocalEntry {
  root_index: number;
  relative_path: string;
  name: string;
  is_dir: boolean;
  kind: "dir" | "video" | "image" | string;
  size_bytes: number;
  mod_time: string;
}

export interface LocalEntriesResponse {
  enabled: boolean;
  root_index: number;
  path: string;
  roots: LocalDirRoot[];
  entries: LocalEntry[];
}

export interface VideoProbe {
  duration_sec: number;
  fps: number;
  width: number;
  height: number;
  codec: string;
  size_bytes: number;
  estimated_total_frames: number;
  estimated_output_frames: number;
  estimated_output_bytes: number;
}

export interface VideoProbeResponse {
  filename: string;
  probe: VideoProbe;
}

export interface QualityIssueItem {
  file_id: string;
  relative_path: string;
  reasons: string[];
  width: number;
  height: number;
  blur_variance: number;
  mean_brightness: number;
}

export interface DatasetQualityReport {
  asset_id: string;
  version_id: string;
  total_images: number;
  corrupt_count: number;
  small_count: number;
  blur_count: number;
  exposure_outlier_count: number;
  exact_dup_count: number;
  near_dup_group_count: number;
  near_dup_count: number;
  unannotated_count: number;
  out_of_bounds_ann_count: number;
  recommended_removals: number;
  sample_issues: QualityIssueItem[];
}

export interface MergePreviewResult {
  total_source_images: number;
  output_images: number;
  deduped_images: number;
  path_conflicts: number;
  merged_categories: string[];
  total_annotations: number;
  unannotated_sources: string[];
  dedup_samples: string[];
}

export interface ModelCandidate {
  asset_id: string;
  asset_name: string;
  version_id: string;
  version_label: string;
  framework?: string;
  task_type?: string;
  format?: string;
  classes: string[];
  review_status: string;
  published_at: string;
  has_weights: boolean;
  weights_relative_path?: string;
  evaluation_id?: string;
  evaluation_split?: string;
  eval_metrics?: Record<string, number>;
  metadata_metrics?: Record<string, number>;
}

export interface EvaluatedModelMatch {
  candidate: ModelCandidate;
  eligible: boolean;
  reject_reason?: string;
  label_match_kind: "exact" | "superset" | "partial" | "none" | string;
  label_mapping: Record<string, string>;
  missing_labels: string[];
  ignored_classes: string[];
  metric_source?: string;
  metric_key?: string;
  metric_priority: number;
  metric_score: number;
  has_metric: boolean;
}

export interface ModelSelectionReport {
  selection_mode: string;
  selected: EvaluatedModelMatch | null;
  candidates: EvaluatedModelMatch[];
  rejected_count: number;
}

export interface CreateDataProcessingJobInput {
  job_type: DataProcessingJobType;
  title?: string;
  project_id?: string;
  chat_session_id?: string;
  issue_id?: string;
  source_refs: Record<string, unknown>;
  params: Record<string, unknown>;
  target_asset_id?: string;
  target_annotation_task_id?: string;
  suggested_name?: string;
  suggested_version_label?: string;
  operation_id?: string;
  auto_queue?: boolean;
}
