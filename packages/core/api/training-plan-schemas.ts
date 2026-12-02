import { z } from "zod";
import { assetTrainingSpecBody, type AssetTrainingSpec } from "./asset-training-schemas";
import { TrainingAuthorizationScopeSchema } from "./training-authorization-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const resources = z.object({ cpus: z.number().int().positive(), memory_mib: z.number().int().positive(), gpus: z.number().int().nonnegative() })
  .transform(v => ({ cpus: v.cpus, memoryMiB: v.memory_mib, gpus: v.gpus }));
const reference = z.object({ version_id: id, manifest_digest: digest }).transform(v => ({ versionId: v.version_id, manifestDigest: v.manifest_digest }));
const config = z.record(z.string(), z.union([z.string(), z.number().finite(), z.boolean()]));
const spec = z.object({
  runner_id: z.string().min(1), dataset: reference, base_model: reference.optional(), evaluation: reference.optional(),
  code_sha256: digest, environment_sha256: digest, config, output_name: z.string().min(1),
  framework: z.string().optional(), task_type: z.string().optional(),
  evaluation_split: z.string().optional(), evaluation_protocol: z.string().optional(), evaluation_code_sha256: digest.optional(),
  timeout_seconds: z.number().int().min(60).max(604800),
}).transform(v => ({
  runnerId: v.runner_id, dataset: v.dataset, baseModel: v.base_model, evaluation: v.evaluation,
  codeSHA256: v.code_sha256, environmentSHA256: v.environment_sha256, config: v.config, outputName: v.output_name,
  framework: v.framework, taskType: v.task_type, evaluationSplit: v.evaluation_split,
  evaluationProtocol: v.evaluation_protocol, evaluationCodeSHA256: v.evaluation_code_sha256, timeoutSeconds: v.timeout_seconds,
}));
const revision = z.object({
  revision: z.number().int().positive(), content_digest: digest, dataset_digest: digest, ontology_digest: digest,
  input: z.object({ spec, resources, stop_conditions: z.string().min(1), reason: z.string().min(1) }),
  changed_by: id, changed_at: z.string().datetime({ offset: true }),
}).transform(v => ({
  revision: v.revision, contentDigest: v.content_digest, datasetDigest: v.dataset_digest, ontologyDigest: v.ontology_digest,
  spec: v.input.spec, resources: v.input.resources, stopConditions: v.input.stop_conditions, reason: v.input.reason,
  changedBy: v.changed_by, changedAt: v.changed_at,
}));
const reviewState = z.enum(["pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
const event = z.object({
  sequence: z.number().int().positive(), state: reviewState, reason: z.string(), actor_id: id, created_at: z.string().datetime({ offset: true }),
}).transform(v => ({ sequence: v.sequence, state: v.state, reason: v.reason, actorId: v.actor_id, createdAt: v.created_at }));
export const TrainingPlanReviewSchema = z.object({
  id, content_digest: digest, state: reviewState, waiting_for_reviewer: z.boolean().default(true),
  can_decide: z.boolean().default(false), evidence: revision, events: z.array(event).min(1),
}).refine(v => v.evidence.contentDigest === v.content_digest && v.events.at(-1)?.state === v.state)
  .transform(v => ({
    id: v.id, contentDigest: v.content_digest, state: v.state, waitingForReviewer: v.waiting_for_reviewer,
    canDecide: v.can_decide && !v.waiting_for_reviewer && ["pending", "approved"].includes(v.state), evidence: v.evidence, events: v.events,
  }));
export const TrainingPlanSchema = z.object({
  workspace_id: id, process_id: id,
  state: z.enum(["waiting", "ready", "pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown"),
  blocked_reason: z.string(), authorization_state: z.enum(["inputs_required", "inputs_unverified", "awaiting_authorization", "authorized", "invalidated", "revoked", "unknown"]).catch("unknown"),
  dataset: TrainingAuthorizationScopeSchema.nullable(), current: revision.nullable(),
  revisions: z.array(revision).max(25), reviews: z.array(TrainingPlanReviewSchema).max(25),
  runners: z.array(z.object({ id: z.string(), code_sha256: digest, environment_sha256: digest, resources, config_keys: z.array(z.string()) })),
  can_edit: z.boolean().default(false), can_request: z.boolean().default(false),
}).refine(v => !v.dataset || v.dataset.processId === v.process_id)
  .transform(v => {
    const edit = v.can_edit && v.state !== "unknown" && v.dataset?.use === "managed_training" && v.runners.length > 0;
    const reviewable = v.state !== "unknown" && !v.blocked_reason && v.current?.datasetDigest === v.dataset?.datasetDigest;
    return {
      workspaceId: v.workspace_id, processId: v.process_id, state: v.state, blockedReason: v.blocked_reason, authorizationState: v.authorization_state,
      dataset: v.dataset, current: v.current, revisions: v.revisions,
      reviews: v.reviews.map(r => ({ ...r, canDecide: !!reviewable && r.canDecide && v.current?.contentDigest === r.contentDigest })),
      runners: v.runners.map(r => ({ id: r.id, codeSHA256: r.code_sha256, environmentSHA256: r.environment_sha256, resources: r.resources, configKeys: r.config_keys })),
      canEdit: edit, canRequest: edit && v.can_request && !!reviewable && !!v.current,
    };
  });

export type TrainingPlan = z.infer<typeof TrainingPlanSchema>;
export type TrainingPlanRevision = z.infer<typeof revision>;
export type TrainingPlanReview = z.infer<typeof TrainingPlanReviewSchema>;
export type TrainingPlanInput = {
  spec: AssetTrainingSpec;
  resources: z.infer<typeof resources>;
  stopConditions: string;
  reason: string;
  expectedRevision: number;
  clientToken: string;
};
export function trainingPlanBody(input: TrainingPlanInput) {
  return {
    spec: assetTrainingSpecBody(input.spec),
    resources: { cpus: input.resources.cpus, memory_mib: input.resources.memoryMiB, gpus: input.resources.gpus },
    stop_conditions: input.stopConditions, reason: input.reason, expected_revision: input.expectedRevision, client_token: input.clientToken,
  };
}
