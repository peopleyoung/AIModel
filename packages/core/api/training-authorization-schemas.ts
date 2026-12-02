import { z } from "zod";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const date = z.string().datetime({ offset: true });
export const TrainingAuthorizationScopeSchema = z.object({
  process_id: id,
  use: z.string(),
  dataset_digest: digest,
  ontology_digest: digest,
  inputs: z.array(z.object({
    role: z.enum(["dataset", "base_model", "evaluation"]),
    asset_id: id,
    version_id: id,
    manifest_digest: z.union([digest, z.literal("")]),
    files: z.array(z.object({
      relative_path: z.string(),
      sha256: z.union([digest, z.literal("")]),
      size_bytes: z.number().int().nonnegative().nullish(),
    })).default([]),
  })).min(1).max(3),
}).refine(v => v.inputs[0]?.role === "dataset" && new Set(v.inputs.map(i => i.role)).size === v.inputs.length)
  .transform(v => ({
    processId: v.process_id, use: v.use, datasetDigest: v.dataset_digest, ontologyDigest: v.ontology_digest,
    inputs: v.inputs.map(i => ({
      role: i.role, assetId: i.asset_id, versionId: i.version_id, manifestDigest: i.manifest_digest,
      files: i.files.map(f => ({ path: f.relative_path, sha256: f.sha256, sizeBytes: f.size_bytes })),
    })),
  }));
const approval = z.object({
  id, scope: TrainingAuthorizationScopeSchema, scope_digest: digest, actor_id: id, reason: z.string(), created_at: date,
  revoked_at: date.nullable(), revoked_by: z.union([id, z.literal("")]), revocation_reason: z.string(),
}).transform(v => ({
  id: v.id, scope: v.scope, scopeDigest: v.scope_digest, actorId: v.actor_id, reason: v.reason,
  createdAt: v.created_at, revokedAt: v.revoked_at, revokedBy: v.revoked_by, revocationReason: v.revocation_reason,
}));
export const TrainingAuthorizationSchema = z.object({
  workspace_id: id, process_id: id, scope_digest: z.union([digest, z.literal("")]),
  scope: TrainingAuthorizationScopeSchema.nullable(), approval: approval.nullable(), history: z.array(approval).max(25),
  state: z.enum(["inputs_required", "inputs_unverified", "awaiting_authorization", "authorized", "invalidated", "revoked", "unknown"]).catch("unknown"),
  g2_state: z.enum(["waiting", "ready", "pending", "frozen", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown"),
  can_authorize: z.boolean().default(false), can_revoke: z.boolean().default(false),
}).refine(v => (!v.scope || v.scope.processId === v.process_id) &&
  (!v.approval || v.approval.scopeDigest === v.scope_digest && v.approval.scope.processId === v.process_id) &&
  v.history.every(item => item.scope.processId === v.process_id))
  .transform(v => {
    const knownScope = v.scope?.use === "managed_training" && !!v.scope_digest;
    const fixed = knownScope && v.scope?.inputs.every(i => !!i.manifestDigest && i.files.length > 0 && i.files.every(f => !!f.sha256 && f.sizeBytes != null));
    return {
      workspaceId: v.workspace_id, processId: v.process_id, state: v.state, g2State: v.g2_state,
      scope: v.scope, scopeDigest: v.scope_digest, approval: v.approval, history: v.history,
      canAuthorize: !!fixed && v.can_authorize && ["awaiting_authorization", "revoked", "invalidated"].includes(v.state),
      canRevoke: knownScope && v.can_revoke && !!v.approval && ["authorized", "invalidated"].includes(v.state),
    };
  });

export type TrainingAuthorization = z.infer<typeof TrainingAuthorizationSchema>;
export type TrainingAuthorizationInput = { scopeDigest: string; clientToken: string; action: "authorize" | "revoke"; reason: string; confirmed: boolean };
