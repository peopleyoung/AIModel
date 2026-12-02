import { z } from "zod";
import { AssetMetadataSchema } from "./asset-schemas";
const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const reference = z.object({ version_id: id, manifest_digest: z.union([digest, z.literal("")]) }).transform(v => ({ versionId: v.version_id, manifestDigest: v.manifest_digest }));
export const PreannotationReviewSchema = z.object({
  workflow_id: id,
  snapshot_digest: digest,
  source_revision: z.string().min(1),
  sample_count: z.number().int().positive(),
  unmarked_count: z.number().int().nonnegative(),
}).refine(v => v.unmarked_count <= v.sample_count).transform(v => ({
  workflowId: v.workflow_id,
  snapshotDigest: v.snapshot_digest,
  sourceRevision: v.source_revision,
  sampleCount: v.sample_count,
  unmarkedCount: v.unmarked_count,
}));
export type PreannotationReview = z.infer<typeof PreannotationReviewSchema>;
const delivery = z.object({ revision: z.string(), evidence: z.string(), latest_confirmed: z.boolean(), pending_changes: z.boolean(), preannotation: PreannotationReviewSchema.optional() }).transform(v => ({ revision: v.revision, evidence: v.evidence, latestConfirmed: v.latest_confirmed, pendingChanges: v.pending_changes, ...(v.preannotation ? { preannotation: v.preannotation } : {}) }));
const input = z.object({ dataset: reference, base_model: reference.optional(), evaluation: reference.optional(), delivery, expected_revision: z.number().int().nonnegative(), client_token: id, reason: z.string() }).transform(v => ({ dataset: v.dataset, baseModel: v.base_model, evaluation: v.evaluation, delivery: v.delivery, expectedRevision: v.expected_revision, clientToken: v.client_token, reason: v.reason }));
const annotation = z.object({ class: z.string(), box: z.array(z.number()).optional(), polygon: z.array(z.array(z.number())).optional() });
const manifest = z.object({ schema: z.string(), classes: z.array(z.string()), samples: z.array(z.object({ path: z.string(), split: z.string(), state: z.string(), annotations: z.array(annotation).nullable() })) });
const file = z.object({ id, relative_path: z.string(), role: z.string(), size_bytes: z.number().int().nonnegative().nullable(), sha256: z.union([digest, z.literal("")]), content_type: z.string() }).transform(v => ({ id: v.id, relativePath: v.relative_path, role: v.role, sizeBytes: v.size_bytes, sha256: v.sha256, contentType: v.content_type }));
const inventory = z.object({ lineage: z.array(z.object({source_version_id:id,kind:z.string()}).transform(v=>({sourceVersionId:v.source_version_id,kind:v.kind}))).default([]), role: z.enum(["dataset", "base_model", "evaluation", "unknown"]).catch("unknown"), asset_id: id, version_id: id, manifest_digest: z.union([digest, z.literal("")]), files: z.array(file).default([]), publication_status: z.string(), verification_status: z.string(), review_status: z.string(), training_authorized: z.boolean().default(false), import_receipt: z.string(), metadata: AssetMetadataSchema, review_manifest: manifest.nullable() }).transform(v => ({ lineage:v.lineage, role: v.role, assetId: v.asset_id, versionId: v.version_id, manifestDigest: v.manifest_digest, files: v.files, publicationStatus: v.publication_status, verificationStatus: v.verification_status, reviewStatus: v.review_status, trainingAuthorized: v.training_authorized, importReceipt: v.import_receipt, metadata: v.metadata, reviewManifest: v.review_manifest }));
function inputsReady(items: z.infer<typeof inventory>[], selection: z.infer<typeof input>) {
 const expected: Array<{ role: string; ref: { versionId: string; manifestDigest: string } | undefined }> = [{role:"dataset",ref:selection.dataset},{role:"base_model",ref:selection.baseModel},{role:"evaluation",ref:selection.evaluation}];
 return selection.delivery.latestConfirmed && !selection.delivery.pendingChanges && !!selection.delivery.revision.trim() && !!selection.delivery.evidence.trim() && items.length === expected.filter(entry=>entry.ref).length && expected.every(({role,ref})=> {
  if(!ref) return true;
  const matches=items.filter(item=>item.role===role);
  const item=matches[0];
  return matches.length===1 && !!item && item.versionId===ref.versionId && item.manifestDigest===ref.manifestDigest && !!ref.manifestDigest && item.publicationStatus==="published" && item.verificationStatus==="verified" && item.files.length>0 && (role==="base_model" || (
   item.reviewManifest?.schema==="multica-dataset-review/v1" &&
   ["classification", "detection", "segmentation"].includes(item.metadata.taskType) &&
   item.reviewManifest.samples.every(sample => ["reviewed", "negative"].includes(sample.state) && ["train", "validation", "test"].includes(sample.split))
  ));
 });
}
export const TrainingDatasetRevisionSchema = z.object({ revision: z.number().int().positive(), objective_digest: digest, input, inputs: z.array(inventory), content_digest: digest, delivered_by: id, delivered_at: z.string().datetime({ offset: true }) }).transform(v => ({ revision: v.revision, objectiveDigest: v.objective_digest, input: v.input, inputs: v.inputs, contentDigest: v.content_digest, deliveredBy: v.delivered_by, deliveredAt: v.delivered_at }));
const reviewState = z.enum(["pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
const event = z.object({ sequence: z.number().int().positive(), operation_id: id, actor_id: id, origin: z.enum(["human", "system", "unknown"]).catch("unknown"), state: reviewState, reason: z.string(), created_at: z.string().datetime({ offset: true }) }).transform(v => ({ sequence: v.sequence, operationId: v.operation_id, actorId: v.actor_id, origin: v.origin, state: v.state, reason: v.reason, createdAt: v.created_at }));
export const TrainingDatasetReviewSchema = z.object({ id, workspace_id: id, process_id: id, created_at: z.string().datetime({ offset: true }), state: reviewState, content_digest: digest, can_decide: z.boolean().default(false), waiting_for_reviewer: z.boolean().default(true), expires_at: z.string().datetime({ offset: true }), evidence: TrainingDatasetRevisionSchema, events: z.array(event).min(1) }).refine(v => v.evidence.contentDigest === v.content_digest && v.events.at(-1)?.state === v.state).transform(v => ({ id: v.id, workspaceId: v.workspace_id, processId: v.process_id, createdAt: v.created_at, state: v.state, contentDigest: v.content_digest, canDecide: v.can_decide && !v.waiting_for_reviewer && inputsReady(v.evidence.inputs,v.evidence.input) && v.events.at(-1)?.origin !== "unknown" && ["pending", "approved"].includes(v.state), waitingForReviewer: v.waiting_for_reviewer, expiresAt: v.expires_at, evidence: v.evidence, events: v.events }));
export const TrainingDatasetSchema = z.object({ workspace_id: id, process_id: id, current: TrainingDatasetRevisionSchema.nullable(), inputs: z.array(inventory), checks: z.array(z.object({ code: z.string(), role: z.string(), path: z.string() })), reviews: z.array(TrainingDatasetReviewSchema), state: z.enum(["waiting", "ready", "pending", "frozen", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown"), can_edit: z.boolean().default(false), can_request: z.boolean().default(false), blocked_reason: z.string() }).refine(v => v.reviews.every(r => r.workspaceId === v.workspace_id && r.processId === v.process_id)).transform(v => {
 const ready = v.state !== "unknown" && !!v.current && inputsReady(v.inputs, v.current.input) && v.checks.length === 0 && !v.blocked_reason;
 return { workspaceId: v.workspace_id, processId: v.process_id, current: v.current, inputs: v.inputs, checks: v.checks, reviews: v.reviews.map(review => ({ ...review, canDecide: review.canDecide && ready && review.contentDigest === v.current?.contentDigest })), state: v.state, canEdit: v.can_edit && v.state !== "unknown", canRequest: v.can_request && !["waiting", "pending", "frozen"].includes(v.state) && ready, blockedReason: v.blocked_reason };
});
export const TrainingDatasetHistorySchema = z.object({ items: z.array(TrainingDatasetRevisionSchema), next_before: z.number().int().nonnegative().default(0) }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type TrainingDataset = z.infer<typeof TrainingDatasetSchema>;
export type TrainingDatasetRevision = z.infer<typeof TrainingDatasetRevisionSchema>;
export type TrainingDatasetReview = z.infer<typeof TrainingDatasetReviewSchema>;
export type TrainingDatasetInput = z.infer<typeof input>;
export function trainingDatasetBody(v: TrainingDatasetInput) {
 const proof = v.delivery.preannotation;
 const ref = (r: TrainingDatasetInput["dataset"] | undefined) => r ? { version_id: r.versionId, manifest_digest: r.manifestDigest } : undefined;
 return { dataset: ref(v.dataset), base_model: ref(v.baseModel), evaluation: ref(v.evaluation), delivery: { revision: v.delivery.revision, evidence: v.delivery.evidence, latest_confirmed: v.delivery.latestConfirmed, pending_changes: v.delivery.pendingChanges, ...(proof ? { preannotation: { workflow_id: proof.workflowId, snapshot_digest: proof.snapshotDigest, source_revision: proof.sourceRevision, sample_count: proof.sampleCount, unmarked_count: proof.unmarkedCount } } : {}) }, expected_revision: v.expectedRevision, client_token: v.clientToken, reason: v.reason };
}

export type TrainingDatasetHistory = z.infer<typeof TrainingDatasetHistorySchema>;

export const TrainingDatasetReviewsSchema = z.object({ items: z.array(TrainingDatasetReviewSchema), next_before: z.string().default("") }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type TrainingDatasetReviews = z.infer<typeof TrainingDatasetReviewsSchema>;
