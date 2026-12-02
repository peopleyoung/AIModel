import { z } from "zod";

const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
const optionalID = z.string().uuid().nullable().optional().transform(v => v ?? null);
const id = z.string().uuid();
export const ProcessContextSchema = z.object({
  process_id: id, plan_digest: digest, plan_review_id: id, g3_approver_id: id,
  input_approval_id: id, input_approver_id: id, input_scope_digest: digest,
  initiating_agent_id: id, initiating_task_id: id, initiating_operation_id: id,
  binding_id: id, binding_revision: z.number().int().positive(),
  ontology_digest: digest, behavior_id: z.string().min(1), connector_version: z.string().min(1),
  resources: z.object({ cpus: z.number().int().positive(), memory_mib: z.number().int().positive(), gpus: z.number().int().nonnegative() }),
  stop_conditions: z.string().min(1),
}).transform(v => ({
  processId: v.process_id, planDigest: v.plan_digest, planReviewId: v.plan_review_id, g3ApproverId: v.g3_approver_id,
  inputApprovalId: v.input_approval_id, inputApproverId: v.input_approver_id, inputScopeDigest: v.input_scope_digest,
  initiatingAgentId: v.initiating_agent_id, initiatingTaskId: v.initiating_task_id, initiatingOperationId: v.initiating_operation_id,
  bindingId: v.binding_id, bindingRevision: v.binding_revision, ontologyDigest: v.ontology_digest, behaviorId: v.behavior_id,
  connectorVersion: v.connector_version, resources: { cpus: v.resources.cpus, memoryMiB: v.resources.memory_mib, gpus: v.resources.gpus },
  stopConditions: v.stop_conditions,
}));
const RunnerSchema = z.object({ id: z.string().min(1).max(100), code_sha256: digest, environment_sha256: digest })
  .transform(v => ({ id: v.id, codeSHA256: v.code_sha256, environmentSHA256: v.environment_sha256 }));
export const AssetTrainingCapabilitiesSchema = z.object({ enabled: z.boolean().default(false), runners: z.array(RunnerSchema).max(16).default([]) })
  .transform(v => ({ enabled: v.enabled && v.runners.length > 0, runners: v.runners }));
export const AssetTrainingApprovalSchema = z.object({ approval: z.object({
  id: z.string().uuid(), version_id: z.string().uuid(), manifest_digest: digest, actor_id: z.string().uuid(),
  rationale: z.string(), created_at: timestamp, revoked_at: timestamp.nullable().default(null),
}).nullable() }).transform(v => ({ approval: v.approval ? { id: v.approval.id, versionId: v.approval.version_id,
  manifestDigest: v.approval.manifest_digest, actorId: v.approval.actor_id, rationale: v.approval.rationale,
  createdAt: v.approval.created_at, revokedAt: v.approval.revoked_at } : null }));
export const AssetTrainingRunSchema = z.object({
  id: z.string().uuid(), actor_id: z.string().uuid(), runner_id: z.string().min(1),
  state: z.enum(["queued", "preparing", "running", "collecting", "cancelling", "succeeded", "failed", "cancelled", "unknown"]).catch("unknown"),
  spec_digest: digest, config_sha256: digest, code_sha256: digest, environment_sha256: digest,
  inputs: z.array(z.object({ role: z.enum(["dataset", "base_model", "evaluation", "unknown"]).catch("unknown"),
    asset_id: z.string().uuid(), version_id: z.string().uuid(), manifest_digest: digest, approval_id: optionalID,
  })).min(1).max(3),
  output_asset_id: optionalID, output_version_id: optionalID,
  process_context: ProcessContextSchema.optional().catch(undefined),
  external_job_id: z.string().min(1).max(200).optional().catch(undefined),
  executor_state: z.enum(["queued", "running", "succeeded", "failed", "cancelled", "unknown"]).catch("unknown").optional(),
  executor_observed_at: timestamp.optional().catch(undefined),
  error_code: z.string().default(""), cancel_reason: z.string().default(""), created_at: timestamp,
  finished_at: timestamp.nullable().default(null),
}).transform(v => ({ id: v.id, actorId: v.actor_id, runnerId: v.runner_id, state: v.state, specDigest: v.spec_digest,
  configSHA256: v.config_sha256, codeSHA256: v.code_sha256, environmentSHA256: v.environment_sha256,
  inputs: v.inputs.map(i => ({ role: i.role, assetId: i.asset_id, versionId: i.version_id, manifestDigest: i.manifest_digest, approvalId: i.approval_id })),
  outputAssetId: v.output_asset_id, outputVersionId: v.output_version_id, errorCode: v.error_code, cancelReason: v.cancel_reason,
  createdAt: v.created_at, finishedAt: v.finished_at,
  ...(v.process_context ? { processContext: v.process_context, externalJobId: v.external_job_id,
    executorState: v.executor_state, executorObservedAt: v.executor_observed_at } : {}) }));
export const ProcessTrainingRunsSchema = z.object({
  workspace_id: id, process_id: id, items: z.array(AssetTrainingRunSchema).max(100),
  next_cursor: z.string().default(""),
}).refine(v => v.items.every(run => run.processContext?.processId === v.process_id))
  .transform(v => ({ workspaceId: v.workspace_id, processId: v.process_id, items: v.items, nextCursor: v.next_cursor }));
export const AssetEvaluationsSchema = z.object({ items: z.array(z.object({
  id: z.string().uuid(), training_run_id: z.string().uuid(), model_version_id: z.string().uuid(),
  dataset_version_id: z.string().uuid(), dataset_manifest: digest, split: z.string(), protocol: z.string(),
  code_sha256: digest, environment_sha256: digest, device: z.string(),
  metrics: z.record(z.string().min(1).max(100), z.number().finite()), context_digest: digest,
  source: z.enum(["executor_reported", "unknown"]).catch("unknown"), created_at: timestamp,
})).max(100) }).transform(v => ({ items: v.items.map(i => ({ id: i.id, trainingRunId: i.training_run_id,
  modelVersionId: i.model_version_id, datasetVersionId: i.dataset_version_id, datasetManifest: i.dataset_manifest,
  split: i.split, protocol: i.protocol, codeSHA256: i.code_sha256, environmentSHA256: i.environment_sha256,
  device: i.device, metrics: i.metrics, contextDigest: i.context_digest, source: i.source, createdAt: i.created_at })) }));
export type AssetTrainingCapabilities = z.infer<typeof AssetTrainingCapabilitiesSchema>;
export type AssetTrainingApproval = z.infer<typeof AssetTrainingApprovalSchema>;
export type AssetTrainingRun = z.infer<typeof AssetTrainingRunSchema>;
export type AssetEvaluations = z.infer<typeof AssetEvaluationsSchema>;

export interface AssetTrainingReference { versionId: string; manifestDigest: string }
export interface AssetTrainingSpec {
  runnerId: string; dataset: AssetTrainingReference; baseModel?: AssetTrainingReference; evaluation?: AssetTrainingReference;
  codeSHA256: string; environmentSHA256: string; config: Record<string, unknown>; outputName: string;
  framework?: string; taskType?: string; evaluationSplit?: string; evaluationProtocol?: string; evaluationCodeSHA256?: string;
  timeoutSeconds: number;
}
export function assetTrainingSpecBody(spec: AssetTrainingSpec) {
  const reference = (r: AssetTrainingReference) => ({ version_id: r.versionId, manifest_digest: r.manifestDigest });
  return { runner_id: spec.runnerId, dataset: reference(spec.dataset),
    ...(spec.baseModel ? { base_model: reference(spec.baseModel) } : {}),
    ...(spec.evaluation ? { evaluation: reference(spec.evaluation) } : {}),
    code_sha256: spec.codeSHA256, environment_sha256: spec.environmentSHA256, config: spec.config,
    output_name: spec.outputName, framework: spec.framework ?? "", task_type: spec.taskType ?? "",
    evaluation_split: spec.evaluationSplit ?? "", evaluation_protocol: spec.evaluationProtocol ?? "",
    evaluation_code_sha256: spec.evaluationCodeSHA256 ?? "", timeout_seconds: spec.timeoutSeconds };
}
