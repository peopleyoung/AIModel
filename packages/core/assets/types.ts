import type { z } from "zod";
import type {
  AssetSchema,
  AssetVersionSchema,
  AssetDetailSchema,
  AssetRecordSchema,
  AssetMetadataSchema,
  AssetLocationSchema,
  AssetFileSchema,
  AssetFileBucketSchema,
  AssetFilesSummarySchema,
  AssetRelationSchema,
  AssetListSchema,
  DatasetExportFormat,
  DatasetExportInfoSchema,
  AssetLinkedIssueRefSchema,
  AssetLinkedIssueSummarySchema,
  AssetLineageNodeSchema,
  AssetLineageEdgeSchema,
  AssetLineageGraphSchema,
  WorkflowOutputAssetRefSchema,
  WorkflowLinkedIssueSchema,
  WorkflowActivityItemSchema,
  AssetEvaluationSummarySchema,
  AssetWorkflowResponseSchema,
  IssueLinkedAssetItemSchema,
  IssueAssetsResponseSchema,
  CreateAssetCollaborationIssueResponseSchema,
} from "../api/asset-schemas";
export type { DatasetExportFormat };
export type DatasetExportInfo = z.infer<typeof DatasetExportInfoSchema>;
export type Asset = z.infer<typeof AssetSchema>;
export type AssetVersion = z.infer<typeof AssetVersionSchema>;
export type AssetDetail = z.infer<typeof AssetDetailSchema>;
export type AssetRecord = z.infer<typeof AssetRecordSchema>;
export type AssetMetadata = z.infer<typeof AssetMetadataSchema>;
export type AssetLocation = z.infer<typeof AssetLocationSchema>;
export type AssetFile = z.infer<typeof AssetFileSchema>;
export type AssetFileBucket = z.infer<typeof AssetFileBucketSchema>;
export type AssetFilesSummary = z.infer<typeof AssetFilesSummarySchema>;
export type AssetRelation = z.infer<typeof AssetRelationSchema>;
export type AssetList = z.infer<typeof AssetListSchema>;
export type AssetLinkedIssueRef = z.infer<typeof AssetLinkedIssueRefSchema>;
export type AssetLinkedIssueSummary = z.infer<typeof AssetLinkedIssueSummarySchema>;
export type AssetLineageNode = z.infer<typeof AssetLineageNodeSchema>;
export type AssetLineageEdge = z.infer<typeof AssetLineageEdgeSchema>;
export type AssetLineageGraph = z.infer<typeof AssetLineageGraphSchema>;
export type WorkflowOutputAssetRef = z.infer<typeof WorkflowOutputAssetRefSchema>;
export type WorkflowLinkedIssue = z.infer<typeof WorkflowLinkedIssueSchema>;
export type WorkflowActivityItem = z.infer<typeof WorkflowActivityItemSchema>;
export type AssetEvaluationSummary = z.infer<typeof AssetEvaluationSummarySchema>;
export type AssetWorkflowResponse = z.infer<typeof AssetWorkflowResponseSchema>;
export type IssueLinkedAssetItem = z.infer<typeof IssueLinkedAssetItemSchema>;
export type IssueAssetsResponse = z.infer<typeof IssueAssetsResponseSchema>;
export type CreateAssetCollaborationIssueResponse = z.infer<typeof CreateAssetCollaborationIssueResponseSchema>;
export type CollaborationFlowTemplate = "process" | "annotate" | "train" | "eval" | "convert" | "preannotate" | "custom";
export interface CreateAssetCollaborationIssueInput {
  versionId?: string;
  flowTemplate: CollaborationFlowTemplate;
  title: string;
  description?: string;
  status?: string;
  priority?: string;
  assigneeType?: string | null;
  assigneeId?: string | null;
  parentIssueId?: string | null;
  projectId?: string | null;
  stage?: number | null;
  labelIds?: string[];
  allowDuplicate?: boolean;
}
export interface AssetPage<T> { items: T[]; nextCursor: string }
export interface AssetFileFilters {
  role?: string;
  pathPrefix?: string;
  q?: string;
}
export type AssetThumbnailWidth = 128 | 256 | 512;
export interface AssetFilters {
  search?: string; kind?: string; publication?: string; format?: string; framework?: string; taskType?: string;
  verification?: string; review?: string; projectId?: string; tag?: string; sort?: string;
  issueId?: string; issueStatus?: string; issueStatusCategory?: string; assigneeId?: string; hasLinkedIssue?: string;
}
export interface AssetFileInput { relativePath: string; role: string; sizeBytes: number | null; sha256: string; contentType: string }
export interface AssetLocationInput { kind: string; referenceId: string; node: string; path: string; description: string }
export interface AssetRelationInput { sourceVersionId: string; kind: string }
export interface AssetVersionInput {
  label: string; revision?: number; metadata: AssetMetadata; sourceSummary: string;
  files: AssetFileInput[]; locations: AssetLocationInput[]; relations: AssetRelationInput[];
}
export interface AssetCreateInput {
  kind: "dataset" | "model"; name: string; description: string; projectId: string; ownerId: string; tags: string[]; version: AssetVersionInput;
}
export const emptyAssetMetadata: AssetMetadata = {
  format: "", framework: "", taskType: "", sampleCount: null, classes: [], split: "", baseModel: "", metrics: {}, evaluationContext: "",
};
export function isManagedIssueLocation(loc: { kind?: string | null; description?: string | null }): boolean {
  if (loc.kind !== "issue") return false;
  const desc = (loc.description ?? "").trim();
  return desc.startsWith("input:") || desc.startsWith("output:");
}
const ASSET_FILTER_API_KEYS: Partial<Record<keyof AssetFilters, string>> = {
  taskType: "task_type",
  projectId: "project_id",
  issueId: "issue_id",
  issueStatus: "issue_status",
  issueStatusCategory: "issue_status_category",
  assigneeId: "assignee_id",
  hasLinkedIssue: "has_linked_issue",
};
export function assetQueryParams(filters: AssetFilters = {}, cursor = "", limit = 20) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(filters)) if (value) {
    const apiKey = ASSET_FILTER_API_KEYS[key as keyof AssetFilters] ?? key;
    params.set(apiKey, value);
  }
  if (cursor) params.set("cursor", cursor);
  params.set("limit", String(limit));
  return params;
}
export function assetVersionBody(v: AssetVersionInput) {
  return { label: v.label, revision: v.revision, source_summary: v.sourceSummary,
    metadata: { format: v.metadata.format, framework: v.metadata.framework, task_type: v.metadata.taskType,
      sample_count: v.metadata.sampleCount, classes: v.metadata.classes, split: v.metadata.split, base_model: v.metadata.baseModel,
      metrics: v.metadata.metrics, evaluation_context: v.metadata.evaluationContext },
    files: v.files.map((f) => ({ relative_path: f.relativePath, role: f.role, size_bytes: f.sizeBytes, sha256: f.sha256, content_type: f.contentType })),
    locations: v.locations.map((l) => ({ kind: l.kind, reference_id: l.referenceId, node: l.node, path: l.path, description: l.description })),
    relations: v.relations.map((r) => ({ source_version_id: r.sourceVersionId, kind: r.kind })) };
}
