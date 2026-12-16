export type CapabilityPolicyMode = "standard" | "strict_allowlist";

export interface CapabilityPolicyTemplate {
  schema_version: number;
  policy_id: string;
  domain: string;
  mode: CapabilityPolicyMode;
  title: string;
  description: string;
  sandbox: {
    shell: boolean;
    write_files: boolean;
    read_files: boolean;
    skills: boolean;
    external_mcp: boolean;
    generic_multica_request: boolean;
  };
  scope: {
    workspace_bound: boolean;
    project_scope: string;
    asset_kinds: string[];
  };
  allowed_tools: string[];
  state_guards: {
    forbid_asset_direct_write: boolean;
    forbid_human_mark_overwrite: boolean;
    forbid_review_actions: boolean;
    allowed_geometry_types: string[];
    require_human_confirmations: string[];
  };
}

export interface AgentCapabilityPolicy {
  policy_id: string;
  mode: CapabilityPolicyMode;
  project_id: string;
  config: Record<string, unknown>;
  revision: string;
  policy: CapabilityPolicyTemplate | null;
}

export type AnnotationGeometryType = "bbox" | "polygon" | "mask";

export interface AnnotationLabel {
  id: string;
  name: string;
  color: string;
  hotkey?: string;
  geometry_types?: AnnotationGeometryType[];
  description?: string;
}

export interface AnnotationSpecPayload {
  spec_version: string;
  instructions: string;
  geometry_types: AnnotationGeometryType[];
  labels: AnnotationLabel[];
  allow_empty: boolean;
}

export interface AnnotationSpecRecord extends AnnotationSpecPayload {
  id: string;
  workspace_id: string;
  project_id: string;
  asset_id: string;
  version_id: string;
  revision: number;
  updated_at: string;
}

export interface AnnotationVersionImage {
  id: string;
  relative_path: string;
  content_type: string;
  size_bytes: number;
  width: number;
  height: number;
  locked: boolean;
}

export interface AnnotationSpecSummary {
  asset_id: string;
  version_id: string;
  spec: AnnotationSpecRecord | null;
  total_images: number;
  available_count: number;
  images: AnnotationVersionImage[];
}

export type AnnotationMarkOrigin = "human" | "ai_draft" | "ai_accepted" | "ai_modified";

export interface AnnotationMaskData {
  encoding: "coco_rle" | "rle_counts" | "png_ref";
  size: [number, number]; // [height, width]
  counts?: string;
  runs?: number[];
  object_key?: string;
  sha256?: string;
}

export interface AnnotationMark {
  id: string;
  label_id: string;
  type: AnnotationGeometryType;
  bbox?: [number, number, number, number]; // [x, y, w, h]
  polygons?: [number, number][][]; // rings of [x, y]
  mask?: AnnotationMaskData;
  area?: number;
  origin?: AnnotationMarkOrigin;
  score?: number | null;
  note?: string;
}

export type AnnotationTaskStatus =
  | "proposed"
  | "draft"
  | "in_progress"
  | "awaiting_review"
  | "returned"
  | "approved"
  | "published"
  | "cancelled";

export interface AnnotationTask {
  id: string;
  workspace_id: string;
  project_id: string;
  chat_session_id: string;
  asset_id: string;
  asset_name?: string;
  version_id: string;
  version_label?: string;
  spec_id: string;
  title: string;
  annotator_id: string;
  reviewer_id: string;
  status: AnnotationTaskStatus;
  spec: AnnotationSpecPayload;
  proposed_file_ids?: string[];
  total_items: number;
  completed_items: number;
  approved_items: number;
  output_version_id: string;
  revision: number;
  created_by: string;
  created_by_type: string;
  created_at: string;
  updated_at: string;
}

export type AnnotationItemStatus = "unannotated" | "draft" | "submitted" | "approved" | "returned";

export interface AnnotationTaskItem {
  id: string;
  task_id: string;
  version_id: string;
  asset_file_id: string;
  ordinal: number;
  relative_path: string;
  width: number;
  height: number;
  status: AnnotationItemStatus;
  is_negative: boolean;
  marks: AnnotationMark[];
  ai_draft: AnnotationMark[];
  ai_draft_meta?: {
    agent_id?: string;
    run_id?: string;
    note?: string;
    generated_at?: string;
    mark_count?: number;
  } | null;
  review_note: string;
  reviewed_by: string;
  reviewed_at: string;
  revision: number;
  updated_at: string;
}

export interface AnnotationReviewEvent {
  id: string;
  task_id: string;
  item_id: string | null;
  actor_id: string;
  action: string;
  task_revision: number;
  note: string;
  created_at: string;
}

export interface AssetZipPreview {
  preview_token: string;
  attachment_id: string;
  expires_at: string;
  inspection: {
    images: {
      archive_name: string;
      relative_path: string;
      size_bytes: number;
      sha256: string;
      content_type: string;
      width: number;
      height: number;
    }[];
    skipped: { archive_name: string; reason: string }[];
    total_image_bytes: number;
    archive_sha256: string;
  };
}

export interface AssetZipCommitResult {
  imported_count: number;
  skipped_count: number;
  total_bytes: number;
  verification_status: string;
  manifest_digest: string | null;
  files_managed: boolean;
}

export interface AssetImportProposal {
  id: string;
  workspace_id: string;
  project_id: string | null;
  chat_session_id: string | null;
  attachment_id: string;
  suggested_name: string;
  suggested_version_label: string;
  source_summary: string;
  auto_publish: boolean;
  preview_summary: {
    filename?: string;
    archive_sha256?: string;
    image_count?: number;
    skipped_count?: number;
    total_image_bytes?: number;
  };
  status: "pending" | "confirmed" | "dismissed" | "expired";
  result_asset_id: string | null;
  result_version_id: string | null;
  created_at: string;
}

export interface PublishAnnotatedVersionResult {
  task: AnnotationTask;
  version_id: string;
  version_label: string;
  publication_status: string;
  verification_status: string;
  review_status: string;
  manifest_digest: string;
}
