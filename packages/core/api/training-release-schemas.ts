import { z } from "zod";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
const revision = z.number().int().positive();
const reference = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$/);
const state = z.enum(["waiting", "pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
const blocker = z.enum([
  "", "plan_required", "process_changed", "g4_required", "g5_required", "reviewer_required", "target_unavailable",
  "credentials_required", "monitoring_required", "rollback_required", "target_changed", "unknown",
]).catch("unknown").default("");
const target = z.object({
  environment: reference, service: reference, connector_version: z.string().min(1).max(160), policy_digest: digest,
  validation_criteria: z.string().max(4000).default(""),
  rollback_model_manifest: digest.or(z.literal("")).default(""), rollback_program_digest: digest.or(z.literal("")).default(""),
  rollback_configuration_digest: digest.or(z.literal("")).default(""),
  credentials_ready: z.boolean().default(false), monitoring_ready: z.boolean().default(false), rollback_ready: z.boolean().default(false),
}).transform(v => ({
  environment: v.environment, service: v.service, connectorVersion: v.connector_version, policyDigest: v.policy_digest,
  validationCriteria: v.validation_criteria,
  rollbackModelManifest: v.rollback_model_manifest, rollbackProgramDigest: v.rollback_program_digest,
  rollbackConfigurationDigest: v.rollback_configuration_digest,
  ready: v.credentials_ready && v.monitoring_ready && v.rollback_ready && !!v.validation_criteria &&
    !!v.rollback_model_manifest && !!v.rollback_program_digest && !!v.rollback_configuration_digest,
}));
const spec = z.object({
  target: reference, program_digest: digest, configuration_digest: digest,
  batches: z.array(z.number().int().min(1).max(100)).min(1).max(20).refine(batches =>
    batches.at(-1) === 100 && batches.slice(1).every((batch, index) => batch > batches[index]!)),
  validation_policy: reference, rollback_deployment: reference,
  impact: z.string().min(1).max(4000), rollback_plan: z.string().min(1).max(4000),
}).transform(v => ({
  target: v.target, programDigest: v.program_digest, configurationDigest: v.configuration_digest, batches: v.batches,
  validationPolicy: v.validation_policy, rollbackDeployment: v.rollback_deployment, impact: v.impact, rollbackPlan: v.rollback_plan,
}));
export const TrainingReleaseRevisionSchema = z.object({
  workspace_id: id, process_id: id, id, revision, content_digest: digest, changed_by: id, created_at: timestamp, reason: z.string(),
  run_id: id, acceptance_review_id: id, acceptance_digest: digest, model_asset_id: id,
  model_version_id: id, model_manifest: digest, ontology_version: revision, ontology_digest: digest,
  objective_digest: digest, target: target.nullable(), spec,
}).transform(v => ({
  workspaceId: v.workspace_id, processId: v.process_id, id: v.id, revision: v.revision, contentDigest: v.content_digest,
  changedBy: v.changed_by, createdAt: v.created_at, reason: v.reason, runId: v.run_id, acceptanceReviewId: v.acceptance_review_id,
  acceptanceDigest: v.acceptance_digest, modelAssetId: v.model_asset_id, modelVersionId: v.model_version_id,
  modelManifest: v.model_manifest, ontologyVersion: v.ontology_version, ontologyDigest: v.ontology_digest,
  objectiveDigest: v.objective_digest, target: v.target, spec: v.spec,
}));
const event = z.object({
  sequence: revision, operation_id: id, actor_id: id, origin: z.enum(["human", "system", "unknown"]).catch("unknown"),
  state, reason: z.string(), created_at: timestamp,
}).transform(v => ({
  sequence: v.sequence, operationId: v.operation_id, actorId: v.actor_id, origin: v.origin,
  state: v.state, reason: v.reason, createdAt: v.created_at,
}));
export const TrainingReleaseReviewSchema = z.object({
  id, state, evidence: TrainingReleaseRevisionSchema, events: z.array(event).min(1), expires_at: timestamp,
  can_decide: z.boolean().default(false),
}).refine(v => v.events.at(-1)?.state === v.state && v.state !== "waiting" &&
  v.events.every((event, index) => event.sequence === index + 1)).transform(v => ({
  id: v.id, state: v.state, evidence: v.evidence, events: v.events, expiresAt: v.expires_at,
  canDecide: v.can_decide && !!v.evidence.target?.ready && (v.state === "pending" || v.state === "approved") &&
    v.events.at(-1)?.origin === "human",
}));
export const TrainingReleaseSchema = z.object({
  workspace_id: id, process_id: id, current: TrainingReleaseRevisionSchema.nullable(), previous: TrainingReleaseRevisionSchema.nullable().default(null), reviews: z.array(TrainingReleaseReviewSchema).max(25),
  state, blocked_reason: blocker, can_edit: z.boolean().default(false), can_request: z.boolean().default(false),
}).refine(v => [v.current, v.previous, ...v.reviews.map(review => review.evidence)].every(item =>
  item === null || item.workspaceId === v.workspace_id && item.processId === v.process_id) &&
  (!v.previous || v.current?.revision === v.previous.revision + 1)).transform(v => {
  const latest = v.reviews[0];
  const matches = !!v.current && latest?.evidence.id === v.current.id && latest.evidence.contentDigest === v.current.contentDigest;
  const effective = matches && v.current?.target?.ready && latest?.events.at(-1)?.origin === "human";
  const releaseState = v.state === "approved" && !(effective && latest?.state === "approved" && !v.blocked_reason) ? "unknown" : v.state;
  return {
    workspaceId: v.workspace_id, processId: v.process_id, current: v.current, previous: v.previous,
    reviews: v.reviews.map((review, index) => ({
      ...review, canDecide: index === 0 && !!effective && review.canDecide &&
        (v.blocked_reason === "" || v.blocked_reason === "g5_required") && v.state === review.state,
    })),
    state: releaseState,
    blockedReason: v.blocked_reason, canEdit: v.can_edit && releaseState !== "unknown" && v.blocked_reason !== "unknown",
    canRequest: v.can_request && v.can_edit && !!v.current?.target?.ready && v.blocked_reason === "g5_required" &&
      !["unknown", "pending", "approved"].includes(v.state),
  };
});

export type TrainingRelease = z.infer<typeof TrainingReleaseSchema>;
export type TrainingReleaseRevision = z.infer<typeof TrainingReleaseRevisionSchema>;
export type TrainingReleaseReview = z.infer<typeof TrainingReleaseReviewSchema>;
export type TrainingReleaseSpec = z.infer<typeof spec>;
export type TrainingReleaseInput = {
  expectedRevision: number;
  clientToken: string;
  runId: string;
  acceptanceReviewId: string;
  reason: string;
  spec: TrainingReleaseSpec;
};

export function trainingReleaseBody(input: TrainingReleaseInput) {
  const v = input.spec;
  return {
    expected_revision: input.expectedRevision, client_token: input.clientToken, run_id: input.runId,
    acceptance_review_id: input.acceptanceReviewId, reason: input.reason,
    spec: {
      target: v.target, program_digest: v.programDigest, configuration_digest: v.configurationDigest,
      batches: v.batches, validation_policy: v.validationPolicy, rollback_deployment: v.rollbackDeployment,
      impact: v.impact, rollback_plan: v.rollbackPlan,
    },
  };
}
