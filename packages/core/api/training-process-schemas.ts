import { z } from "zod";
import { TrainingMigrationReceiptSchema } from "./training-migration-schemas";
const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const state = z.enum(["pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
export const TrainingObjectiveSchema = z.object({ goal: z.string(), scope: z.string(), success_criteria: z.string(), evaluation_protocol: z.string() }).transform(v => ({ goal: v.goal, scope: v.scope, successCriteria: v.success_criteria, evaluationProtocol: v.evaluation_protocol }));
const role = z.object({ binding_id: id, revision: z.number().int().positive(), agent_id: id, role: z.string(), consumer_digest: digest }).transform(v => ({ bindingId: v.binding_id, revision: v.revision, agentId: v.agent_id, role: v.role, consumerDigest: v.consumer_digest }));
const revisionFields = {
 migration: TrainingMigrationReceiptSchema.optional(),
 revision: z.number().int().positive(), name: z.string(), owner_id: id, squad_id: id, extraction_id: id, version: z.number().int().positive(), ontology_digest: digest,
 consumer_contract: z.string(), contract_digest: digest, roles: z.array(role).min(1), objective: TrainingObjectiveSchema, content_digest: digest, reason: z.string(), changed_by: id, created_at: z.string().datetime({ offset: true }),
};
const revisionWire = z.object(revisionFields);
function revisionView(v: z.infer<typeof revisionWire>) {
 return { ...(v.migration ? { migration: v.migration } : {}), revision: v.revision, name: v.name, ownerId: v.owner_id, squadId: v.squad_id, extractionId: v.extraction_id, version: v.version, ontologyDigest: v.ontology_digest, consumerContract: v.consumer_contract, contractDigest: v.contract_digest, roles: v.roles, objective: v.objective, contentDigest: v.content_digest, reason: v.reason, changedBy: v.changed_by, createdAt: v.created_at, compatible: v.consumer_contract === "multica-ontology-role/v1" };
}
export const TrainingProcessRevisionSchema = revisionWire.transform(revisionView);
const event = z.object({ sequence: z.number().int().positive(), operation_id: id, actor_id: id, origin: z.enum(["human", "system", "unknown"]).catch("unknown"), state, reason: z.string(), created_at: z.string().datetime({ offset: true }) }).transform(v => ({ sequence: v.sequence, operationId: v.operation_id, actorId: v.actor_id, origin: v.origin, state: v.state, reason: v.reason, createdAt: v.created_at }));
export const TrainingProcessReviewSchema = z.object({
 id, workspace_id:id, process_id:id, content_digest: digest, revision: z.number().int().positive(), state, can_decide: z.boolean().default(false), waiting_for_reviewer: z.boolean().default(true), expires_at: z.string().datetime({ offset: true }), evidence: TrainingProcessRevisionSchema, events: z.array(event).min(1),
}).refine(v => v.evidence.contentDigest === v.content_digest && v.evidence.revision === v.revision && v.events.at(-1)?.state === v.state).transform(v => ({ id: v.id, workspaceId:v.workspace_id, processId:v.process_id, contentDigest: v.content_digest, revision: v.revision, state: v.state, canDecide: v.can_decide && v.evidence.compatible && (v.state === "pending" || v.state === "approved"), waitingForReviewer: v.waiting_for_reviewer, expiresAt: v.expires_at, evidence: v.evidence, events: v.events }));
const task = z.object({ task_id: id, issue_id: z.union([id, z.literal("")]), agent_id: id, status: z.string(), attempt: z.number().int().nonnegative(), linked_by: id }).transform(v => ({ taskId: v.task_id, issueId: v.issue_id, agentId: v.agent_id, status: v.status, attempt: v.attempt, linkedBy: v.linked_by }));
export const TrainingProcessSchema = z.object({ ...revisionFields, id, workspace_id: id, stage: z.enum(["objectives", "data_preparation", "unknown"]).catch("unknown"), blocked_reason: z.string(), can_edit: z.boolean().default(false), reviews: z.array(TrainingProcessReviewSchema), tasks: z.array(task) }).refine(v => v.reviews.every(review => review.workspaceId === v.workspace_id && review.processId === v.id)).transform(v => ({ ...revisionView(v), id: v.id, workspaceId: v.workspace_id, stage: v.stage, blockedReason: v.blocked_reason, canEdit: v.can_edit && v.consumer_contract === "multica-ontology-role/v1" && v.stage !== "unknown", reviews: v.reviews, tasks: v.tasks }));
export const TrainingProcessesSchema = z.object({ items: z.array(TrainingProcessSchema), next_before: z.union([id,z.literal("")]).default("") }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export const TrainingProcessHistorySchema = z.object({ items: z.array(TrainingProcessRevisionSchema), next_before: z.number().int().nonnegative().default(0) }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type TrainingProcess = z.infer<typeof TrainingProcessSchema>;
export type TrainingProcessReview = z.infer<typeof TrainingProcessReviewSchema>;
export type TrainingProcessRevision = z.infer<typeof TrainingProcessRevisionSchema>;
export type TrainingProcessInput = { name: string; squadId: string; ownerId: string; bindingIds: string[]; objective: TrainingProcess["objective"]; expectedRevision: number; clientToken: string; reason: string };
export function trainingProcessBody(v: TrainingProcessInput) { return { name: v.name, squad_id: v.squadId, owner_id: v.ownerId, binding_ids: v.bindingIds, objective: { goal: v.objective.goal, scope: v.objective.scope, success_criteria: v.objective.successCriteria, evaluation_protocol: v.objective.evaluationProtocol }, expected_revision: v.expectedRevision, client_token: v.clientToken, reason: v.reason }; }

export type TrainingProcesses = z.infer<typeof TrainingProcessesSchema>;
export type TrainingProcessHistory = z.infer<typeof TrainingProcessHistorySchema>;

export const TrainingProcessReviewsSchema = z.object({items:z.array(TrainingProcessReviewSchema),next_before:z.string().default("")}).transform(v=>({items:v.items,nextBefore:v.next_before}));
export type TrainingProcessReviews = z.infer<typeof TrainingProcessReviewsSchema>;

export const TrainingMigrationResultSchema = z.object({
  process: TrainingProcessSchema, receipt: TrainingMigrationReceiptSchema,
});
export type TrainingMigrationResult = z.infer<typeof TrainingMigrationResultSchema>;
