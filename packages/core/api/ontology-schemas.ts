import { z } from "zod";

const materialType = z.string().default("unknown");
const codeNature = z.string().default("unknown");
const accessScope = z.string().default("unknown");

export const OntologySourceMaterialSchema = z.object({
  content_summary: z.string().default(""),
  id: z.string().uuid(),
  workspace_id: z.string().uuid(),
  latest_revision: z.number().int().positive(),
  name: z.string(),
  material_type: materialType,
  original_source: z.string(),
  source_version: z.string().default(""),
  code_nature: codeNature,
  access_scope: accessScope,
  sha256: z.string().regex(/^[a-f0-9]{64}$/),
  created_by: z.string().uuid(),
  created_at: z.string(),
}).transform((v) => ({
  contentSummary: v.content_summary,
  id: v.id,
  workspaceId: v.workspace_id,
  latestRevision: v.latest_revision,
  name: v.name,
  materialType: v.material_type,
  originalSource: v.original_source,
  sourceVersion: v.source_version,
  codeNature: v.code_nature,
  accessScope: v.access_scope,
  sha256: v.sha256,
  createdBy: v.created_by,
  createdAt: v.created_at,
}));

export const OntologySourceMaterialRevisionSchema = z.object({
  content_summary: z.string().default(""),
  project_resource_id: z.union([z.string().uuid(), z.literal("")]).default(""),
  material_id: z.string().uuid(),
  revision: z.number().int().positive(),
  name: z.string(),
  material_type: materialType,
  original_source: z.string(),
  source_version: z.string().default(""),
  code_nature: codeNature,
  access_scope: accessScope,
  content: z.string(),
  sha256: z.string().regex(/^[a-f0-9]{64}$/),
  created_by: z.string().uuid(),
  created_at: z.string(),
}).transform((v) => ({
  contentSummary: v.content_summary,
  projectResourceId: v.project_resource_id,
  materialId: v.material_id,
  revision: v.revision,
  name: v.name,
  materialType: v.material_type,
  originalSource: v.original_source,
  sourceVersion: v.source_version,
  codeNature: v.code_nature,
  accessScope: v.access_scope,
  content: v.content,
  sha256: v.sha256,
  createdBy: v.created_by,
  createdAt: v.created_at,
}));

export const OntologySourceMaterialPageSchema = z.object({
  items: z.array(OntologySourceMaterialSchema),
  next_cursor: z.string().default(""),
}).transform((v) => ({ items: v.items, nextCursor: v.next_cursor }));

export const OntologySourceMaterialWithRevisionSchema = z.object({
  material: OntologySourceMaterialSchema,
  revision: OntologySourceMaterialRevisionSchema,
}).transform((v) => ({ material: v.material, revision: v.revision }));

export const OntologySourceMaterialResponseSchema = z.object({
  material: OntologySourceMaterialSchema,
}).transform((v) => v.material);

export type OntologySourceMaterial = z.infer<typeof OntologySourceMaterialSchema>;
export type OntologySourceMaterialRevision = z.infer<typeof OntologySourceMaterialRevisionSchema>;
export type OntologySourceMaterialInput = {
  contentSummary?: string;
  expectedRevision?: number;
  projectResourceId?: string;
  name: string;
  materialType: "procedure" | "policy" | "api_contract" | "database_schema" | "code" | "sample" | "other";
  originalSource: string;
  sourceVersion: string;
  codeNature: "current" | "historical" | "not_code";
  accessScope: "workspace" | "maintainers";
  content: string;
};
