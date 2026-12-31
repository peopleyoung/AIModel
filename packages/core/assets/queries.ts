import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { AssetFileFilters, AssetFilters } from "./types";
export const assetKeys = {
  all: (wsId: string) => ["assets", wsId] as const,
  lists: (wsId: string) => ["assets", wsId, "list"] as const,
  list: (wsId: string, filters: AssetFilters, cursor: string, limit = 20) => ["assets", wsId, "list", filters, cursor, limit] as const,
  detail: (wsId: string, id: string, versionId = "") => ["assets", wsId, "detail", id, versionId] as const,
  workflows: (wsId: string) => ["assets", wsId, "detail"] as const,
  workflow: (wsId: string, id: string, versionId = "", lineageDepth = 3, activityLimit = 50) =>
    ["assets", wsId, "detail", id, versionId, "workflow", lineageDepth, activityLimit] as const,
  filesSummary: (wsId: string, id: string, versionId: string) => ["assets", wsId, "detail", id, versionId, "files-summary"] as const,
  filesPage: (wsId: string, id: string, versionId: string, filters: AssetFileFilters, cursor: string, limit: number) =>
    ["assets", wsId, "detail", id, versionId, "files", filters, cursor, limit] as const,
};
export function assetListOptions(wsId: string, filters: AssetFilters = {}, cursor = "", limit = 20) {
  return queryOptions({ queryKey: assetKeys.list(wsId, filters, cursor, limit), queryFn: () => api.listAssets(wsId, filters, cursor, limit), enabled: !!wsId });
}
export function assetDetailOptions(wsId: string, id: string, versionId = "") {
  return queryOptions({ queryKey: assetKeys.detail(wsId, id, versionId), queryFn: () => api.getAsset(wsId, id, versionId), enabled: !!wsId && !!id });
}
export function assetWorkflowOptions(wsId: string, id: string, versionId = "", lineageDepth = 3, activityLimit = 50) {
  return queryOptions({
    queryKey: assetKeys.workflow(wsId, id, versionId, lineageDepth, activityLimit),
    queryFn: () => api.getAssetWorkflow(wsId, id, versionId, { lineageDepth, activityLimit }),
    enabled: !!wsId && !!id,
  });
}
export function assetFilesSummaryOptions(wsId: string, id: string, versionId: string) {
  return queryOptions({
    queryKey: assetKeys.filesSummary(wsId, id, versionId),
    queryFn: () => api.getAssetFilesSummary(wsId, id, versionId),
    enabled: !!wsId && !!id && !!versionId,
  });
}
export function assetFilesPageOptions(
  wsId: string,
  id: string,
  versionId: string,
  filters: AssetFileFilters = {},
  cursor = "",
  limit = 50,
) {
  return queryOptions({
    queryKey: assetKeys.filesPage(wsId, id, versionId, filters, cursor, limit),
    queryFn: () => api.listAssetFiles(wsId, id, versionId, cursor, limit, filters),
    enabled: !!wsId && !!id && !!versionId,
  });
}
export function assetTrainingCapabilitiesOptions(wsId: string) {
  return queryOptions({ queryKey: [...assetKeys.all(wsId), "training", "capabilities"], queryFn: () => api.getAssetTrainingCapabilities(wsId), enabled: !!wsId });
}
export function assetTrainingApprovalOptions(wsId: string, assetId: string, versionId: string) {
  return queryOptions({ queryKey: [...assetKeys.detail(wsId, assetId, versionId), "training-approval"], queryFn: () => api.getAssetTrainingApproval(wsId, assetId, versionId), enabled: !!wsId && !!assetId && !!versionId });
}
