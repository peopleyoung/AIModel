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
export const AssetLinkedIssueRefSchema = z.object({
  id: z.string().min(1),
  identifier: z.string().default(""),
  title: z.string().default(""),
  status: status,
  status_category: z.string().default("unstarted"),
  status_name: z.string().default(""),
  status_color: z.string().default(""),
  assignee_type: optionalText,
  assignee_id: optionalText,
  assignee_name: z.string().default(""),
  parent_issue_id: optionalText,
  parent_identifier: z.string().default(""),
  stage: z.number().int().positive().nullable().optional().transform((v) => v ?? null),
  relation_role: z.string().default("input"),
  updated_at: z.string().default(""),
}).transform((v) => ({
  id: v.id,
  identifier: v.identifier,
  title: v.title,
  status: v.status,
  statusCategory: v.status_category,
  statusName: v.status_name,
  statusColor: v.status_color,
  assigneeType: v.assignee_type,
  assigneeId: v.assignee_id,
  assigneeName: v.assignee_name,
  parentIssueId: v.parent_issue_id,
  parentIdentifier: v.parent_identifier,
  stage: v.stage,
  relationRole: v.relation_role,
  updatedAt: v.updated_at,
}));

export const AssetLinkedIssueSummarySchema = z.object({
  total_linked_issues: z.number().int().nonnegative().default(0),
  active_issue_count: z.number().int().nonnegative().default(0),
  primary_issue: AssetLinkedIssueRefSchema.nullable().optional().transform((v) => v ?? null),
}).transform((v) => ({
  totalLinkedIssues: v.total_linked_issues,
  activeIssueCount: v.active_issue_count,
  primaryIssue: v.primary_issue,
}));

export const AssetLineageNodeSchema = z.object({
  asset_id: z.string().default(""),
  version_id: z.string().min(1),
  asset_name: z.string().default(""),
  version_label: z.string().default(""),
  kind: z.enum(["dataset", "model", "unknown"]).catch("unknown"),
  node_kind: z.enum(["asset_version", "planned_asset", "unknown"]).catch("unknown"),
  readiness: z.enum(["archived", "verification_failed", "review_rejected", "draft", "approved", "published", "unknown"]).catch("unknown"),
  is_current: z.boolean().default(false),
  depth: z.number().int().default(0),
}).transform((v) => ({
  assetId: v.asset_id,
  versionId: v.version_id,
  assetName: v.asset_name,
  versionLabel: v.version_label,
  kind: v.kind,
  nodeKind: v.node_kind,
  readiness: v.readiness,
  isCurrent: v.is_current,
  depth: v.depth,
}));

export const AssetLineageEdgeSchema = z.object({
  source_version_id: z.string().min(1),
  target_version_id: z.string().min(1),
  relation_kind: z.enum(["derived_from", "fine_tuned_from", "converted_from", "evaluated_on", "unknown"]).catch("unknown"),
  action_kind: z.enum(["import", "data_processing", "annotation", "training", "evaluation", "conversion", "audit", "unknown"]).catch("unknown"),
  issue_id: optionalText,
  issue_identifier: z.string().default(""),
  issue_status: z.string().default(""),
  issue_status_category: z.string().default(""),
}).transform((v) => ({
  sourceVersionId: v.source_version_id,
  targetVersionId: v.target_version_id,
  relationKind: v.relation_kind,
  actionKind: v.action_kind,
  issueId: v.issue_id,
  issueIdentifier: v.issue_identifier,
  issueStatus: v.issue_status,
  issueStatusCategory: v.issue_status_category,
}));

export const AssetLineageGraphSchema = z.object({
  max_depth: z.number().int().nonnegative().default(3),
  truncated_upstream: z.boolean().default(false),
  truncated_downstream: z.boolean().default(false),
  nodes: z.array(AssetLineageNodeSchema).default([]),
  edges: z.array(AssetLineageEdgeSchema).default([]),
}).transform((v) => ({
  maxDepth: v.max_depth,
  truncatedUpstream: v.truncated_upstream,
  truncatedDownstream: v.truncated_downstream,
  nodes: v.nodes,
  edges: v.edges,
}));

export const WorkflowOutputAssetRefSchema = z.object({
  asset_id: z.string().min(1),
  version_id: z.string().default(""),
  asset_name: z.string().default(""),
  version_label: z.string().default(""),
  kind: z.enum(["dataset", "model", "unknown"]).catch("unknown"),
}).transform((v) => ({
  assetId: v.asset_id,
  versionId: v.version_id,
  assetName: v.asset_name,
  versionLabel: v.version_label,
  kind: v.kind,
}));

export const WorkflowLinkedIssueSchema = z.object({
  id: z.string().min(1),
  identifier: z.string().default(""),
  title: z.string().default(""),
  status: status,
  status_category: z.string().default("unstarted"),
  status_name: z.string().default(""),
  status_color: z.string().default(""),
  assignee_type: optionalText,
  assignee_id: optionalText,
  assignee_name: z.string().default(""),
  parent_issue_id: optionalText,
  parent_identifier: z.string().default(""),
  stage: z.number().int().positive().nullable().optional().transform((v) => v ?? null),
  relation_role: z.string().default("input"),
  updated_at: z.string().default(""),
  sources: z.array(z.string()).default([]),
  output_assets: z.array(WorkflowOutputAssetRefSchema).default([]),
}).transform((v) => ({
  id: v.id,
  identifier: v.identifier,
  title: v.title,
  status: v.status,
  statusCategory: v.status_category,
  statusName: v.status_name,
  statusColor: v.status_color,
  assigneeType: v.assignee_type,
  assigneeId: v.assignee_id,
  assigneeName: v.assignee_name,
  parentIssueId: v.parent_issue_id,
  parentIdentifier: v.parent_identifier,
  stage: v.stage,
  relationRole: v.relation_role,
  updatedAt: v.updated_at,
  sources: v.sources,
  outputAssets: v.output_assets,
}));

export const WorkflowActivityItemSchema = z.object({
  id: z.string().min(1),
  kind: z.enum(["import", "data_processing", "annotation", "training", "evaluation", "conversion", "audit", "unknown"]).catch("unknown"),
  status: status,
  title: z.string().default(""),
  summary: z.string().default(""),
  issue_id: optionalText,
  issue_identifier: z.string().default(""),
  version_id: optionalText,
  actor_type: z.string().default(""),
  actor_name: z.string().default(""),
  occurred_at: z.string().default(""),
  metadata: z.record(z.string(), z.unknown()).optional().default({}),
}).transform((v) => ({
  id: v.id,
  kind: v.kind,
  status: v.status,
  title: v.title,
  summary: v.summary,
  issueId: v.issue_id,
  issueIdentifier: v.issue_identifier,
  versionId: v.version_id,
  actorType: v.actor_type,
  actorName: v.actor_name,
  occurredAt: v.occurred_at,
  metadata: v.metadata,
}));

export const AssetEvaluationSummarySchema = z.object({
  id: z.string().min(1),
  training_run_id: optionalText,
  model_version_id: z.string().default(""),
  dataset_version_id: optionalText,
  dataset_manifest: z.string().default(""),
  split: z.string().default(""),
  protocol: z.string().default(""),
  code_sha256: z.string().default(""),
  environment_sha256: z.string().default(""),
  device: z.string().default(""),
  metrics: z.record(z.string(), z.unknown()).nullable().optional().transform((v) => v ?? {}),
  context_digest: z.string().default(""),
  source: z.string().default(""),
  created_at: z.string().default(""),
}).transform((v) => ({
  id: v.id,
  trainingRunId: v.training_run_id,
  modelVersionId: v.model_version_id,
  datasetVersionId: v.dataset_version_id,
  datasetManifest: v.dataset_manifest,
  split: v.split,
  protocol: v.protocol,
  codeSha256: v.code_sha256,
  environmentSha256: v.environment_sha256,
  device: v.device,
  metrics: v.metrics,
  contextDigest: v.context_digest,
  source: v.source,
  createdAt: v.created_at,
}));

export const AssetWorkflowResponseSchema = z.object({
  asset_id: z.string().min(1),
  version_id: z.string().min(1),
  lineage: AssetLineageGraphSchema.optional().default({
    maxDepth: 3,
    truncatedUpstream: false,
    truncatedDownstream: false,
    nodes: [],
    edges: [],
  }),
  linked_issues: z.array(WorkflowLinkedIssueSchema).default([]),
  activities: z.array(WorkflowActivityItemSchema).default([]),
  latest_evaluation: AssetEvaluationSummarySchema.nullable().optional().transform((v) => v ?? null),
  evaluations: z.array(AssetEvaluationSummarySchema).default([]),
}).transform((v) => ({
  assetId: v.asset_id,
  versionId: v.version_id,
  lineage: v.lineage,
  linkedIssues: v.linked_issues,
  activities: v.activities,
  latestEvaluation: v.latest_evaluation,
  evaluations: v.evaluations,
}));

export const IssueLinkedAssetItemSchema = z.object({
  asset_id: z.string().min(1),
  version_id: z.string().default(""),
  asset_name: z.string().default(""),
  version_label: z.string().default(""),
  kind: z.enum(["dataset", "model", "unknown"]).catch("unknown"),
  publication_status: status,
  verification_status: status,
  review_status: status,
  archived_at: optionalText,
  sources: z.array(z.string()).default([]),
}).transform((v) => ({
  assetId: v.asset_id,
  versionId: v.version_id,
  assetName: v.asset_name,
  versionLabel: v.version_label,
  kind: v.kind,
  publicationStatus: v.publication_status,
  verificationStatus: v.verification_status,
  reviewStatus: v.review_status,
  archivedAt: v.archived_at,
  sources: v.sources,
}));

export const IssueAssetsResponseSchema = z.object({
  issue_id: z.string().min(1),
  issue_identifier: z.string().default(""),
  inputs: z.array(IssueLinkedAssetItemSchema).default([]),
  outputs: z.array(IssueLinkedAssetItemSchema).default([]),
}).transform((v) => ({
  issueId: v.issue_id,
  issueIdentifier: v.issue_identifier,
  inputs: v.inputs,
  outputs: v.outputs,
}));

export const CreateAssetCollaborationIssueResponseSchema = z.object({
  issue: z.object({
    id: z.string().min(1),
    identifier: z.string().default(""),
    title: z.string().default(""),
    status: z.string().default("todo"),
    priority: z.string().default("none"),
    assignee_type: optionalText,
    assignee_id: optionalText,
    parent_issue_id: optionalText,
    stage: z.number().int().positive().nullable().optional().transform((v) => v ?? null),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  }).transform((v) => ({
    id: v.id,
    identifier: v.identifier,
    title: v.title,
    status: v.status,
    priority: v.priority,
    assigneeType: v.assignee_type,
    assigneeId: v.assignee_id,
    parentIssueId: v.parent_issue_id,
    stage: v.stage,
    createdAt: v.created_at,
    updatedAt: v.updated_at,
  })),
  location: z.object({
    id: z.string().default(""),
    kind: z.string().default("issue"),
    reference_id: z.string().default(""),
    asset_id: z.string().default(""),
    version_id: z.string().default(""),
    availability: z.string().default("available"),
    description: z.string().default(""),
  }).transform((v) => ({
    id: v.id,
    kind: v.kind,
    referenceId: v.reference_id,
    assetId: v.asset_id,
    versionId: v.version_id,
    availability: v.availability,
    description: v.description,
  })),
  enqueued_task_id: optionalText,
}).transform((v) => ({
  issue: v.issue,
  location: v.location,
  enqueuedTaskId: v.enqueued_task_id,
}));

export const AssetRecordSchema = z.object({
  asset: AssetSchema,
  version: AssetVersionSchema,
  linked_issue_summary: AssetLinkedIssueSummarySchema.nullable().optional(),
}).transform((v) => ({
  asset: v.asset,
  version: v.version,
  linkedIssueSummary: v.linked_issue_summary ?? null,
}));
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
