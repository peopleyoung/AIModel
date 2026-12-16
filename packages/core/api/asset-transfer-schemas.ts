import { z } from "zod";

const bytes = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER);
export const AssetStorageSchema = z.object({
  enabled: z.boolean().default(false),
  max_file_bytes: bytes.default(0), quota_bytes: bytes.default(0),
  max_active_uploads: z.number().int().positive().default(1),
  max_parallel_parts: z.number().int().positive().max(16).default(1),
  session_ttl_seconds: z.number().int().positive().default(86400),
}).transform(v => ({ enabled: v.enabled, maxFileBytes: v.max_file_bytes, quotaBytes: v.quota_bytes,
  maxActiveUploads: v.max_active_uploads, maxParallelParts: v.max_parallel_parts, sessionTTLSeconds: v.session_ttl_seconds }));
export const AssetUploadSchema = z.object({
  id: z.string().uuid(), asset_id: z.string().uuid(), version_id: z.string().uuid(), file_id: z.string().uuid(),
  revision: z.number().int().positive(), state: z.enum(["reserved", "initializing", "uploading", "sealing", "complete", "cancelled", "expired", "unknown"]).catch("unknown"),
  size_bytes: bytes, sha256: z.string().regex(/^[0-9a-f]{64}$/), part_size: bytes.min(1).max(64 * 1024 * 1024),
  part_count: z.number().int().min(1).max(10000),
  source_kind: z.string().default(""), source_reference_id: z.string().uuid().nullable().optional().transform(v => v ?? null),
  completed_parts: z.array(z.number().int().min(1).max(10000)).max(10000), expires_at: z.string().datetime({ offset: true }),
}).superRefine((v, ctx) => {
  if ((v.source_kind === "attachment" && !v.source_reference_id) || (v.source_kind === "" && v.source_reference_id !== null) || v.part_count !== Math.max(1, Math.ceil(v.size_bytes / v.part_size)) ||
      v.completed_parts.some(n => n > v.part_count) || new Set(v.completed_parts).size !== v.completed_parts.length) {
    ctx.addIssue({ code: "custom", message: "Invalid multipart geometry" });
  }
}).transform(v => ({ id: v.id, assetId: v.asset_id, versionId: v.version_id, fileId: v.file_id,
  revision: v.revision, state: v.state, sizeBytes: v.size_bytes, sha256: v.sha256, partSize: v.part_size,
  partCount: v.part_count, sourceKind: v.source_kind, sourceReferenceId: v.source_reference_id, completedParts: v.completed_parts, expiresAt: v.expires_at }));
// A download grant must remain an API-relative path. Validate its exact target
// again in the client before resolving it against the configured API origin.
export const AssetDownloadSchema = z.object({
  download_path: z.string().startsWith("/api/workspaces/"), expires_at: z.string().datetime({ offset: true }),
}).transform(v => ({ downloadPath: v.download_path, expiresAt: v.expires_at }));
export const AssetDatasetExportDownloadSchema = z.object({
  download_path: z.string().startsWith("/api/workspaces/"),
  url: z.string().startsWith("/api/workspaces/").optional(),
  expires_at: z.string().datetime({ offset: true }),
  filename: z.string().default(""),
}).transform(v => ({
  downloadPath: v.download_path,
  url: v.url ?? v.download_path,
  expiresAt: v.expires_at,
  filename: v.filename,
}));
export type AssetStorage = z.infer<typeof AssetStorageSchema>;
export type AssetUpload = z.infer<typeof AssetUploadSchema>;
export type AssetDownload = z.infer<typeof AssetDownloadSchema>;
export type AssetDatasetExportDownload = z.infer<typeof AssetDatasetExportDownloadSchema>;

export const AssetAttachmentPreviewSchema = z.object({
  preview_token: z.string().min(20).max(16384).regex(/^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/),
  attachment_id: z.string().uuid(), expires_at: z.string().datetime({ offset: true }),
  source_files_copied: z.literal(false), human_review: z.string().default("unknown"),
  file: z.object({ relative_path: z.string().min(1), role: z.string().min(1), size_bytes: bytes.max(100 * 1024 * 1024),
    sha256: z.string().regex(/^[0-9a-f]{64}$/), content_type: z.string().default("") }),
}).transform(v => ({ previewToken: v.preview_token, attachmentId: v.attachment_id, expiresAt: v.expires_at,
  sourceFilesCopied: v.source_files_copied, humanReview: v.human_review,
  file: { relativePath: v.file.relative_path, role: v.file.role, sizeBytes: v.file.size_bytes, sha256: v.file.sha256, contentType: v.file.content_type } }));
export type AssetAttachmentPreview = z.infer<typeof AssetAttachmentPreviewSchema>;
