import { z } from "zod";
import { TrainingReleasePauseSchema, type TrainingReleasePauseInput } from "./training-deployment-schemas";

const id = z.string().uuid();
const optionalId = id.or(z.literal("")).default("");
const reference = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$/);
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
const scope = { workspace_id: id, environment: reference, service: reference };
const policy = { connector_version: z.string().min(1).max(160), policy_digest: digest, validation_policy: reference };
const version = z.object({
  external_id: reference, model_version_id: id, model_manifest: digest, program_digest: digest, configuration_digest: digest,
});
const state = z.enum(["proposed", "dispatching", "accepted", "recovering", "partial", "unknown", "failed", "verified", "blocked"]).catch("unknown");

function identity(v: z.infer<typeof version>) {
  return { externalId: v.external_id, modelVersionId: v.model_version_id, manifest: v.model_manifest,
    program: v.program_digest, configuration: v.configuration_digest };
}

export const TrainingRollbackSchema = z.object({
  id, state, operation_id: optionalId, content_digest: digest, proposed_by: id, confirmed_by: optionalId,
  reason: z.string().max(4000), created_at: timestamp, expires_at: timestamp, confirmed_at: timestamp.nullable().default(null),
  blocked_reason: z.string().default(""),
  basis: z.object({
    pause_id: id, deployment_id: id, release_id: id, g5_review_id: id, release_digest: digest, ...policy,
    impact: z.string().max(4000), plan: z.string().max(4000),
    inspection: z.object({ ...scope, current: version, target: version, coverage: z.number().int().min(1).max(100),
      feasible: z.boolean(), evidence: reference }),
  }),
  observation: z.object({ ...scope, ...policy, operation_id: id, serving: version, state: z.string(),
    observed_at: timestamp, health_evidence: reference.or(z.literal("")),
  }).nullable().default(null),
}).transform(v => {
  const b = v.basis;
  const i = b.inspection;
  const seen = v.observation;
  const matching = seen && v.confirmed_at && seen.operation_id === v.operation_id && seen.workspace_id === i.workspace_id &&
    seen.environment === i.environment && seen.service === i.service && seen.policy_digest === b.policy_digest &&
    seen.connector_version === b.connector_version && seen.validation_policy === b.validation_policy &&
    Date.parse(seen.observed_at) >= Date.parse(v.confirmed_at);
  const target = identity(i.target);
  const verified = matching && seen.state === "ready" && !!seen.health_evidence &&
    Object.entries(identity(seen.serving)).every(([key, value]) => target[key as keyof typeof target] === value);
  const valid = v.state === "verified" ? verified : !["accepted", "recovering", "partial", "failed"].includes(v.state) ||
    (matching && seen.state === v.state);
  const state = valid && (v.state === "proposed" || (v.operation_id && v.confirmed_at && v.confirmed_by)) ? v.state : "unknown";
  return {
    id: v.id, state, workspaceId: i.workspace_id, environment: i.environment, service: i.service, operationId: v.operation_id,
    pauseId: b.pause_id, deploymentId: b.deployment_id, releaseId: b.release_id, releaseDigest: b.release_digest,
    g5ReviewId: b.g5_review_id, contentDigest: v.content_digest, current: identity(i.current), target,
    impact: b.impact, plan: b.plan, coverage: i.coverage, feasible: i.feasible, inspectionEvidence: i.evidence,
    proposedBy: v.proposed_by, confirmedBy: v.confirmed_by, confirmedAt: v.confirmed_at, reason: v.reason,
    createdAt: v.created_at, expiresAt: v.expires_at, blockedReason: v.blocked_reason,
    observation: matching ? { observedAt: seen.observed_at, healthEvidence: verified ? seen.health_evidence : "",
      serving: identity(seen.serving) } : null,
  };
});

export const TrainingRollbacksSchema = z.object({
  deployment_id: id, pause: TrainingReleasePauseSchema.nullable(), items: z.array(TrainingRollbackSchema).max(25),
  can_propose: z.boolean().default(false), can_observe: z.boolean().default(false), can_resume: z.boolean().default(false),
  blocked_reason: z.string().default(""),
}).transform(v => ({
  deploymentId: v.deployment_id, pause: v.pause, items: v.items, canObserve: v.can_observe,
  canPropose: v.can_propose && v.can_observe && !!v.pause && !v.pause.resumedAt && !v.blocked_reason,
  canResume: v.can_resume && v.can_observe && !!v.pause && !v.pause.resumedAt &&
    v.items.some(r => r.state === "verified" && r.pauseId === v.pause?.id),
  blockedReason: v.blocked_reason,
}));

export type TrainingRollback = z.infer<typeof TrainingRollbackSchema>;
export type TrainingRollbacks = z.infer<typeof TrainingRollbacksSchema>;
export type TrainingRollbackDecision = TrainingReleasePauseInput & { contentDigest: string };
