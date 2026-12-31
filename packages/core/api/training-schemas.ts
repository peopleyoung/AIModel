import { z } from "zod";
import { parseWithFallback } from "./schema";

const text = z.string().catch("");
const count = z.number().int().nonnegative().catch(0);
const finite = z.number().finite().catch(0);
const nullableText = z.string().nullable().catch(null);
const strings = z.array(z.string()).catch([]);
const labels = z.record(z.string(), z.string()).catch({});

export const TrainingJobStatusSchema = z.enum([
  "proposed", "queued", "claimed", "preparing", "running", "uploading",
  "succeeded", "failed", "cancelling", "cancelled",
]).catch("failed");

// Requests use the same closed allowlist as server/pkg/trainingrecipe/schema.json.
export const TrainingRecipeSchema = z.object({
  framework: z.literal("ultralytics"),
  task_type: z.enum(["yolo_detect", "yolo_seg"]),
  model_spec: z.enum(["yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"]),
  pretrained: z.boolean().default(true),
  pretrained_digest: z.string().regex(/^[a-f0-9]{64}$/).optional(),
  dataset_version_id: z.string().uuid(),
  base_model_version_id: z.string().uuid().nullable().optional(),
  split: z.object({ train: z.number().positive().max(1), val: z.number().positive().max(1), test: z.number().min(0).max(1), seed: z.number().int().min(0).max(2147483647) }).strict(),
  hyperparameters: z.object({
    epochs: z.number().int().min(1).max(300), batch: z.number().int().min(1).max(256),
    imgsz: z.union([z.literal(320), z.literal(416), z.literal(512), z.literal(640), z.literal(960), z.literal(1280)]),
    optimizer: z.enum(["auto", "SGD", "Adam", "AdamW"]), seed: z.number().int().min(0).max(2147483647),
    lr0: z.number().min(0.000001).max(1).optional(), lrf: z.number().min(0.001).max(1).optional(),
    momentum: z.number().min(0.6).max(0.99).optional(), weight_decay: z.number().min(0).max(0.1).optional(),
    warmup_epochs: z.number().int().min(0).max(10).optional(), patience: z.number().int().min(0).max(100).optional(),
    workers: z.number().int().min(0).max(16).optional(), amp: z.boolean().optional(), cache: z.union([z.literal(false), z.literal("disk")]).optional(),
    freeze: z.number().int().min(0).max(20).optional(), dropout: z.number().min(0).max(0.5).optional(),
  }).strict(),
  resources: z.object({ device_type: z.enum(["gpu", "cpu"]).optional(), gpu_count: z.number().int().min(0).max(8), cpu_count: z.number().int().min(1).max(64).optional(), node_selector: z.record(z.string().min(1).max(120), z.string().max(256)).default({}).refine(value => Object.keys(value).length <= 32), timeout_seconds: z.number().int().min(60).max(604800) }).strict(),
}).strict()
  .refine(r => Math.abs(r.split.train + r.split.val + r.split.test - 1) < 1e-9 && r.split.seed === r.hyperparameters.seed)
  .refine(r => (r.resources.device_type ?? "gpu") === "cpu" ? r.resources.gpu_count === 0 : r.resources.gpu_count > 0 && r.resources.cpu_count === undefined);
export type TrainingRecipe = z.infer<typeof TrainingRecipeSchema>;

export function defaultTrainingRecipe(versionId: string, taskType = "yolo_detect"): TrainingRecipe {
  return { framework: "ultralytics", task_type: taskType === "yolo_seg" ? "yolo_seg" : "yolo_detect", model_spec: "yolo11n", pretrained: true, dataset_version_id: versionId,
    split: { train: 0.8, val: 0.2, test: 0, seed: 0 }, hyperparameters: { epochs: 100, batch: 16, imgsz: 640, optimizer: "auto", seed: 0 },
    resources: { gpu_count: 1, node_selector: {}, timeout_seconds: 86400 } };
}

export const TrainingCancelProposalSchema = z.object({
  id: z.string().min(1), reason: text, version: z.number().int().positive(),
  proposed_by: text, created_at: text, job_id: text, status: text,
});
export const TrainingResultSchema = z.object({
  warnings: strings, split_manifest_digest: text,
  metrics: z.record(z.string(), z.number().finite()).catch({}),
  outputs: z.array(z.object({ relative_path: text, role: text, size: count, sha256: text })).catch([]),
  report: z.record(z.string(), z.unknown()).catch({}),
  artifacts_complete: z.boolean().catch(false),
  evaluation_context: text,
}).catch({ warnings: [], split_manifest_digest: "", metrics: {}, outputs: [], report: {}, artifacts_complete: false, evaluation_context: "" });

export const TrainingJobSchema = z.object({
  id: z.string().min(1), workspace_id: text, project_id: nullableText, version: z.number().int().positive().catch(0),
  status: TrainingJobStatusSchema, title: text, recipe: TrainingRecipeSchema.nullable().catch(null), recipe_digest: text,
  dataset_asset_id: text, dataset_version_id: text, dataset_manifest_digest: text,
  dataset_name: text, dataset_version_label: text, dataset_publication_status: text, dataset_verification_status: text, dataset_review_status: text, dataset_task_type: text, dataset_classes: strings,
  chat_session_id: nullableText, issue_id: nullableText, created_by: text, created_by_type: text,
  confirmed_by: nullableText, confirmed_at: nullableText, worker_id: nullableText,
  output_asset_id: nullableText, output_version_id: nullableText,
  progress_current: count, progress_total: count, progress_stage: text, current_epoch: count, total_epochs: count,
  last_metric_seq: count, last_log_seq: count, error_code: text, error_message: text, warnings: strings,
  pending_cancel_proposal: TrainingCancelProposalSchema.nullable().catch(null), result: TrainingResultSchema,
  created_at: text, updated_at: text, finished_at: nullableText,
});
export type TrainingJob = z.infer<typeof TrainingJobSchema>;

export const TrainingMetricSchema = z.object({
  id: text, job_id: text, workspace_id: text, sequence: z.number().int().nonnegative(), epoch: count, step: count,
  split: z.enum(["", "train", "val", "test", "system"]).catch(""), metric_name: text,
  metric_value: z.number().finite(), unit: text, recorded_at: text,
});
export type TrainingMetric = z.infer<typeof TrainingMetricSchema>;
export const TrainingLogSchema = z.object({
  id: text, job_id: text, workspace_id: text, sequence: z.number().int().nonnegative(),
  level: z.enum(["debug", "info", "warning", "warn", "error"]).catch("info"), stage: text, message: text, recorded_at: text,
});
export type TrainingLog = z.infer<typeof TrainingLogSchema>;
export const TrainingDatasetSchema = z.object({
  asset_id: text, version_id: text, name: text, version_label: text, publication_status: text, verification_status: text,
  review_status: text, format: text, task_type: text, split: text, manifest_digest: text, classes: strings, sample_count: count,
  eligible: z.boolean().catch(false), blocking_reasons: strings,
});
export type TrainingDataset = z.infer<typeof TrainingDatasetSchema>;

export const TrainingHardwareSchema = z.object({
  compute_type: z.enum(["cpu", "gpu"]).optional(), cpu_count: count,
  ordered_indices: z.array(count).catch([]), available_indices: z.array(count).catch([]),
  gpus: z.array(z.object({ index: count, model: text, memory_bytes: count, free_memory_bytes: count })).catch([]),
  p2p_matrix: z.array(z.array(z.boolean())).catch([]), host_memory_bytes: count, disk_free_bytes: count, p2p_summary: text.default(""),
  pretrained_cache: strings, recent_error: text,
}).catch({ cpu_count: 0, ordered_indices: [], available_indices: [], gpus: [], p2p_matrix: [], host_memory_bytes: 0, disk_free_bytes: 0, p2p_summary: "", pretrained_cache: [], recent_error: "" });
export const TrainingWorkerSchema = z.object({
  id: z.string().min(1), workspace_id: text, node_name: text,
  state: z.enum(["pending", "active", "draining", "offline", "revoked"]).catch("revoked"), worker_version: text,
  labels, hardware: TrainingHardwareSchema, gpu_count: count, max_parallel_jobs: count,
  active_jobs: count, token_generation: count, protocol_version: count,
  last_heartbeat_at: nullableText, last_claim_at: nullableText, registered_at: text, updated_at: text, revoked_at: nullableText,
});
export type TrainingWorker = z.infer<typeof TrainingWorkerSchema>;
export const TrainingCredentialSchema = z.object({ worker: TrainingWorkerSchema, token: z.string().min(1) });
export type TrainingCredential = z.infer<typeof TrainingCredentialSchema>;
export const TrainingPreflightSchema = z.object({
  normalized_recipe: TrainingRecipeSchema, recipe_digest: z.string().min(1), dataset_manifest_digest: text, split_manifest_digest: text,
  warnings: strings, errors: z.array(z.string()),
  estimate: z.object({ gpu_memory_bytes: count, cpu_count: count, disk_bytes: count, timeout_seconds: count, matching_workers: count }),
});
export type TrainingPreflight = z.infer<typeof TrainingPreflightSchema>;

function safeItems<T extends z.ZodType>(item: T) {
  return z.array(z.unknown()).catch([]).transform(items => items.flatMap(value => { const parsed = item.safeParse(value); return parsed.success ? [parsed.data] : []; }));
}
const TrainingReasonSchema = z.object({
  code: z.string().regex(/^[a-z][a-z0-9_]{0,95}$/),
  message: z.string().max(512).catch(""),
  count,
});
const TrainingConflictSchema = z.object({ error: text, code: text, reasons: safeItems(TrainingReasonSchema) });

export function trainingConflict(error: unknown, blockingReasons: string[] = []) {
  if (typeof error !== "object" || !error || !("status" in error) || error.status !== 409) return null;
  const body = parseWithFallback<z.infer<typeof TrainingConflictSchema>>(
    "body" in error ? error.body : null, TrainingConflictSchema, { error: "", code: "", reasons: [] },
    { endpoint: "training conflict" },
  );
  const details = new Map<string, z.infer<typeof TrainingReasonSchema>>();
  for (const reason of body.reasons) {
    if (!details.has(reason.code)) details.set(reason.code, reason);
  }
  const codes = new Set([...blockingReasons, ...details.keys()]);
  return { code: body.code, reasons: [...codes].map(code => details.get(code) ?? { code, message: "", count: 0 }) };
}

const summaryCount = z.number().int().nonnegative();
export const TrainingJobsSchema = z.object({
  items: safeItems(TrainingJobSchema).default([]),
  next_cursor: text,
  summary: z.object({ proposed: summaryCount, active: summaryCount, succeeded: summaryCount, failed: summaryCount }).nullable().catch(null),
});
export const TrainingWorkersSchema = z.object({ items: safeItems(TrainingWorkerSchema).default([]) });
export const TrainingDatasetsSchema = z.object({ items: safeItems(TrainingDatasetSchema).default([]), next_cursor: text });
export const TrainingMetricsSchema = z.object({ items: safeItems(TrainingMetricSchema).default([]), next_seq: count });
export const TrainingLogsSchema = z.object({ items: safeItems(TrainingLogSchema).default([]), next_seq: count });
export const TrainingCapabilitiesSchema = z.object({ frameworks: strings, task_types: strings, models: strings, recipe_schema: z.record(z.string(), z.unknown()).catch({}), limits: z.record(z.string(), finite).catch({}) });

export type TrainingWorkerOnboardingMode = "ssh" | "command";
export interface TrainingWorkerOnboardingInput {
  mode: TrainingWorkerOnboardingMode;
  targetHost?: string;
  targetPort?: number;
  nodeName?: string;
  labels?: Record<string, string>;
  maxParallelJobs?: number;
  sshUser?: string;
  sshPassword?: string;
  sshPrivateKey?: string;
  sshPrivateKeyPassphrase?: string;
}

const TrainingOnboardingHardwareSchema = TrainingHardwareSchema.transform(hardware => ({
  computeType: hardware.compute_type || (hardware.gpus.length > 0 ? "gpu" : "cpu"),
  cpuCount: hardware.cpu_count,
  orderedIndices: hardware.ordered_indices,
  availableIndices: hardware.available_indices,
  gpus: hardware.gpus.map(gpu => ({ index: gpu.index, model: gpu.model, memoryBytes: gpu.memory_bytes, freeMemoryBytes: gpu.free_memory_bytes })),
  p2pMatrix: hardware.p2p_matrix,
  hostMemoryBytes: hardware.host_memory_bytes,
  diskFreeBytes: hardware.disk_free_bytes,
  p2pSummary: hardware.p2p_summary,
  pretrainedCache: hardware.pretrained_cache,
  recentError: hardware.recent_error,
}));

const TrainingOnboardingStepSchema = z.object({
  name: text,
  state: text,
  started_at: text.optional(),
  finished_at: text.optional(),
  error_code: text.optional(),
  metadata: z.record(z.string(), z.unknown()).catch({}),
}).transform(step => ({
  name: step.name,
  state: step.state,
  startedAt: step.started_at,
  finishedAt: step.finished_at,
  errorCode: step.error_code,
  metadata: step.metadata,
}));

const TrainingWorkerOnboardingWireSchema = z.object({
  id: z.string().min(1),
  workspace_id: text,
  worker_id: nullableText,
  mode: text,
  state: text,
  target_host: text,
  target_port: count,
  node_name: text,
  labels,
  max_parallel_jobs: count,
  host_data_dir: text,
  current_step: text,
  steps: safeItems(TrainingOnboardingStepSchema),
  detected_hardware: TrainingOnboardingHardwareSchema,
  error_code: text,
  error_message: text,
  bootstrap_code_expires_at: nullableText,
  container_logs_tail: text,
  created_at: text,
  updated_at: text,
  finished_at: text,
  install_command: text.optional(),
});

export const TrainingWorkerOnboardingSchema = TrainingWorkerOnboardingWireSchema.transform(onboarding => ({
  id: onboarding.id,
  workspaceId: onboarding.workspace_id,
  workerId: onboarding.worker_id,
  mode: onboarding.mode,
  state: onboarding.state,
  targetHost: onboarding.target_host,
  targetPort: onboarding.target_port,
  nodeName: onboarding.node_name,
  labels: onboarding.labels,
  maxParallelJobs: onboarding.max_parallel_jobs,
  hostDataDir: onboarding.host_data_dir,
  currentStep: onboarding.current_step,
  steps: onboarding.steps,
  detectedHardware: onboarding.detected_hardware,
  errorCode: onboarding.error_code,
  errorMessage: onboarding.error_message,
  bootstrapCodeExpiresAt: onboarding.bootstrap_code_expires_at,
  containerLogsTail: onboarding.container_logs_tail,
  createdAt: onboarding.created_at,
  updatedAt: onboarding.updated_at,
  finishedAt: onboarding.finished_at,
  installCommand: onboarding.install_command,
}));
export type TrainingWorkerOnboarding = z.infer<typeof TrainingWorkerOnboardingSchema>;
export const TrainingWorkerOnboardingDeleteSchema = z.undefined();
export const TrainingWorkerOnboardingsSchema = z.object({ items: safeItems(TrainingWorkerOnboardingSchema).default([]) });
export const TrainingWorkerOnboardingConfigSchema = z.object({
  platform_public_url: text,
  worker_image: text,
  runtime_image: text,
  offline_bundles_available: z.boolean().catch(false),
  pretrained_weights_available: z.boolean().catch(false),
}).transform(config => ({
  platformPublicUrl: config.platform_public_url,
  workerImage: config.worker_image,
  runtimeImage: config.runtime_image,
  offlineBundlesAvailable: config.offline_bundles_available,
  pretrainedWeightsAvailable: config.pretrained_weights_available,
}));
export type TrainingWorkerOnboardingConfig = z.infer<typeof TrainingWorkerOnboardingConfigSchema>;

export interface TrainingJobFilters {
  q?: string;
  device_type?: "cpu" | "gpu";
  created_by_type?: "member" | "agent";
  status?: string;
  project_id?: string;
  dataset_version_id?: string;
  chat_session_id?: string;
  issue_id?: string;
  cursor?: string;
  limit?: number;
}
export interface TrainingProposalInput { recipe: TrainingRecipe; operation_id: string; title: string; auto_queue?: boolean; chat_session_id?: string; issue_id?: string }
export interface TrainingConfirmInput { version: number; recipe_digest?: string; recipe?: TrainingRecipe; reason?: string }
export interface TrainingWorkerRegistration { node_name: string; hostname?: string; labels: Record<string, string>; max_parallel_jobs: number; worker_version?: string; hardware: { compute_type?: "cpu" | "gpu"; cpu_count?: number; ordered_indices: number[]; gpus: { index: number; uuid: string; memory_bytes: number; free_memory_bytes: number }[]; p2p_matrix: boolean[][]; host_memory_bytes: number; disk_free_bytes: number } }

export const TrainingJobUpdatedSchema = z.object({
  job_id: z.string().min(1), status: TrainingJobStatusSchema.optional(), version: count.optional(),
  issue_id: nullableText.optional(), status_changed: z.boolean().optional(),
  progress_current: count.optional(), progress_total: count.optional(), progress_stage: text.optional(),
  current_epoch: count.optional(), total_epochs: count.optional(), last_metric_seq: count.optional(), last_log_seq: count.optional(), updated_at: text.optional(),
});
