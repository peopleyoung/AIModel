import { z } from "zod";
import { OntologyBehaviorMappingSchema, OntologyExecutionPolicySchema, type OntologyBehaviorMapping } from "./ontology-execution-schemas";
import { OntologyCandidateElementSchema } from "./ontology-candidate-schemas";

const digest = z.string().regex(/^[a-f0-9]{64}$/);
const state = z.enum(["active", "revoked", "unknown"]).catch("unknown");
const moduleSchema = z.object({ name: z.string(), element_ids: z.array(z.string()) })
  .transform(v => ({ name: v.name, elementIds: v.element_ids }));

export type OntologyRoleBindingInput = {
  squadId: string; agentId: string; extractionId: string; version: number; contentDigest: string;
  behaviorMappings?: OntologyBehaviorMapping[];
  role: string; elementIds: string[]; modules: { name: string; elementIds: string[] }[];
  state: "active" | "revoked"; expectedRevision: number; clientToken: string;
};

const inputSchema = z.object({
  behavior_mappings: z.array(OntologyBehaviorMappingSchema).default([]),
  squad_id: z.string().uuid(), agent_id: z.string().uuid(), extraction_id: z.string().uuid(), version: z.number().int().positive(),
  content_digest: digest, role: z.string(), element_ids: z.array(z.string()), modules: z.array(moduleSchema),
  state, expected_revision: z.number().int().nonnegative(), client_token: z.string().uuid(),
}).transform(v => ({ behaviorMappings: v.behavior_mappings, squadId: v.squad_id, agentId: v.agent_id, extractionId: v.extraction_id, version: v.version, contentDigest: v.content_digest,
  role: v.role, elementIds: v.element_ids, modules: v.modules, state: v.state, expectedRevision: v.expected_revision, clientToken: v.client_token }));

export const OntologyRoleConsumerSchema = z.object({
  contract: z.string(), workspace_id: z.string().uuid(), squad_id: z.string().uuid(), agent_id: z.string().uuid(),
  extraction_id: z.string().uuid(), version: z.number().int().positive(), content_digest: digest, contract_digest: digest,
  role: z.string(), modules: z.array(moduleSchema), elements: z.array(OntologyCandidateElementSchema).min(1),
  connector_versions: z.array(z.string()), execution_enabled: z.boolean().default(false),
}).refine(v => new Set(v.elements.map(e => e.id)).size === v.elements.length &&
  v.elements.every(e => e.relations.every(r => v.elements.some(target => target.id === r.target))) &&
  v.modules.every(m => m.elementIds.every(id => v.elements.some(e => e.id === id))))
  .transform(v => ({ contract: v.contract, workspaceId: v.workspace_id, squadId: v.squad_id, agentId: v.agent_id,
  extractionId: v.extraction_id, version: v.version, contentDigest: v.content_digest, contractDigest: v.contract_digest,
  role: v.role, modules: v.modules, elements: v.elements, connectorVersions: v.connector_versions,
  compatible: v.contract === "multica-ontology-role/v1" && !v.execution_enabled && v.elements.every(e => e.capability !== "unknown"),
  executionEnabled: false,
}));

export const OntologyRoleBindingSchema = z.object({
  execution: OntologyExecutionPolicySchema.optional(),
  id: z.string().uuid(), workspace_id: z.string().uuid(), squad_id: z.string().uuid(), agent_id: z.string().uuid(), revision: z.number().int().positive(),
  state, input: inputSchema, consumer: OntologyRoleConsumerSchema, consumer_digest: digest,
  created_by: z.string().uuid(), created_at: z.string().datetime({ offset: true }), usable: z.boolean().default(false), blocked_reason: z.string().default(""),
}).refine(v => v.consumer.workspaceId === v.workspace_id && v.consumer.squadId === v.squad_id && v.consumer.agentId === v.agent_id &&
  v.input.squadId === v.squad_id && v.input.agentId === v.agent_id && v.input.extractionId === v.consumer.extractionId &&
  v.input.version === v.consumer.version && v.input.contentDigest === v.consumer.contentDigest && v.state === v.input.state &&
  v.input.role === v.consumer.role && JSON.stringify(v.input.modules) === JSON.stringify(v.consumer.modules) &&
  v.input.expectedRevision === v.revision - 1 && v.input.behaviorMappings.every(m => v.consumer.elements.some(e => e.id === m.behaviorId && e.section === "behaviors")) && (!v.execution || JSON.stringify(v.execution.mappings) === JSON.stringify(v.input.behaviorMappings)) && v.input.elementIds.every(id => v.consumer.elements.some(e => e.id === id)))
  .transform(v => ({ execution: v.execution ?? null, id: v.id, workspaceId: v.workspace_id, squadId: v.squad_id, agentId: v.agent_id, revision: v.revision,
    state: v.state, input: v.input, consumer: v.consumer, consumerDigest: v.consumer_digest, createdBy: v.created_by, createdAt: v.created_at,
    usable: v.usable && v.state === "active" && v.consumer.compatible, blockedReason: v.blocked_reason }));

export const OntologyRoleBindingsSchema = z.object({ items: z.array(OntologyRoleBindingSchema), can_manage: z.boolean().default(false) })
  .transform(v => ({ items: v.items, canManage: v.can_manage }));
export const OntologyRolePreviewSchema = z.object({ execution: OntologyExecutionPolicySchema.optional(), consumer: OntologyRoleConsumerSchema, consumer_digest: digest, execution_enabled: z.boolean().default(false) })
  .transform(v => ({ execution: v.execution ?? null, consumer: v.consumer, consumerDigest: v.consumer_digest, compatible: v.consumer.compatible && !v.execution_enabled }));

export type OntologyRoleConsumer = z.infer<typeof OntologyRoleConsumerSchema>;
export type OntologyRoleBinding = z.infer<typeof OntologyRoleBindingSchema>;
export type OntologyRoleBindings = z.infer<typeof OntologyRoleBindingsSchema>;
export type OntologyRolePreview = z.infer<typeof OntologyRolePreviewSchema>;

export function ontologyRoleBindingBody(input: OntologyRoleBindingInput) {
  return {
    ...(input.behaviorMappings?.length ? { behavior_mappings: input.behaviorMappings.map(m => ({ behavior_id: m.behaviorId, connector_version: m.connectorVersion })) } : {}), squad_id: input.squadId, agent_id: input.agentId, extraction_id: input.extractionId, version: input.version, content_digest: input.contentDigest,
    role: input.role, element_ids: input.elementIds, modules: input.modules.map(m => ({ name: m.name, element_ids: m.elementIds })),
    state: input.state, expected_revision: input.expectedRevision, client_token: input.clientToken };
}
