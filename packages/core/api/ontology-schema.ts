import { z } from "zod";

const id = z.string().min(1);
const fields = z.record(z.string(), z.unknown());

export const ontologyExtractionSchema = z.object({
  id,
  domain: z.string(),
  stage: z.enum(["preparing", "materials_review", "building", "candidate", "published", "unknown"]).catch("unknown"),
  revision: z.number().int().positive(),
  dimensions: z.number().int().nonnegative().default(0),
  materials: z.array(z.object({
    attachment_id: id,
    message_id: id,
    filename: z.string(),
    sha256: z.string(),
    start_line: z.number().int().positive().optional(),
    end_line: z.number().int().positive().optional(),
  })),
  result: fields.default({}),
  candidate: z.record(z.string(), z.string()).optional(),
});

export const ontologyActionSchema = z.object({
  extraction: ontologyExtractionSchema,
  result: fields.optional(),
});

export const ontologyTaskCardsSchema = z.object({
  asks_human: z.array(z.object({
    task_id: id,
    prompt: z.string(),
    why: z.string(),
    expect: z.string(),
  })).default([]),
  pending: z.object({
    high_signal: z.array(z.object({ card_id: id, question: z.string() })),
  }).optional(),
  manual_cards: z.array(z.object({
    card_id: id,
    kind: z.string(),
    target: z.string(),
    question: z.string(),
    reason: z.string().default(""),
    source: z.string().default(""),
    options: z.array(z.string()).default([]),
    recommended_default: z.string().optional(),
    proposed_parent: z.string().optional(),
  })).optional(),
});

export type OntologyTaskCards = z.infer<typeof ontologyTaskCardsSchema>;

export const ontologyEvidenceSchema = z.object({
  text: z.string(),
  filename: z.string().optional(),
  start_line: z.number().int().positive().optional(),
  end_line: z.number().int().positive().optional(),
});

export const ontologyAgentConfigSchema = z.object({
  extraction_enabled: z.boolean().default(false),
  binding: z.object({
    project_id: id.optional(),
    version_id: id.optional(),
    tools: z.record(z.string(), z.string()).default({}),
    remote_tools: z.record(z.string(), z.object({ server_id: id, name: z.string() })).optional(),
  }),
});

export const publishedOntologiesSchema = z.array(z.object({
  id,
  domain: z.string(),
  project_id: id,
  published_at: z.string(),
}));

export const publishedOntologySchema = z.object({
  ontology: ontologyExtractionSchema,
  catalog: z.object({
    behaviors: z.array(z.object({ name: id, label: z.string(), description: z.string().default("") })),
  }),
});

export const annotationDatasetsSchema = z.array(z.object({
  version_id: id,
  asset_id: id,
  name: z.string().default(""),
  label: z.string().default(""),
}));
export const annotationRegistrationSchema = z.object({ version_id: id });

export const annotationSpecificationSchema = z.object({
  version: z.string(),
  instructions: z.string(),
  labels: z.array(z.string()),
  allow_empty: z.boolean(),
});
export const annotationMarkSchema = z.object({ label: z.string(), note: z.string().optional() });
export const annotationPreviewSchema = z.object({
  id,
  image_ids: z.array(id),
  confirmed: z.boolean(),
});
export const annotationTaskSchema = z.object({
  id,
  annotator: id,
  reviewer: id,
  specification: annotationSpecificationSchema,
  image_ids: z.array(id),
  marks: z.record(z.string(), z.array(annotationMarkSchema)),
  state: z.enum(["draft", "awaiting_review", "returned", "approved", "written", "unknown"]).catch("unknown"),
  revision: z.number().int().positive(),
  review_revision: z.number().int().positive().optional(),
  review_note: z.string().optional(),
  receipt: z.object({ annotated: z.number().int().nonnegative(), image_ids: z.array(id) }).optional(),
});

export const annotationResultSchema = fields;

export type OntologyExtraction = z.infer<typeof ontologyExtractionSchema>;
export type OntologyAgentConfig = z.infer<typeof ontologyAgentConfigSchema>;
export type AnnotationTask = z.infer<typeof annotationTaskSchema>;
export type AnnotationPreview = z.infer<typeof annotationPreviewSchema>;

export type OntologyAction = z.infer<typeof ontologyActionSchema>;
export type PublishedOntologies = z.infer<typeof publishedOntologiesSchema>;
export type PublishedOntology = z.infer<typeof publishedOntologySchema>;
export type AnnotationDatasets = z.infer<typeof annotationDatasetsSchema>;
export type AnnotationRegistration = z.infer<typeof annotationRegistrationSchema>;
export type AnnotationResult = z.infer<typeof annotationResultSchema>;
