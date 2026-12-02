import { z } from "zod";
import { OntologyDefinitionChangeSchema } from "./ontology-publication-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const revision = z.number().int().positive();
const version = z.object({ version: revision, content_digest: digest, contract_digest: digest })
  .transform(v => ({ version: v.version, contentDigest: v.content_digest, contractDigest: v.contract_digest }));
const mapping = z.object({ behavior_id: z.string().min(1), connector_version: z.string().min(1) })
  .transform(v => ({ behaviorId: v.behavior_id, connectorVersion: v.connector_version }));
const changes = z.array(OntologyDefinitionChangeSchema);
const role = z.object({
  binding_id: id, agent_id: id, role: z.string(), revision, before_digest: digest, after_digest: digest,
  before_mappings: z.array(mapping), after_mappings: z.array(mapping), definition_changes: changes,
  compatible: z.boolean().default(false),
}).transform(v => ({
  bindingId: v.binding_id, agentId: v.agent_id, role: v.role, revision: v.revision,
  beforeDigest: v.before_digest, afterDigest: v.after_digest, beforeMappings: v.before_mappings,
  afterMappings: v.after_mappings, definitionChanges: v.definition_changes, compatible: v.compatible,
}));

export const TrainingMigrationPreviewSchema = z.object({
  workspace_id: id, process_id: id, extraction_id: id, revision, source: version, target: version,
  changes, roles: z.array(role), blockers: z.array(z.string()), digest,
  compatible: z.boolean().default(false), can_confirm: z.boolean().default(false),
}).refine(v => v.target.version > v.source.version).transform(v => {
  const compatible = v.compatible && !v.blockers.length && v.roles.length > 0 &&
    v.source.contractDigest === v.target.contractDigest &&
    v.roles.every(role => role.compatible && role.definitionChanges.length === 0) &&
    v.changes.every(change => change.kind !== "unknown");
  return {
    workspaceId: v.workspace_id, processId: v.process_id, extractionId: v.extraction_id,
    revision: v.revision, source: v.source, target: v.target, changes: v.changes, roles: v.roles,
    blockers: v.blockers, digest: v.digest, compatible, canConfirm: compatible && v.can_confirm,
  };
});

export const TrainingMigrationReceiptSchema = z.object({
  source_revision: revision, source: version, target: version, preview_digest: digest, operation_id: id,
}).refine(v => v.source.version < v.target.version).transform(v => ({
  sourceRevision: v.source_revision, source: v.source, target: v.target, previewDigest: v.preview_digest, operationId: v.operation_id,
}));

export type TrainingMigrationPreview = z.infer<typeof TrainingMigrationPreviewSchema>;
export type TrainingMigrationReceipt = z.infer<typeof TrainingMigrationReceiptSchema>;
export type TrainingMigrationRequest = { expectedRevision: number; targetVersion: number; targetDigest: string };
export type TrainingMigrationConfirmation = TrainingMigrationRequest & { previewDigest: string; clientToken: string; reason: string };
export function trainingMigrationBody(input: TrainingMigrationRequest) {
  return { expected_revision: input.expectedRevision, target_version: input.targetVersion, target_digest: input.targetDigest };
}
