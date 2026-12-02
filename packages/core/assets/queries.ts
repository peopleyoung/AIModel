import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { AssetFilters } from "./types";
export const assetKeys = {
  all: (wsId: string) => ["assets", wsId] as const,
  list: (wsId: string, filters: AssetFilters, cursor: string) => ["assets", wsId, "list", filters, cursor] as const,
  detail: (wsId: string, id: string, versionId = "") => ["assets", wsId, "detail", id, versionId] as const,
};
export function assetListOptions(wsId: string, filters: AssetFilters = {}, cursor = "") {
  return queryOptions({ queryKey: assetKeys.list(wsId, filters, cursor), queryFn: () => api.listAssets(wsId, filters, cursor), enabled: !!wsId });
}
export function assetDetailOptions(wsId: string, id: string, versionId = "") {
  return queryOptions({ queryKey: assetKeys.detail(wsId, id, versionId), queryFn: () => api.getAsset(wsId, id, versionId), enabled: !!wsId && !!id });
}
export function assetTrainingCapabilitiesOptions(wsId: string) {
  return queryOptions({ queryKey: [...assetKeys.all(wsId), "training", "capabilities"], queryFn: () => api.getAssetTrainingCapabilities(wsId), enabled: !!wsId });
}
export function assetTrainingApprovalOptions(wsId: string, assetId: string, versionId: string) {
  return queryOptions({ queryKey: [...assetKeys.detail(wsId, assetId, versionId), "training-approval"], queryFn: () => api.getAssetTrainingApproval(wsId, assetId, versionId), enabled: !!wsId && !!assetId && !!versionId });
}

export function assetVersionsOptions(wsId: string, id: string, cursor = "") {
 return queryOptions({ queryKey: [...assetKeys.all(wsId), "versions", id, cursor], queryFn: () => api.listAssetVersions(wsId, id, cursor), enabled: !!wsId && !!id });
}
