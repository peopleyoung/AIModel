import { z } from "zod";

const stage = z.object({ code: z.string(), state: z.string() });
const card = z.object({
  id: z.string(), revision: z.number().int().positive(), input_digest: z.string().regex(/^[a-f0-9]{64}$/),
  kind: z.enum(["semantic", "human_review", "unknown"]).default("semantic").catch("unknown"),
  prompt: z.string(), expect: z.record(z.string(), z.unknown()).default({}),
}).transform(v => ({ id: v.id, revision: v.revision, inputDigest: v.input_digest, kind: v.kind, prompt: v.prompt, expect: v.expect }));
const artifact = z.object({ name: z.string(), sha256: z.string().regex(/^[a-f0-9]{64}$/), content: z.string().default("") });
const embedding = z.object({
  id: z.string().uuid(), model: z.string().min(1).max(200), revision: z.string().min(1).max(200),
  input_digest: z.string().regex(/^[a-f0-9]{64}$/), state: z.string().default("unknown"),
}).transform(v => ({ id: v.id, model: v.model, revision: v.revision, inputDigest: v.input_digest, state: v.state }));
const decision = z.object({
  card_id: z.string(), revision: z.number().int().positive(), input_digest: z.string(), answer: z.unknown(),
  reason: z.string(), evidence: z.array(z.string()), actor_id: z.string().uuid(), created_at: z.string(),
}).transform(v => ({ cardId: v.card_id, revision: v.revision, inputDigest: v.input_digest, answer: v.answer, reason: v.reason, evidence: v.evidence, actorId: v.actor_id, createdAt: v.created_at }));

export const OntologyExtractionSchema = z.object({
  id: z.string().uuid(), workspace_id: z.string().uuid(), task_id: z.union([z.string().uuid(), z.literal("")]).default(""), build_id: z.string().uuid(),
  input_digest: z.string().regex(/^[a-f0-9]{64}$/),
  sources: z.array(z.object({ material_id: z.string().uuid(), revision: z.number().int().positive(), sha256: z.string().regex(/^[a-f0-9]{64}$/).default("") })),
  state: z.string().default("unknown"), created_at: z.string(), engine_version: z.string().default(""), metamodel: z.string().default(""),
  error_code: z.string().default(""), stages: z.array(stage).default([]), cards: z.array(card).default([]), artifacts: z.array(artifact).nullish().transform(v => v ?? []),
  gaps: z.array(z.string()).nullish().transform(v => v ?? []), decisions: z.array(decision).default([]),
  review_proposal: z.object({ id: z.string().uuid(), decision }).nullish().catch(null),
  embedding: embedding.nullish().transform(v => v ?? null),
}).transform(v => ({
  id: v.id, workspaceId: v.workspace_id, taskId: v.task_id, buildId: v.build_id, inputDigest: v.input_digest,
  sources: v.sources.map(s => ({ materialId: s.material_id, revision: s.revision, sha256: s.sha256 })), state: v.state,
  createdAt: v.created_at, engineVersion: v.engine_version, metamodel: v.metamodel, errorCode: v.error_code,
  stages: v.stages, cards: v.cards, artifacts: v.artifacts, gaps: v.gaps, decisions: v.decisions,
  embedding: v.embedding, reviewProposal: v.review_proposal ?? null,
}));

export const OntologyExtractionListSchema = z.object({ items: z.array(OntologyExtractionSchema) }).transform(v => v.items);
export type OntologyExtraction = z.infer<typeof OntologyExtractionSchema>;
export type OntologyExtractionSourceInput = { materialId: string; revision: number };
export type OntologyExtractionAnswer = { cardId: string; revision: number; inputDigest: string; answer: Record<string, unknown>; reason: string; evidence: string[] };
