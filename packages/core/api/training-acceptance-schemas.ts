import { z } from "zod";
import { ProcessContextSchema } from "./asset-training-schemas";
import { TrainingObjectiveSchema } from "./training-process-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
const state = z.enum(["pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown");
const sample = z.object({ path: z.string().min(1), analysis: z.string().min(1) });
const testDataset = z.object({ version_id: id, manifest_digest: digest })
  .transform(v => ({ versionId: v.version_id, manifestDigest: v.manifest_digest }));
const metrics = z.record(z.string().min(1).max(100), z.number().finite());

export const TrainingEvaluationEvidenceSchema = z.object({
  id, run_id: id, model_version_id: id, model_manifest: digest,
  dataset: testDataset, split: z.string().min(1), protocol: z.string().min(1),
  code_sha256: digest, environment_sha256: digest, device: z.string().min(1),
  status: z.enum(["completed", "failed", "unknown"]).catch("unknown"),
  source: z.enum(["executor_reported", "independent_verification", "unknown"]).catch("unknown"),
  recorded_at: timestamp, recorded_by: id.or(z.literal("")).default(""),
  metrics, reference: z.string().default(""), limitations: z.string().default(""),
  errors: z.array(sample).max(30).default([]), comparison_digest: digest.or(z.literal("")).default(""), digest,
}).refine(v => {
  const count = Object.keys(v.metrics).length;
  return count <= 30 && (v.status !== "completed" || count > 0) &&
    (v.status !== "failed" || count === 0) && (v.source !== "independent_verification" || !!v.recorded_by);
}).transform(v => ({
  id: v.id, runId: v.run_id, modelVersionId: v.model_version_id, modelManifest: v.model_manifest,
  dataset: v.dataset, split: v.split, protocol: v.protocol, codeSHA256: v.code_sha256,
  environmentSHA256: v.environment_sha256, device: v.device, status: v.status, source: v.source,
  recordedAt: v.recorded_at, recordedBy: v.recorded_by, metrics: v.metrics, reference: v.reference, limitations: v.limitations,
  errors: v.errors, comparisonDigest: v.status === "completed" && v.source !== "unknown" ? v.comparison_digest : "", digest: v.digest,
}));

const modelFields = {
  asset_id: id, model_version_id: id, manifest_digest: digest,
  files: z.array(z.object({
    relative_path: z.string().min(1), role: z.string().min(1), sha256: digest,
    size_bytes: z.number().int().nonnegative(), content_type: z.string().default(""),
  })).min(1).max(1000),
};
function modelView(v: z.infer<z.ZodObject<typeof modelFields>>) {
  return {
    assetId: v.asset_id, modelVersionId: v.model_version_id, manifestDigest: v.manifest_digest,
    files: v.files.map(f => ({ path: f.relative_path, role: f.role, sha256: f.sha256, sizeBytes: f.size_bytes, contentType: f.content_type })),
  };
}
const model = z.object(modelFields).transform(modelView);
export const TrainingAcceptanceEvidenceSchema = z.object({
  ...modelFields, evaluation: TrainingEvaluationEvidenceSchema, objective: TrainingObjectiveSchema,
  objective_digest: digest, dataset_digest: digest, run: ProcessContextSchema, training_run_id: id, training_spec_digest: digest,
}).refine(v => v.evaluation.runId === v.training_run_id && v.evaluation.modelVersionId === v.model_version_id &&
  v.evaluation.modelManifest === v.manifest_digest).transform(v => ({
  ...modelView(v), evaluation: v.evaluation, objective: v.objective, objectiveDigest: v.objective_digest,
  datasetDigest: v.dataset_digest, run: v.run, trainingRunId: v.training_run_id, trainingSpecDigest: v.training_spec_digest,
}));
export const TrainingAcceptanceEventSchema = z.object({
  sequence: z.number().int().positive(), state, actor_id: id, created_at: timestamp, reason: z.string(),
  origin: z.enum(["human", "system", "unknown"]).catch("unknown"),
}).transform(v => ({ sequence: v.sequence, state: v.state, actorId: v.actor_id, createdAt: v.created_at, reason: v.reason, origin: v.origin }));

export const TrainingAcceptanceReviewSchema = z.object({
  id, content_digest: digest, state, evidence: TrainingAcceptanceEvidenceSchema, events: z.array(TrainingAcceptanceEventSchema).min(1),
  waiting_for_reviewer: z.boolean().default(true), can_decide: z.boolean().default(false), can_approve: z.boolean().default(false),
}).refine(v => v.events.at(-1)?.state === v.state).transform(v => {
  const canDecide = v.can_decide && !v.waiting_for_reviewer && (v.state === "pending" || v.state === "approved") &&
    v.evidence.evaluation.source !== "unknown" && v.evidence.evaluation.status !== "unknown";
  return {
    id: v.id, contentDigest: v.content_digest, state: v.state, evidence: v.evidence, events: v.events,
    waitingForReviewer: v.waiting_for_reviewer, canDecide, canApprove: canDecide && v.can_approve &&
      v.state === "pending" && v.evidence.evaluation.status === "completed" &&
      v.evidence.evaluation.protocol === v.evidence.objective.evaluationProtocol,
  };
});

export const TrainingTestBasisSchema = z.object({
  asset_id: id, dataset: testDataset, split: z.string().min(1), protocol: z.string().min(1),
}).transform(v => ({ assetId: v.asset_id, dataset: v.dataset, split: v.split, protocol: v.protocol }));

export const TrainingRunAcceptanceSchema = z.object({
  workspace_id: id, process_id: id, run_id: id,
  state: z.enum(["waiting", "missing_evidence", "ready", "pending", "approved", "returned", "rejected", "revoked", "expired", "invalidated", "unknown"]).catch("unknown"),
  blocked_reason: z.string().default(""), model: model.nullable().default(null), accepted: TrainingAcceptanceEvidenceSchema.nullable().default(null),
  test_basis: TrainingTestBasisSchema.nullable().default(null),
  evaluations: z.array(TrainingEvaluationEvidenceSchema).max(51).default([]),
  reviews: z.array(TrainingAcceptanceReviewSchema).max(25).default([]),
  can_propose_iteration: z.boolean().default(false),
  can_record: z.boolean().default(false), can_request: z.boolean().default(false),
}).refine(v => v.evaluations.every(report => report.runId === v.run_id) &&
  v.reviews.every(review => review.evidence.trainingRunId === v.run_id && review.evidence.run.processId === v.process_id) &&
  (!v.accepted || (v.accepted.trainingRunId === v.run_id && v.accepted.run.processId === v.process_id)))
  .transform(v => {
    const current = !!v.model && !!v.test_basis && v.state !== "unknown" && !v.blocked_reason;
    const latest = v.reviews[0];
    return {
      workspaceId: v.workspace_id, processId: v.process_id, runId: v.run_id, state: v.state,
      blockedReason: v.blocked_reason, model: v.model, evaluations: v.evaluations,
      testBasis: v.test_basis,
      canProposeIteration: current && v.can_propose_iteration && latest?.state === "returned" && latest.events.at(-1)?.origin === "human",
      accepted: current && v.state === "approved" && latest?.state === "approved" && latest.events.at(-1)?.origin === "human" &&
        v.accepted && v.accepted.evaluation.digest === latest.evidence.evaluation.digest &&
        v.accepted.modelVersionId === v.model?.modelVersionId && v.accepted.manifestDigest === v.model?.manifestDigest &&
        v.accepted.evaluation.status === "completed" && v.accepted.evaluation.source !== "unknown" ? v.accepted : null,
      reviews: v.reviews.map(review => ({ ...review, canDecide: current && review.canDecide, canApprove: current && review.canApprove })),
      canRecord: current && v.can_record, canRequest: current && v.can_request && v.evaluations.some(report =>
        report.source !== "unknown" && report.status !== "unknown" && report.modelManifest === v.model?.manifestDigest),
    };
  });

export type TrainingRunAcceptance = z.infer<typeof TrainingRunAcceptanceSchema>;
export type TrainingAcceptanceReview = z.infer<typeof TrainingAcceptanceReviewSchema>;
export type TrainingEvaluationEvidence = z.infer<typeof TrainingEvaluationEvidenceSchema>;
export type TrainingEvaluationInput = {
  clientToken: string;
  protocol: string;
  codeSHA256: string;
  environmentSHA256: string;
  device: string;
  status: "completed" | "failed";
  metrics: Record<string, number>;
  reference: string;
  limitations: string;
  errors: z.infer<typeof sample>[];
};
