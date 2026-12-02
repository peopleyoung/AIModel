import { z } from "zod";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const time = z.string().datetime({ offset: true });
const state = z.enum(["offered", "claimed", "returned", "rejected", "unknown"]).catch("unknown");
const recipient = z.object({
  binding_id: id, revision: z.number().int().positive(), agent_id: id, role: z.string().min(1), consumer_digest: digest,
}).transform(v => ({ bindingId: v.binding_id, revision: v.revision, agentId: v.agent_id, role: v.role, consumerDigest: v.consumer_digest }));

export const TrainingHandoffSchema = z.object({
  id, process_id: id, process_revision: z.number().int().positive(), objective_digest: digest,
  stage: z.enum(["data_preparation", "unknown"]).catch("unknown"), g1_review_id: id, g1_approver_id: id,
  squad_id: id, extraction_id: id, ontology_version: z.number().int().positive(), ontology_digest: digest,
  consumer_contract: z.string(), contract_digest: digest, recipient_role: recipient, recipient_user_id: id,
  asked_by: id, task_id: id, source_task_id: id.optional(), issue_id: id.optional(), next_work: z.string().min(1),
  state, blocked_reason: z.string().default(""), created_at: time, resolved_at: time.nullable().default(null),
  resolved_by: id.optional(), resolution_reason: z.string().default(""),
  operation_id: id.optional(), resolution_operation_id: id.optional(), claim_dispatched_at: time.optional(),
  claim_attempt: z.number().int().nonnegative().nullable().default(null), can_decide: z.boolean().default(false),
}).transform(v => ({
  id: v.id, processId: v.process_id, processRevision: v.process_revision, objectiveDigest: v.objective_digest,
  stage: v.stage, g1ReviewId: v.g1_review_id, g1ApproverId: v.g1_approver_id, squadId: v.squad_id,
  extractionId: v.extraction_id, ontologyVersion: v.ontology_version, ontologyDigest: v.ontology_digest, consumerContract: v.consumer_contract,
  contractDigest: v.contract_digest, recipientRole: v.recipient_role, recipientUserId: v.recipient_user_id,
  askedBy: v.asked_by, taskId: v.task_id, sourceTaskId: v.source_task_id, issueId: v.issue_id, nextWork: v.next_work,
  state: v.state, blockedReason: v.blocked_reason, createdAt: v.created_at, resolvedAt: v.resolved_at,
  resolvedBy: v.resolved_by, resolutionReason: v.resolution_reason, claimAttempt: v.claim_attempt,
  operationId: v.operation_id, resolutionOperationId: v.resolution_operation_id, claimDispatchedAt: v.claim_dispatched_at,
  canDecide: v.can_decide && v.state === "offered" && v.stage !== "unknown" && v.consumer_contract === "multica-ontology-role/v1",
}));

export const TrainingHandoffsSchema = z.object({
  workspace_id: id, process_id: id, next_before: id.or(z.literal("")).default(""),
  items: z.array(TrainingHandoffSchema).max(25),
}).refine(v => v.items.every(h => h.processId === v.process_id)).transform(v => ({
  workspaceId: v.workspace_id, processId: v.process_id, nextBefore: v.next_before, items: v.items,
}));

export type TrainingHandoff = z.infer<typeof TrainingHandoffSchema>;
export type TrainingHandoffs = z.infer<typeof TrainingHandoffsSchema>;
export type TrainingHandoffInput = {
  clientToken: string;
  expectedRevision: number;
  taskId: string;
  sourceTaskId?: string;
  nextWork: string;
};
export type TrainingHandoffDecision = { clientToken: string; action: "return" | "reject"; reason: string };
