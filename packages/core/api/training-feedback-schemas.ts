import { z } from "zod";
import { trainingIterationAreas } from "./training-iteration-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
const reference = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$/);
const candidate = z.object({ version_id: id, manifest_digest: digest });
const material = z.object({ id, revision: z.number().int().positive() });
export const trainingFeedbackKinds = ["signal", "opinion", "sample", "verified_fact"] as const;
export const TrainingFeedbackSchema = z.object({
  id, actor_id: id, operation_id: id, content_digest: digest, revision: z.number().int().positive(),
  basis: z.object({
    deployment_id: id, external_id: reference, process_id: id, release_id: id, g5_review_id: id,
    acceptance_id: id, acceptance_digest: digest, model_version_id: id, model_manifest: digest, run_id: id,
    dataset_digest: digest, ontology_version: z.number().int().positive(), ontology_digest: digest, objective_digest: digest,
  }),
  access_scope: z.enum(["workspace", "maintainers", "unknown"]).catch("unknown"),
  kind: z.enum([...trainingFeedbackKinds, "unknown"]).catch("unknown"),
  state: z.enum(["recorded", "corrected", "reviewed", "unknown"]).catch("unknown"),
  summary: z.string().max(4000), correction: z.string().max(4000), review: z.string().max(4000),
  corrected_by: id.or(z.literal("")), signal_id: reference.or(z.literal("")), observed_at: timestamp, created_at: timestamp,
  material: material.nullable(), candidate: candidate.nullable(), can_correct: z.boolean().default(false), can_review: z.boolean().default(false),
}).transform(v => {
  const b = v.basis;
  const known = v.kind !== "unknown" && v.access_scope !== "unknown";
  const state = !known || (v.state !== "recorded" && (!v.corrected_by || !v.correction)) ||
    (v.state === "reviewed" && (!v.review || v.actor_id === v.corrected_by)) ? "unknown" : v.state;
  return {
    id: v.id, actorId: v.actor_id, operationId: v.operation_id, digest: v.content_digest, revision: v.revision, kind: v.kind,
    state, scope: v.access_scope, summary: v.summary, material: v.material, signalId: v.signal_id, createdAt: v.created_at,
    observedAt: v.observed_at, correction: v.correction, review: v.review, correctedBy: v.corrected_by,
    candidate: v.candidate ? { versionId: v.candidate.version_id, manifestDigest: v.candidate.manifest_digest } : null,
    canCorrect: v.can_correct && state === "recorded", canReview: v.can_review && state === "corrected",
    basis: { deploymentId: b.deployment_id, externalId: b.external_id, processId: b.process_id, releaseId: b.release_id,
      g5ReviewId: b.g5_review_id, acceptanceId: b.acceptance_id, acceptanceDigest: b.acceptance_digest,
      modelVersionId: b.model_version_id, modelManifest: b.model_manifest, runId: b.run_id, datasetDigest: b.dataset_digest,
      ontologyVersion: b.ontology_version, ontologyDigest: b.ontology_digest, objectiveDigest: b.objective_digest },
  };
});

export const TrainingFeedbackListSchema = z.object({
  deployment_id: id, items: z.array(TrainingFeedbackSchema).max(25), can_record: z.boolean().default(false), can_propose: z.boolean().default(false),
}).transform(v => ({ deploymentId: v.deployment_id, items: v.items, canRecord: v.can_record, canPropose: v.can_propose }));

export type TrainingFeedback = z.infer<typeof TrainingFeedbackSchema>;
export type TrainingFeedbackList = z.infer<typeof TrainingFeedbackListSchema>;
export type TrainingFeedbackInput =
  | { action: "record"; kind: typeof trainingFeedbackKinds[number]; summary: string; material?: { id: string; revision: number }; signalId?: string; clientToken: string }
  | { action: "correct" | "review"; summary: string; expectedRevision: number; expectedDigest: string;
      candidate?: { versionId: string; manifestDigest: string }; confirmed?: boolean; clientToken: string };
export type TrainingFeedbackIterationInput = {
  clientToken: string; expectedDigest: string; name: string; rationale: string; areas: typeof trainingIterationAreas[number][];
};
