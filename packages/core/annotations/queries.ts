import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const annotationKeys = {
  all: (wsId: string) => ["annotations", wsId] as const,
  spec: (wsId: string, assetId: string, versionId: string) =>
    ["annotations", wsId, "spec", assetId, versionId] as const,
  tasks: (wsId: string, filters?: Record<string, string>) =>
    ["annotations", wsId, "tasks", filters ?? {}] as const,
  task: (wsId: string, taskId: string) => ["annotations", wsId, "task", taskId] as const,
  items: (wsId: string, taskId: string, status = "") =>
    ["annotations", wsId, "task", taskId, "items", status] as const,
  policies: (wsId: string) => ["capability-policies", wsId] as const,
  agentPolicy: (wsId: string, agentId: string) =>
    ["capability-policies", wsId, "agent", agentId] as const,
  importProposals: (wsId: string, chatSessionId = "", status = "pending") =>
    ["asset-import-proposals", wsId, chatSessionId, status] as const,
};

export const annotationSpecOptions = (wsId: string, assetId: string, versionId: string) =>
  queryOptions({
    queryKey: annotationKeys.spec(wsId, assetId, versionId),
    queryFn: () => api.getAnnotationSpec(wsId, assetId, versionId),
    enabled: Boolean(wsId && assetId && versionId),
  });

export const annotationTasksOptions = (wsId: string, filters?: Record<string, string>) =>
  queryOptions({
    queryKey: annotationKeys.tasks(wsId, filters),
    queryFn: () => api.listAnnotationTasks(filters),
    enabled: Boolean(wsId),
  });

export const annotationTaskOptions = (wsId: string, taskId: string) =>
  queryOptions({
    queryKey: annotationKeys.task(wsId, taskId),
    queryFn: () => api.getAnnotationTask(taskId),
    enabled: Boolean(wsId && taskId),
  });

export const annotationTaskItemsOptions = (wsId: string, taskId: string, status = "") =>
  queryOptions({
    queryKey: annotationKeys.items(wsId, taskId, status),
    queryFn: () => api.listAnnotationTaskItems(taskId, status),
    enabled: Boolean(wsId && taskId),
  });

export const capabilityPoliciesOptions = (wsId: string) =>
  queryOptions({
    queryKey: annotationKeys.policies(wsId),
    queryFn: () => api.listCapabilityPolicies(),
    enabled: Boolean(wsId),
  });

export const agentCapabilityPolicyOptions = (wsId: string, agentId: string) =>
  queryOptions({
    queryKey: annotationKeys.agentPolicy(wsId, agentId),
    queryFn: () => api.getAgentCapabilityPolicy(agentId),
    enabled: Boolean(wsId && agentId),
  });

export const assetImportProposalsOptions = (wsId: string, chatSessionId = "", status = "pending") =>
  queryOptions({
    queryKey: annotationKeys.importProposals(wsId, chatSessionId, status),
    queryFn: () => api.listAssetImportProposals(chatSessionId, status),
    enabled: Boolean(wsId),
  });
