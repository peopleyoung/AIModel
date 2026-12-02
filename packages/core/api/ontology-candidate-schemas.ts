import { z } from "zod";

const digest = z.string().regex(/^[a-f0-9]{64}$/);
export const ontologyCandidateFiles = ["m1-object-model.yaml", "m2-behavior-model.yaml", "m3-rule-model.yaml", "me-event-model.yaml", "m4-scene-model.yaml", "m6-flow-model.yaml", "io-model.yaml", "cases.yaml", "manifest.json"] as const;
const summarySchema = z.object({ revision: z.number().int().positive(), created_by: z.string().uuid(), created_at: z.string(), reason: z.string(), digest });
const summaryView = (v: z.infer<typeof summarySchema>) => ({ revision: v.revision, createdBy: v.created_by, createdAt: v.created_at, reason: v.reason, digest: v.digest });
const review = z.object({
  element_id: z.string(), element_digest: digest, reviewed: z.boolean().default(false),
  evidence: z.array(z.string()).default([]), decision_ids: z.array(z.string()).default([]), reason: z.string().default(""),
}).transform(v => ({ elementId: v.element_id, elementDigest: v.element_digest, reviewed: v.reviewed, evidence: v.evidence, decisionIds: v.decision_ids, reason: v.reason }));
const issue = z.object({
  id: z.string(), element_id: z.string().default(""), kind: z.enum(["conflict", "gap", "unknown"]).catch("unknown"),
  state: z.enum(["open", "resolved", "unknown"]).catch("unknown"), description: z.string(), resolution: z.string().default(""),
}).transform(v => ({ id: v.id, elementId: v.element_id, kind: v.kind, state: v.state, description: v.description, resolution: v.resolution }));

export const OntologyCandidateElementSchema = z.object({
    id: z.string(), file: z.string(), section: z.string(), name: z.string(), label: z.string().default(""), digest,
    data: z.record(z.string(), z.unknown()), relations: z.array(z.object({ path: z.string(), target: z.string() })).default([]),
    capability: z.enum(["definition", "guidance", "unimplemented", "unknown"]).catch("unknown"), connector: z.string().default(""), capability_gap: z.string().default(""),
  }).transform(v => ({ id: v.id, file: v.file, section: v.section, name: v.name, label: v.label, digest: v.digest, data: v.data, relations: v.relations, capability: v.capability, connector: v.connector, capabilityGap: v.capability_gap }));

export const OntologyCandidateSchema = z.object({
  ...summarySchema.shape,
  extraction_id: z.string().uuid(), workspace_id: z.string().uuid(), build_id: z.string().uuid(), input_digest: digest,
  engine_version: z.string(), metamodel: z.string(), parent_revision: z.number().int().nonnegative(), latest_revision: z.number().int().positive(),
  sources: z.array(z.object({ material_id: z.string().uuid(), revision: z.number().int().positive(), sha256: digest })),
  decisions: z.array(z.object({ card_id: z.string(), revision: z.number().int().positive(), reason: z.string(), evidence: z.array(z.string()), actor_id: z.string().uuid(), created_at: z.string() })).default([]),
  artifacts: z.array(z.object({ name: z.string(), content: z.string(), sha256: digest })), reviews: z.array(review), issues: z.array(issue),
  elements: z.array(OntologyCandidateElementSchema),
  findings: z.array(z.object({ code: z.string(), file: z.string(), path: z.string(), element_id: z.string(), reference: z.string() }).transform(v => ({ code: v.code, file: v.file, path: v.path, elementId: v.element_id, reference: v.reference }))),
  validation_state: z.enum(["valid", "blocked", "unknown"]).catch("unknown"), eligible_for_g0: z.boolean().default(false),
  g0_approved: z.boolean().default(false), published: z.boolean().default(false), execution_enabled: z.boolean().default(false), enforced_constraints: z.array(z.string()).default([]),
}).transform(v => ({
  ...summaryView(v), extractionId: v.extraction_id, workspaceId: v.workspace_id, buildId: v.build_id, inputDigest: v.input_digest,
  engineVersion: v.engine_version, metamodel: v.metamodel, parentRevision: v.parent_revision, latestRevision: v.latest_revision,
  sources: v.sources.map(s => ({ materialId: s.material_id, revision: s.revision, sha256: s.sha256 })),
  decisions: v.decisions.map(d => ({ cardId: d.card_id, revision: d.revision, reason: d.reason, evidence: d.evidence, actorId: d.actor_id, createdAt: d.created_at })),
  artifacts: v.artifacts, reviews: v.reviews, issues: v.issues, elements: v.elements, findings: v.findings, validationState: v.validation_state,
  eligibleForG0: v.eligible_for_g0 && v.validation_state === "valid" && v.findings.length === 0
    && v.artifacts.length === 9 && new Set(v.artifacts.map(f => f.name)).size === 9 && ontologyCandidateFiles.every(name => v.artifacts.some(f => f.name === name))
    && v.revision === v.latest_revision && v.elements.every(e => e.capability !== "unknown")
    && v.issues.every(i => i.kind !== "unknown" && i.state === "resolved") && !v.g0_approved && !v.published && !v.execution_enabled,
  g0Approved: v.g0_approved, published: v.published, executionEnabled: v.execution_enabled, enforcedConstraints: v.enforced_constraints,
}));

export const OntologyCandidateEnvelopeSchema = z.object({ candidate: OntologyCandidateSchema.nullable() });
export const OntologyCandidateHistorySchema = z.object({ items: z.array(summarySchema.transform(summaryView)), next_before: z.number().int().nonnegative().default(0) }).transform(v => ({ items: v.items, nextBefore: v.next_before }));
export type OntologyCandidate = z.infer<typeof OntologyCandidateSchema>;
export type OntologyCandidateReview = OntologyCandidate["reviews"][number];
export type OntologyCandidateIssue = OntologyCandidate["issues"][number];
export type OntologyCandidateEnvelope = z.infer<typeof OntologyCandidateEnvelopeSchema>;
export type OntologyCandidateHistory = z.infer<typeof OntologyCandidateHistorySchema>;
export type OntologyCandidateRevisionInput = { expectedRevision: number; clientToken: string; reason: string; artifacts: { name: string; content: string }[]; reviews: OntologyCandidateReview[]; issues: OntologyCandidateIssue[] };
