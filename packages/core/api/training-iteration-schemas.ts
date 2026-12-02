import { z } from "zod";
import { TrainingAcceptanceEventSchema, TrainingAcceptanceEvidenceSchema, TrainingTestBasisSchema } from "./training-acceptance-schemas";
import { TrainingObjectiveSchema } from "./training-process-schemas";

const id = z.string().uuid();
const digest = z.string().regex(/^[a-f0-9]{64}$/);
const timestamp = z.string().datetime({ offset: true });
export const trainingIterationAreas = ["data", "objective", "code", "parameters", "resources", "ontology"] as const;
const area = z.enum([...trainingIterationAreas, "unknown"]).catch("unknown");

export const TrainingIterationSchema = z.object({
  id, process_id: id, review_id: id, requested_by: id, proposal_digest: digest, evidence_digest: digest,
  created_at: timestamp, successor_id: id.nullable(), confirmed_by: id.optional(), confirmed_at: timestamp.optional(),
  name: z.string().min(1), rationale: z.string().min(1), areas: z.array(area).min(1).max(trainingIterationAreas.length),
  objective: TrainingObjectiveSchema, evidence: TrainingAcceptanceEvidenceSchema, return_event: TrainingAcceptanceEventSchema,
  feedback: z.object({ id, deployment_id: id, digest, candidate: z.object({ version_id: id, manifest_digest: digest }).optional() }).optional(),
  original_test: TrainingTestBasisSchema, test_basis: TrainingTestBasisSchema, test_revised: z.boolean(), test_source: z.string().default(""),
}).refine(v => v.return_event.state === (v.feedback ? "approved" : "returned") && v.return_event.origin === "human" &&
  v.evidence.run.processId === v.process_id && v.test_basis.protocol === v.objective.evaluationProtocol &&
  (v.test_revised ? !!v.test_source && v.test_basis.dataset.versionId !== v.original_test.dataset.versionId
    : v.test_basis.dataset.versionId === v.original_test.dataset.versionId &&
      v.test_basis.dataset.manifestDigest === v.original_test.dataset.manifestDigest &&
      v.test_basis.protocol === v.original_test.protocol && v.test_basis.split === v.original_test.split) &&
  (v.successor_id ? !!v.confirmed_by && !!v.confirmed_at && v.successor_id !== v.process_id : !v.confirmed_by && !v.confirmed_at))
  .transform(v => ({
    id: v.id, processId: v.process_id, reviewId: v.review_id, requestedBy: v.requested_by,
    proposalDigest: v.proposal_digest, evidenceDigest: v.evidence_digest, createdAt: v.created_at,
    successorId: v.successor_id, confirmedBy: v.confirmed_by, confirmedAt: v.confirmed_at,
    name: v.name, rationale: v.rationale, areas: v.areas, objective: v.objective, evidence: v.evidence,
    feedback: v.feedback ? { id: v.feedback.id, deploymentId: v.feedback.deployment_id, digest: v.feedback.digest } : undefined,
    returnEvent: v.return_event, originalTest: v.original_test, testBasis: v.test_basis,
    testRevised: v.test_revised, testSource: v.test_source,
  }));

export const TrainingIterationHistorySchema = z.object({
  workspace_id: id, process_id: id, items: z.array(TrainingIterationSchema).max(25),
  incoming: TrainingIterationSchema.nullable().default(null), confirmed: TrainingIterationSchema.nullable().default(null),
  next_before: id.or(z.literal("")).default(""), can_confirm: z.boolean().default(false),
}).refine(v => v.items.every(item => item.processId === v.process_id) &&
  (!v.incoming || v.incoming.successorId === v.process_id) &&
  (!v.confirmed || (v.confirmed.processId === v.process_id && !!v.confirmed.successorId)))
  .transform(v => ({
    workspaceId: v.workspace_id, processId: v.process_id, items: v.items, incoming: v.incoming, confirmed: v.confirmed,
    nextBefore: v.next_before, canConfirm: v.can_confirm && !v.confirmed && !v.items.some(item => item.successorId),
  }));

export type TrainingIteration = z.infer<typeof TrainingIterationSchema>;
export type TrainingIterationHistory = z.infer<typeof TrainingIterationHistorySchema>;
export type TrainingIterationArea = (typeof trainingIterationAreas)[number];
export type TrainingIterationInput = {
  clientToken: string;
  returnEvent: number;
  evidenceDigest: string;
  name: string;
  areas: TrainingIterationArea[];
  rationale: string;
  objective?: z.infer<typeof TrainingObjectiveSchema>;
  testRevision?: { dataset: { versionId: string; manifestDigest: string }; split: "test" | "validation"; source: string };
};
