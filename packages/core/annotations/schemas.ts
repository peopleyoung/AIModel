import { z } from "zod";
import type {
  AgentCapabilityPolicy,
  AnnotationMark,
  AnnotationSpecRecord,
  AnnotationSpecSummary,
  AnnotationTask,
  AnnotationTaskItem,
  AssetImportProposal,
  AssetZipCommitResult,
  AssetZipPreview,
  CapabilityPolicyTemplate,
  PublishAnnotatedVersionResult,
} from "./types";

const geometryTypeSchema = z.enum(["bbox", "polygon", "mask"]).catch("bbox");

export const capabilityPolicyTemplateSchema: z.ZodType<CapabilityPolicyTemplate> = z.object({
  schema_version: z.number().default(1),
  policy_id: z.string(),
  domain: z.string().default(""),
  mode: z.enum(["standard", "strict_allowlist"]).catch("standard"),
  title: z.string().default(""),
  description: z.string().default(""),
  sandbox: z
    .object({
      shell: z.boolean().default(false),
      write_files: z.boolean().default(false),
      read_files: z.boolean().default(false),
      skills: z.boolean().default(false),
      external_mcp: z.boolean().default(false),
      generic_multica_request: z.boolean().default(false),
    })
    .default({
      shell: false,
      write_files: false,
      read_files: false,
      skills: false,
      external_mcp: false,
      generic_multica_request: false,
    }),
  scope: z
    .object({
      workspace_bound: z.boolean().default(true),
      project_scope: z.string().default("all"),
      asset_kinds: z.array(z.string()).default([]),
    })
    .default({ workspace_bound: true, project_scope: "all", asset_kinds: [] }),
  allowed_tools: z.array(z.string()).default([]),
  state_guards: z
    .object({
      forbid_asset_direct_write: z.boolean().default(true),
      forbid_human_mark_overwrite: z.boolean().default(true),
      forbid_review_actions: z.boolean().default(true),
      allowed_geometry_types: z.array(z.string()).default(["bbox", "polygon", "mask"]),
      require_human_confirmations: z.array(z.string()).default([]),
    })
    .default({
      forbid_asset_direct_write: true,
      forbid_human_mark_overwrite: true,
      forbid_review_actions: true,
      allowed_geometry_types: ["bbox", "polygon", "mask"],
      require_human_confirmations: [],
    }),
});

export const agentCapabilityPolicySchema: z.ZodType<AgentCapabilityPolicy> = z.object({
  policy_id: z.string().default(""),
  mode: z.enum(["standard", "strict_allowlist"]).catch("standard"),
  project_id: z.string().default(""),
  config: z.record(z.string(), z.unknown()).default({}),
  revision: z.string().default(""),
  policy: capabilityPolicyTemplateSchema.nullable().default(null),
});

export const annotationLabelSchema = z.object({
  id: z.string(),
  name: z.string(),
  color: z.string().default("#ef4444"),
  hotkey: z.string().optional(),
  geometry_types: z.array(geometryTypeSchema).optional(),
  description: z.string().optional(),
});

export const annotationSpecPayloadSchema = z.object({
  spec_version: z.string().default("v1"),
  instructions: z.string().default(""),
  geometry_types: z.array(geometryTypeSchema).default(["bbox", "polygon", "mask"]),
  labels: z.array(annotationLabelSchema).default([]),
  allow_empty: z.boolean().default(true),
});

export const annotationSpecRecordSchema: z.ZodType<AnnotationSpecRecord> = annotationSpecPayloadSchema.extend({
  id: z.string(),
  workspace_id: z.string(),
  project_id: z.string().default(""),
  asset_id: z.string(),
  version_id: z.string(),
  revision: z.number().default(1),
  updated_at: z.string().default(""),
});

export const annotationSpecSummarySchema: z.ZodType<AnnotationSpecSummary> = z.object({
  asset_id: z.string(),
  version_id: z.string(),
  spec: annotationSpecRecordSchema.nullable().default(null),
  total_images: z.number().default(0),
  available_count: z.number().default(0),
  images: z
    .array(
      z.object({
        id: z.string(),
        relative_path: z.string(),
        content_type: z.string().default(""),
        size_bytes: z.number().default(0),
        width: z.number().default(0),
        height: z.number().default(0),
        locked: z.boolean().default(false),
      }),
    )
    .default([]),
});

export const annotationMarkSchema: z.ZodType<AnnotationMark> = z.object({
  id: z.string(),
  label_id: z.string(),
  type: geometryTypeSchema,
  bbox: z.tuple([z.number(), z.number(), z.number(), z.number()]).optional(),
  polygons: z.array(z.array(z.tuple([z.number(), z.number()]))).optional(),
  mask: z
    .object({
      encoding: z.enum(["coco_rle", "rle_counts", "png_ref"]).catch("coco_rle"),
      size: z.tuple([z.number(), z.number()]),
      counts: z.string().optional(),
      runs: z.array(z.number()).optional(),
      object_key: z.string().optional(),
      sha256: z.string().optional(),
    })
    .optional(),
  area: z.number().optional(),
  origin: z.enum(["human", "ai_draft", "ai_accepted", "ai_modified"]).optional(),
  score: z.number().nullable().optional(),
  note: z.string().optional(),
});

export const annotationTaskSchema: z.ZodType<AnnotationTask> = z.object({
  id: z.string(),
  workspace_id: z.string(),
  project_id: z.string().default(""),
  chat_session_id: z.string().default(""),
  asset_id: z.string(),
  asset_name: z.string().optional(),
  version_id: z.string(),
  version_label: z.string().optional(),
  spec_id: z.string().default(""),
  title: z.string(),
  annotator_id: z.string(),
  reviewer_id: z.string(),
  status: z
    .enum(["proposed", "draft", "in_progress", "awaiting_review", "returned", "approved", "published", "cancelled"])
    .catch("draft"),
  spec: annotationSpecPayloadSchema,
  proposed_file_ids: z.array(z.string()).optional(),
  total_items: z.number().default(0),
  completed_items: z.number().default(0),
  approved_items: z.number().default(0),
  output_version_id: z.string().default(""),
  revision: z.number().default(1),
  created_by: z.string().default(""),
  created_by_type: z.string().default("member"),
  created_at: z.string().default(""),
  updated_at: z.string().default(""),
});

export const annotationTaskItemSchema: z.ZodType<AnnotationTaskItem> = z.object({
  id: z.string(),
  task_id: z.string(),
  version_id: z.string(),
  asset_file_id: z.string(),
  ordinal: z.number(),
  relative_path: z.string(),
  width: z.number().default(1),
  height: z.number().default(1),
  status: z.enum(["unannotated", "draft", "submitted", "approved", "returned"]).catch("unannotated"),
  is_negative: z.boolean().default(false),
  marks: z.array(annotationMarkSchema).default([]),
  ai_draft: z.array(annotationMarkSchema).default([]),
  ai_draft_meta: z
    .object({
      agent_id: z.string().optional(),
      run_id: z.string().optional(),
      note: z.string().optional(),
      generated_at: z.string().optional(),
      mark_count: z.number().optional(),
    })
    .nullable()
    .optional(),
  review_note: z.string().default(""),
  reviewed_by: z.string().default(""),
  reviewed_at: z.string().default(""),
  revision: z.number().default(1),
  updated_at: z.string().default(""),
});

export const assetZipPreviewSchema: z.ZodType<AssetZipPreview> = z.object({
  preview_token: z.string(),
  attachment_id: z.string(),
  expires_at: z.string(),
  inspection: z.object({
    images: z
      .array(
        z.object({
          archive_name: z.string(),
          relative_path: z.string(),
          size_bytes: z.number(),
          sha256: z.string(),
          content_type: z.string(),
          width: z.number(),
          height: z.number(),
        }),
      )
      .default([]),
    skipped: z.array(z.object({ archive_name: z.string(), reason: z.string() })).default([]),
    total_image_bytes: z.number().default(0),
    archive_sha256: z.string().default(""),
  }),
});

export const assetZipCommitResultSchema: z.ZodType<AssetZipCommitResult> = z.object({
  imported_count: z.number().default(0),
  skipped_count: z.number().default(0),
  total_bytes: z.number().default(0),
  verification_status: z.string().default("pending"),
  manifest_digest: z.string().nullable().default(null),
  files_managed: z.boolean().default(false),
});

export const assetImportProposalSchema: z.ZodType<AssetImportProposal> = z.object({
  id: z.string(),
  workspace_id: z.string(),
  project_id: z.string().nullable().default(null),
  chat_session_id: z.string().nullable().default(null),
  attachment_id: z.string(),
  suggested_name: z.string(),
  suggested_version_label: z.string().default("v1"),
  source_summary: z.string().default(""),
  auto_publish: z.boolean().default(false),
  preview_summary: z
    .object({
      filename: z.string().optional(),
      archive_sha256: z.string().optional(),
      image_count: z.number().optional(),
      skipped_count: z.number().optional(),
      total_image_bytes: z.number().optional(),
    })
    .default({}),
  status: z.enum(["pending", "confirmed", "dismissed", "expired"]).catch("pending"),
  result_asset_id: z.string().nullable().default(null),
  result_version_id: z.string().nullable().default(null),
  created_at: z.string().default(""),
});

export const publishAnnotatedVersionSchema: z.ZodType<PublishAnnotatedVersionResult> = z.object({
  task: annotationTaskSchema,
  version_id: z.string(),
  version_label: z.string(),
  publication_status: z.string(),
  verification_status: z.string(),
  review_status: z.string(),
  manifest_digest: z.string(),
});
