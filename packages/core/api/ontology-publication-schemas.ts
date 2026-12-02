import { z } from "zod";
import { OntologyCandidateElementSchema } from "./ontology-candidate-schemas";
const digest = z.string().regex(/^[a-f0-9]{64}$/);
export const stageCheckpoints = ["G0", "G1", "G2", "G3", "G4", "G5"] as const;
const state = z.enum(["pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
export const StageReviewPolicySchema = z.object({ checkpoint: z.enum(stageCheckpoints), revision: z.number().int().nonnegative(), reviewer_ids: z.array(z.string().uuid()), eligible_ids: z.array(z.string().uuid()).default([]) }).transform(v => ({ checkpoint: v.checkpoint, revision: v.revision, reviewerIds: v.reviewer_ids, eligibleIds: v.eligible_ids.filter(id => v.reviewer_ids.includes(id)) }));
export const StageReviewPoliciesSchema = z.object({ items: z.array(StageReviewPolicySchema), can_manage: z.boolean().default(false) }).transform(v => ({ items: v.items, canManage: v.can_manage }));
export const OntologyDefinitionChangeSchema = z.object({ kind: z.enum(["added", "changed", "removed", "unknown"]).catch("unknown"), name: z.string(), file: z.string(), before: OntologyCandidateElementSchema.nullable(), after: OntologyCandidateElementSchema.nullable() });
const event = z.object({ sequence: z.number().int().positive(), operation_id: z.string().uuid(), actor_id: z.string().uuid(), origin: z.enum(["human", "system", "unknown"]).catch("unknown"), state, reason: z.string(), created_at: z.string().datetime({ offset: true }) }).transform(v => ({ sequence: v.sequence, operationId: v.operation_id, actorId: v.actor_id, origin: v.origin, state: v.state, reason: v.reason, createdAt: v.created_at }));
export const OntologyPublicationReviewSchema = z.object({
 id: z.string().uuid(), workspace_id: z.string().uuid(), extraction_id: z.string().uuid(), checkpoint: z.literal("G0"), action: z.literal("publish"),
 content_digest: digest, ontology_version: digest, connector_versions: z.array(z.string()), target_state: z.literal("published"),
 scope: z.object({ workspace_id: z.string().uuid(), extraction_id: z.string().uuid(), sharing: z.literal("definitions_only") }),
 operation_id: z.string().uuid(), requested_by: z.string().uuid(), policy_revision: z.number().int().nonnegative(),
 candidate_revision: z.number().int().positive(), candidate_digest: digest, base_version: z.number().int().nonnegative(),
 changes: z.array(OntologyDefinitionChangeSchema), state, can_decide: z.boolean().default(false), waiting_for_reviewer: z.boolean().default(true), expires_at: z.string().datetime({ offset: true }), events: z.array(event).min(1),
}).refine(v => v.scope.workspace_id === v.workspace_id && v.scope.extraction_id === v.extraction_id && v.ontology_version === v.candidate_digest).transform(v => ({
 id: v.id, workspaceId: v.workspace_id, extractionId: v.extraction_id, checkpoint: v.checkpoint, action: v.action, contentDigest: v.content_digest,
 ontologyVersion: v.ontology_version, connectorVersions: v.connector_versions, targetState: v.target_state, scope: { workspaceId: v.scope.workspace_id, extractionId: v.scope.extraction_id, sharing: v.scope.sharing },
 operationId: v.operation_id, requestedBy: v.requested_by, policyRevision: v.policy_revision, candidateRevision: v.candidate_revision, candidateDigest: v.candidate_digest, baseVersion: v.base_version,
 changes: v.changes, state: v.state, canDecide: v.can_decide && !v.waiting_for_reviewer && ["pending", "approved"].includes(v.state) && v.events.at(-1)?.state === v.state && v.changes.every(c => c.kind !== "unknown") && v.events.every(e => e.origin !== "unknown"),
 waitingForReviewer: v.waiting_for_reviewer, expiresAt: v.expires_at, events: v.events,
}));
export const OntologyPublicationReviewsSchema = z.object({ items: z.array(OntologyPublicationReviewSchema), next_before: z.string().default("") }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export const OntologyPublicationSchema = z.object({
 name: z.string().default(""), workspace_id: z.string().uuid(), extraction_id: z.string().uuid(), version: z.number().int().positive(), review_id: z.string().uuid(), candidate_digest: digest, content_digest: digest,
 candidate_revision: z.number().int().positive(), base_version: z.number().int().nonnegative(), input_digest: digest, build_id: z.string().uuid(), engine_version: z.string(), metamodel: z.string(), consumer_contract: z.string(), consumer_contract_digest: digest,
 connector_versions: z.array(z.string()), sources: z.array(z.object({ material_id: z.string().uuid(), revision: z.number().int().positive(), sha256: digest })),
 artifacts: z.array(z.object({ name: z.string(), content: z.string() })), elements: z.array(OntologyCandidateElementSchema), changes: z.array(OntologyDefinitionChangeSchema), published_by: z.string().uuid(), published_at: z.string().datetime({ offset: true }), review_state: state, valid: z.boolean().default(false), execution_enabled: z.boolean().default(false),
}).transform(v => ({
 name: v.name, workspaceId: v.workspace_id, extractionId: v.extraction_id, version: v.version, reviewId: v.review_id, candidateDigest: v.candidate_digest, contentDigest: v.content_digest, candidateRevision: v.candidate_revision, baseVersion: v.base_version,
 inputDigest: v.input_digest, buildId: v.build_id, engineVersion: v.engine_version, metamodel: v.metamodel, consumerContract: v.consumer_contract, consumerContractDigest: v.consumer_contract_digest, connectorVersions: v.connector_versions,
 sources: v.sources.map(s => ({ materialId: s.material_id, revision: s.revision, sha256: s.sha256 })), artifacts: v.artifacts, elements: v.elements, changes: v.changes, publishedBy: v.published_by, publishedAt: v.published_at, reviewState: v.review_state,
 valid: v.valid && v.review_state === "approved" && !v.execution_enabled && v.consumer_contract === "multica-ontology-definitions/v1" && v.elements.every(e => e.capability !== "unknown") && v.changes.every(c => c.kind !== "unknown"), executionEnabled: false,
}));
export const OntologyPublicationsSchema = z.object({ items: z.array(OntologyPublicationSchema), next_before: z.number().int().nonnegative().default(0) }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type StageReviewPolicy = z.infer<typeof StageReviewPolicySchema>;
export type OntologyPublicationReview = z.infer<typeof OntologyPublicationReviewSchema>;
export type OntologyPublication = z.infer<typeof OntologyPublicationSchema>;
export type StageReviewDecision = { action: "approve" | "return" | "reject" | "revoke"; contentDigest: string; expectedEvent: number; clientToken: string; reason: string; confirmed: boolean };
export type OntologyPublicationRequest = { expectedRevision: number; candidateDigest: string; baseVersion: number; clientToken: string };

export type StageReviewPolicies = z.infer<typeof StageReviewPoliciesSchema>;
export type OntologyPublicationReviews = z.infer<typeof OntologyPublicationReviewsSchema>;
export type OntologyPublications = z.infer<typeof OntologyPublicationsSchema>;

export const OntologyPublicationLibrarySchema = z.object({ items: z.array(OntologyPublicationSchema), next_before: z.string().default("") }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type OntologyPublicationLibrary = z.infer<typeof OntologyPublicationLibrarySchema>;
