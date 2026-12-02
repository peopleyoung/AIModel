import { z } from "zod";

const id = z.string().uuid();
const reference = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$/);
const score = z.number().finite().min(0).max(100);
const threshold = z.object({ alert: score, recover: score });
export const trainingMonitorKinds = ["health", "resources", "drift", "quality"] as const;
export type TrainingMonitorKind = typeof trainingMonitorKinds[number];
const rules = z.object({
  health: threshold.optional(), resources: threshold.optional(), drift: threshold.optional(), quality: threshold.optional(),
});
const event = z.object({
  id: reference, deployment_id: id, workspace_id: id, model_version_id: id, external_id: reference,
  target_environment: reference, target_service: reference, observed_at: z.string().datetime({ offset: true }),
  evidence: reference, value: score, kind: z.enum([...trainingMonitorKinds, "unknown"]).catch("unknown"),
  disposition: z.enum(["normal", "alert", "recovery_observed", "historical", "unconfigured", "unknown"]).catch("unknown"),
  policy_revision: z.number().int().positive(), pause_id: id.or(z.literal("")).default(""),
}).transform(v => ({
  id: v.id, deploymentId: v.deployment_id, workspaceId: v.workspace_id, modelVersionId: v.model_version_id,
  externalId: v.external_id, environment: v.target_environment, service: v.target_service,
  observedAt: v.observed_at, evidence: v.evidence, value: v.value, kind: v.kind, disposition: v.disposition,
  policyRevision: v.policy_revision, pauseId: v.pause_id,
}));

export const TrainingMonitoringSchema = z.object({
  deployment_id: id, state: z.enum(["enabled", "policy_required", "connector_unavailable", "historical_deployment", "unknown"]).catch("unknown"),
  revision: z.number().int().min(0), configured_by: id.or(z.literal("")),
  rules, events: z.array(event).max(25),
  can_configure: z.boolean().default(false), can_poll: z.boolean().default(false),
}).transform(v => {
  const hasRules = trainingMonitorKinds.some(kind => v.rules[kind] !== undefined);
  const state = v.state === "enabled" && (!hasRules || !v.configured_by || v.revision === 0) ? "unknown" : v.state;
  return {
    deploymentId: v.deployment_id, state, revision: v.revision, configuredBy: v.configured_by,
    rules: v.rules, events: v.events, canConfigure: v.can_configure && state !== "unknown",
    canPoll: v.can_poll && state === "enabled",
  };
});

export type TrainingMonitoring = z.infer<typeof TrainingMonitoringSchema>;
export type TrainingMonitorInput = { expectedRevision: number; rules: z.infer<typeof rules> };
