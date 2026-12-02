import { z } from "zod";
import { TrainingReleaseRevisionSchema } from "./training-release-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const reference = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$/);
const timestamp = z.string().datetime({ offset: true });
const state = z.enum(["dispatching", "accepted", "deploying", "unknown", "unhealthy", "ready", "failed", "blocked"]).catch("unknown");
const observation = z.object({
  deployment_id: id, external_id: reference, workspace_id: id, target_environment: reference,
  target_service: reference, model_version_id: id, model_manifest: digest, program_digest: digest,
  configuration_digest: digest, release_digest: digest, connector_version: z.string().min(1).max(160),
  policy_digest: digest, validation_policy: reference, state, health_evidence: reference.or(z.literal("")),
  coverage: z.number().int().min(0).max(100), observed_at: timestamp,
});

export const TrainingDeploymentSchema = z.object({
  id, operation_id: id, initiated_by: id, approved_by: id, approval_operation: id, review_id: id,
  batch_index: z.number().int().min(0).max(19).default(0), previous_deployment_id: id.or(z.literal("")).default(""),
  plan: TrainingReleaseRevisionSchema, coverage: z.number().int().min(1).max(100), state,
  blocked_reason: z.string().default(""), external_id: reference.or(z.literal("")),
  observation: observation.nullable().default(null), reason: z.string(), created_at: timestamp,
}).refine(v => v.plan.spec.batches[v.batch_index] === v.coverage && !!v.plan.target &&
  (v.batch_index === 0) === !v.previous_deployment_id).transform(v => {
  const o = v.observation;
  const plan = v.plan;
  const verified = o && o.deployment_id === v.id && o.workspace_id === plan.workspaceId && o.external_id === v.external_id &&
    o.target_environment === plan.target?.environment && o.target_service === plan.target?.service &&
    o.model_version_id === plan.modelVersionId && o.model_manifest === plan.modelManifest && o.program_digest === plan.spec.programDigest &&
    o.configuration_digest === plan.spec.configurationDigest && o.validation_policy === plan.spec.validationPolicy &&
    o.policy_digest === plan.target?.policyDigest && o.connector_version === plan.target?.connectorVersion &&
    o.release_digest === plan.contentDigest && o.coverage <= v.coverage && Date.parse(o.observed_at) >= Date.parse(v.created_at);
  const recorded = verified && (o.state === "ready" ? Boolean(o.health_evidence) && o.coverage === v.coverage :
    ["accepted", "deploying", "unhealthy", "failed"].includes(o.state) && !o.health_evidence);
  const proven = recorded && o.state === v.state && (v.state !== "ready" || (o.health_evidence && o.coverage === v.coverage && !v.blocked_reason));
  const actualState = ["accepted", "deploying", "unhealthy", "ready", "failed"].includes(v.state) && !proven ? "unknown" : v.state;
  return {
    id: v.id, operationId: v.operation_id, initiatedBy: v.initiated_by, approvedBy: v.approved_by,
    approvalOperation: v.approval_operation, reviewId: v.review_id, plan, coverage: v.coverage, state: actualState,
    blockedReason: v.blocked_reason, externalId: recorded ? v.external_id : "", observation: recorded ? {
      state: o.state, coverage: o.coverage, healthEvidence: o.health_evidence, observedAt: o.observed_at,
    } : null,
    reason: v.reason, createdAt: v.created_at, batchIndex: v.batch_index, previousDeploymentId: v.previous_deployment_id,
  };
});

export const TrainingReleasePauseSchema = z.object({
  id, deployment_id: id, target_environment: reference, target_service: reference, paused_by: id.or(z.literal("")),
  source: z.enum(["manual", "monitoring", "unknown"]).catch("unknown"), reason: z.string().max(4000), created_at: timestamp,
  resumed_at: timestamp.nullable().default(null), resumed_by: id.or(z.literal("")).default(""),
  resume_operation_id: id.or(z.literal("")).default(""), resume_reason: z.string().max(4000).default(""),
}).transform(v => ({
  id: v.id, deploymentId: v.deployment_id, targetEnvironment: v.target_environment, targetService: v.target_service,
  pausedBy: v.paused_by, source: v.source, reason: v.reason, createdAt: v.created_at,
  resumedAt: v.resumed_at, resumedBy: v.resumed_by, resumeOperationId: v.resume_operation_id, resumeReason: v.resume_reason,
}));

export const TrainingDeploymentsSchema = z.object({
  workspace_id: id, process_id: id, items: z.array(TrainingDeploymentSchema).max(25),
  can_submit: z.boolean().default(false), can_observe: z.boolean().default(false), blocked_reason: z.string().default(""),
  advance_from: id.or(z.literal("")).default(""), can_pause: z.boolean().default(false), pauses: z.array(TrainingReleasePauseSchema).max(26).default([]),
}).refine(v => v.items.every(item => item.plan.workspaceId === v.workspace_id && item.plan.processId === v.process_id)).transform(v => {
  const previous = v.items.find(item => item.id === v.advance_from);
  const paused = previous && v.pauses.some(p => p.targetEnvironment === previous.plan.target?.environment && p.targetService === previous.plan.target?.service);
  return {
    workspaceId: v.workspace_id, processId: v.process_id, items: v.items, canObserve: v.can_observe,
    canSubmit: v.can_submit && v.can_observe && !v.blocked_reason, blockedReason: v.blocked_reason,
    canPause: v.can_pause, pauses: v.pauses,
    advanceFrom: v.can_pause && v.can_observe && !v.blocked_reason && !paused && previous?.state === "ready" &&
      previous.batchIndex + 1 < previous.plan.spec.batches.length ? previous.id : "",
  };
});

export type TrainingDeployment = z.infer<typeof TrainingDeploymentSchema>;
export type TrainingDeployments = z.infer<typeof TrainingDeploymentsSchema>;
export type TrainingDeploymentInput = { releaseId: string; contentDigest: string; reviewId: string; clientToken: string; reason: string; confirmed: boolean };
export type TrainingReleasePause = z.infer<typeof TrainingReleasePauseSchema>;
export type TrainingReleasePauseInput = Pick<TrainingDeploymentInput, "clientToken" | "confirmed" | "reason">;
