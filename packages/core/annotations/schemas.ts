import { z } from "zod";
import type {
  AgentAssignedMcpServer,
  AgentCapabilityPolicy,
  AgentCapabilityPolicyVersion,
  AgentCapabilityPolicyWorkspace,
  AnnotationMark,
  AnnotationSpecRecord,
  AnnotationSpecSummary,
  AnnotationTask,
  AnnotationTaskItem,
  AssetImportProposal,
  AssetZipCommitResult,
  AssetZipPreview,
  CapabilityBrokerAuditItem,
  CapabilityPolicyTemplate,
  CapabilityPolicyValidateResult,
  CapabilityPolicyValidationError,
  DiscoverWorkspaceMcpResult,
  PublishAnnotatedVersionResult,
  UniversalPlatformTool,
  WorkspaceCapabilityPolicyList,
  WorkspaceCapabilityPolicyVersion,
  WorkspaceMcpToolPin,
} from "./types";

const geometryTypeSchema = z.enum(["bbox", "polygon", "mask"]).catch("bbox");
const nullableStringArray = () => z.array(z.string()).nullish().transform((value) => value ?? []);
const nullableArray = <T extends z.ZodTypeAny>(item: T) =>
  z.array(item).nullish().transform((value) => value ?? []);

const capabilityToolGrantSchema = z.object({
  name: z.string(),
  max_calls: z.number().optional(),
});

const capabilityCustomServerGrantSchema = z.object({
  server: z.string(),
  tools: nullableArray(capabilityToolGrantSchema),
});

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
      asset_kinds: nullableStringArray(),
    })
    .default({ workspace_bound: true, project_scope: "all", asset_kinds: [] }),
  allowed_tools: nullableStringArray(),
  allowed_builtin_tools: nullableArray(capabilityToolGrantSchema),
  allowed_custom_tools: nullableArray(capabilityCustomServerGrantSchema),
  state_guards: z
    .object({
      forbid_asset_direct_write: z.boolean().default(true),
      forbid_human_mark_overwrite: z.boolean().default(true),
      forbid_review_actions: z.boolean().default(true),
      allowed_geometry_types: z
        .array(z.string())
        .nullable()
        .transform((value) => value ?? [])
        .default(["bbox", "polygon", "mask"]),
      require_human_confirmations: nullableStringArray(),
    })
    .default({
      forbid_asset_direct_write: true,
      forbid_human_mark_overwrite: true,
      forbid_review_actions: true,
      allowed_geometry_types: ["bbox", "polygon", "mask"],
      require_human_confirmations: [],
    }),
  content_sha256: z.string().optional(),
  builtin: z.boolean().optional(),
  source_format: z.string().optional(),
  raw_source: z.string().optional(),
});

export const agentCapabilityPolicySchema: z.ZodType<AgentCapabilityPolicy> = z.object({
  policy_id: z.string().default(""),
  policy_version_id: z.string().default(""),
  policy_version_num: z.number().default(0),
  policy_status: z.string().default(""),
  mode: z.enum(["standard", "strict_allowlist"]).catch("standard"),
  project_id: z.string().default(""),
  config: z.record(z.string(), z.unknown()).default({}),
  revision: z.string().default(""),
  policy: capabilityPolicyTemplateSchema.nullable().default(null),
});

export const universalPlatformToolSchema: z.ZodType<UniversalPlatformTool> = z.object({
  name: z.string(),
  description: z.string().default(""),
});

export const agentAssignedMcpServerSchema: z.ZodType<AgentAssignedMcpServer> = z.object({
  id: z.string(),
  name: z.string(),
  transport: z.string().default("http"),
  enabled: z.boolean().default(true),
  approved_tools: nullableArray(
    z.object({
      tool_name: z.string(),
      description: z.string().default(""),
      risk: z.enum(["read", "write", "compute"]).catch("read"),
      schema_digest: z.string().default(""),
    }),
  ),
});

export const agentCapabilityPolicyVersionSchema: z.ZodType<AgentCapabilityPolicyVersion> = z.object({
  id: z.string(),
  workspace_id: z.string().default(""),
  agent_id: z.string().default(""),
  version_num: z.number().default(1),
  schema_version: z.number().default(2),
  title: z.string().default(""),
  description: z.string().default(""),
  source_format: z.enum(["yaml", "json"]).catch("yaml"),
  raw_source: z.string().default(""),
  content_sha256: z.string().default(""),
  status: z.enum(["active", "deprecated"]).catch("active"),
  created_by: z.string().default(""),
  created_at: z.string().default(""),
  compiled: capabilityPolicyTemplateSchema,
});

export const agentCapabilityPolicyWorkspaceSchema: z.ZodType<AgentCapabilityPolicyWorkspace> = z.object({
  current: agentCapabilityPolicySchema,
  versions: nullableArray(agentCapabilityPolicyVersionSchema),
  universal_tools: nullableArray(universalPlatformToolSchema),
  assigned_mcp_servers: nullableArray(agentAssignedMcpServerSchema),
});

export const capabilityPolicyValidationErrorSchema: z.ZodType<CapabilityPolicyValidationError> =
  z.object({
    path: z.string().default(""),
    line: z.number().default(1),
    column: z.number().default(1),
    code: z.string().default("validation_error"),
    message: z.string().default(""),
  });

export const capabilityPolicyValidationErrorResponseSchema = z.object({
  errors: nullableArray(capabilityPolicyValidationErrorSchema),
});

export const capabilityPolicyValidateResultSchema: z.ZodType<CapabilityPolicyValidateResult> =
  z.object({
    valid: z.boolean().default(false),
    source_format: z.string().default("yaml"),
    content_sha256: z.string().default(""),
    policy: capabilityPolicyTemplateSchema.nullable().default(null),
    errors: nullableArray(capabilityPolicyValidationErrorSchema),
  });

export const workspaceCapabilityPolicyVersionSchema: z.ZodType<WorkspaceCapabilityPolicyVersion> =
  z.object({
    id: z.string(),
    policy_id: z.string(),
    version_num: z.number(),
    schema_version: z.number().default(2),
    title: z.string().default(""),
    description: z.string().default(""),
    source_format: z.enum(["yaml", "json"]).catch("yaml"),
    raw_source: z.string().default(""),
    compiled_policy: capabilityPolicyTemplateSchema,
    content_sha256: z.string().default(""),
    status: z.enum(["active", "deprecated"]).catch("active"),
    created_by: z.string().default(""),
    created_at: z.string().default(""),
  });

export const workspaceCapabilityPolicyListSchema: z.ZodType<WorkspaceCapabilityPolicyList> =
  z.object({
    builtins: nullableArray(capabilityPolicyTemplateSchema),
    custom_policies: nullableArray(
        z.object({
          policy_id: z.string(),
          title: z.string().default(""),
          description: z.string().default(""),
          domain: z.string().default(""),
          latest_version: z.number().default(1),
          active_version_id: z.string().default(""),
          versions: nullableArray(workspaceCapabilityPolicyVersionSchema),
        }),
      ),
    strict_builtin_tools: nullableStringArray(),
  });

const mcpToolRiskSchema = z.enum(["read", "write", "compute"]).catch("read");

export const workspaceMcpToolPinSchema: z.ZodType<WorkspaceMcpToolPin> = z.object({
  id: z.string(),
  server_id: z.string(),
  tool_name: z.string(),
  description: z.string().default(""),
  input_schema: z.record(z.string(), z.unknown()).default({}),
  schema_digest: z.string().default(""),
  risk: mcpToolRiskSchema,
  approved: z.boolean().default(false),
  pinned_by: z.string().default(""),
  pinned_at: z.string().default(""),
  updated_at: z.string().default(""),
});

export const discoverWorkspaceMcpResultSchema: z.ZodType<DiscoverWorkspaceMcpResult> = z.object({
  server_id: z.string(),
  server_name: z.string().default(""),
  protocol_version: z.string().default(""),
  tools: nullableArray(
    z.object({
      tool_name: z.string(),
      description: z.string().default(""),
      input_schema: z.record(z.string(), z.unknown()).default({}),
      schema_digest: z.string().default(""),
      status: z.enum(["new", "unchanged", "drifted"]).catch("new"),
      previously_approved: z.boolean().default(false),
      previous_schema_digest: z.string().optional(),
      risk: mcpToolRiskSchema,
    }),
  ),
  removed_pins: nullableArray(workspaceMcpToolPinSchema),
});

export const capabilityBrokerAuditItemSchema: z.ZodType<CapabilityBrokerAuditItem> = z.object({
  id: z.string(),
  task_id: z.string(),
  agent_id: z.string(),
  policy_id: z.string().default(""),
  policy_version_id: z.string().optional(),
  policy_digest: z.string().default(""),
  server_id: z.string().optional(),
  server_name: z.string().default("platform"),
  tool_name: z.string(),
  schema_digest: z.string().default(""),
  arguments_sha256: z.string().default(""),
  arguments_preview: z.string().default(""),
  status: z
    .enum([
      "allowed",
      "denied_policy",
      "denied_schema",
      "denied_drift",
      "denied_limit",
      "denied_claim",
      "credential_revoked",
      "upstream_error",
    ])
    .catch("upstream_error"),
  error_code: z.string().default(""),
  duration_ms: z.number().default(0),
  created_at: z.string().default(""),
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
  issue_id: z.string().optional(),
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
