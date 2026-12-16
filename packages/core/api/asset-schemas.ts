import { z } from "zod";

const optionalText = z.string().nullable().optional().transform((v) => v ?? null);
const status = z.string().default("unknown");
export const AssetMetadataSchema = z.object({
  format: z.string().default(""), framework: z.string().default(""), task_type: z.string().default(""),
  sample_count: z.number().int().nonnegative().nullable().optional().transform((v) => v ?? null),
  classes: z.array(z.string()).default([]), split: z.string().default(""), base_model: z.string().default(""),
  metrics: z.record(z.string(), z.number()).default({}), evaluation_context: z.string().default(""),
}).transform((v) => ({ format: v.format, framework: v.framework, taskType: v.task_type, sampleCount: v.sample_count,
  classes: v.classes, split: v.split, baseModel: v.base_model, metrics: v.metrics, evaluationContext: v.evaluation_context }));
export const AssetSchema = z.object({
  id: z.string().min(1), workspace_id: z.string().min(1), kind: z.enum(["dataset", "model", "unknown"]).catch("unknown"),
  name: z.string(), description: z.string().default(""), project_id: optionalText, owner_id: z.string(),
  tags: z.array(z.string()).default([]), archived_at: optionalText, created_at: z.string(), updated_at: z.string(),
}).transform((v) => ({ id: v.id, workspaceId: v.workspace_id, kind: v.kind, name: v.name, description: v.description,
  projectId: v.project_id, ownerId: v.owner_id, tags: v.tags, archivedAt: v.archived_at, createdAt: v.created_at, updatedAt: v.updated_at }));
export const AssetVersionSchema = z.object({
  id: z.string().min(1), workspace_id: z.string(), asset_id: z.string(), label: z.string(), revision: z.number().int().positive(),
  publication_status: status, verification_status: status, review_status: status,
  metadata: AssetMetadataSchema, source_summary: z.string().default(""), manifest_digest: optionalText, verified_at: optionalText,
  files_managed: z.boolean().default(false), created_at: z.string(), published_at: optionalText,
}).transform((v) => ({ id: v.id, workspaceId: v.workspace_id, assetId: v.asset_id, label: v.label, revision: v.revision,
  publicationStatus: v.publication_status, verificationStatus: v.verification_status, reviewStatus: v.review_status,
  metadata: v.metadata, sourceSummary: v.source_summary, manifestDigest: v.manifest_digest, verifiedAt: v.verified_at,
  filesManaged: v.files_managed, createdAt: v.created_at, publishedAt: v.published_at }));
export const AssetLocationSchema = z.object({
  id: z.string(), kind: status, reference_id: optionalText, node: z.string().default(""), path: z.string().default(""),
  description: z.string().default(""), availability: status, checked_at: optionalText, source_reference_exists: z.boolean().default(true),
}).transform((v) => ({ id: v.id, kind: v.kind, referenceId: v.reference_id, node: v.node, path: v.path,
  description: v.description, availability: v.availability, checkedAt: v.checked_at, sourceReferenceExists: v.source_reference_exists }));
export const AssetFileSchema = z.object({
  id: z.string(), relative_path: z.string(), role: z.string(), size_bytes: z.number().nullable().default(null),
  managed: z.boolean().default(false), sha256: optionalText, content_type: z.string().default(""), verification_status: status,
  media_width: z.number().int().positive().nullable().optional().transform((v) => v ?? null),
  media_height: z.number().int().positive().nullable().optional().transform((v) => v ?? null),
}).transform((v) => ({ id: v.id, relativePath: v.relative_path, role: v.role, sizeBytes: v.size_bytes,
  managed: v.managed, sha256: v.sha256, contentType: v.content_type, verificationStatus: v.verification_status,
  mediaWidth: v.media_width, mediaHeight: v.media_height }));
export const AssetFileBucketSchema = z.object({
  key: z.string().default(""),
  count: z.number().int().nonnegative().default(0),
  total_bytes: z.number().int().nonnegative().default(0),
}).transform((v) => ({ key: v.key, count: v.count, totalBytes: v.total_bytes }));
export const AssetFilesSummarySchema = z.object({
  total_files: z.number().int().nonnegative().default(0),
  total_bytes: z.number().int().nonnegative().default(0),
  image_files: z.number().int().nonnegative().default(0),
  annotation_files: z.number().int().nonnegative().default(0),
  by_role: z.array(AssetFileBucketSchema).default([]),
  by_verification: z.array(AssetFileBucketSchema).default([]),
  by_content_type: z.array(AssetFileBucketSchema).default([]),
}).transform((v) => ({
  totalFiles: v.total_files,
  totalBytes: v.total_bytes,
  imageFiles: v.image_files,
  annotationFiles: v.annotation_files,
  byRole: v.by_role,
  byVerification: v.by_verification,
  byContentType: v.by_content_type,
}));
export const AssetRelationSchema = z.object({
  id: z.string(), version_id: z.string(), source_version_id: z.string(), kind: z.string(),
  source_asset_id: z.string().default(""), source_label: z.string().default(""), source_name: z.string().default(""),
}).transform((v) => ({ id: v.id, versionId: v.version_id, sourceVersionId: v.source_version_id, kind: v.kind, sourceAssetId: v.source_asset_id, sourceLabel: v.source_label, sourceName: v.source_name }));
export const DATASET_EXPORT_FORMATS = ["coco", "voc", "yolo", "yolo_seg"] as const;
export type DatasetExportFormat = (typeof DATASET_EXPORT_FORMATS)[number];
const KNOWN_EXPORT_FORMATS = new Set<string>(DATASET_EXPORT_FORMATS);
export const DatasetExportInfoSchema = z.object({
  available: z.boolean().default(false),
  formats: z.array(z.string()).default([]),
}).transform((v) => ({
  available: v.available,
  formats: v.formats.filter((f): f is DatasetExportFormat => KNOWN_EXPORT_FORMATS.has(f)),
}));
export const AssetRecordSchema = z.object({ asset: AssetSchema, version: AssetVersionSchema });
export const AssetDetailSchema = z.object({
  asset: AssetSchema,
  version: AssetVersionSchema,
  locations: z.array(AssetLocationSchema),
  relations: z.array(AssetRelationSchema),
  dataset_export: DatasetExportInfoSchema.optional(),
}).transform((v) => ({
  asset: v.asset,
  version: v.version,
  locations: v.locations,
  relations: v.relations,
  datasetExport: v.dataset_export ?? { available: false, formats: [] as DatasetExportFormat[] },
}));
export const assetPageSchema = <T extends z.ZodType>(schema: T) => z.object({
  items: z.array(schema), next_cursor: z.string().default(""),
}).transform((v) => ({ items: v.items, nextCursor: v.next_cursor }));
export const AssetListSchema = z.object({
  items: z.array(AssetRecordSchema), next_cursor: z.string().default(""),
  applied_filters: z.record(z.string(), z.string()).default({}),
}).transform((v) => ({ items: v.items, nextCursor: v.next_cursor, appliedFilters: v.applied_filters }));
