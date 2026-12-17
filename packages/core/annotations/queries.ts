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
  workspacePolicies: (wsId: string) => ["workspace-capability-policies", wsId] as const,
  agentPolicy: (wsId: string, agentId: string) =>
    ["capability-policies", wsId, "agent", agentId] as const,
  agentPolicyWorkspace: (wsId: string, agentId: string) =>
    ["capability-policies", wsId, "agent", agentId, "workspace"] as const,
  agentCapabilityAudit: (wsId: string, agentId: string, filters?: Record<string, string>) =>
    ["capability-policies", wsId, "agent", agentId, "audit", filters ?? {}] as const,
  mcpPinnedTools: (wsId: string, serverId: string) =>
    ["workspace-mcp-pinned-tools", wsId, serverId] as const,
  capabilityAudit: (wsId: string, filters?: Record<string, string>) =>
    ["capability-broker-audit", wsId, filters ?? {}] as const,
  importProposals: (wsId: string, chatSessionId = "", status = "pending", issueId = "") =>
    ["asset-import-proposals", wsId, chatSessionId, issueId, status] as const,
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

export const workspaceCapabilityPoliciesOptions = (wsId: string) =>
  queryOptions({
    queryKey: annotationKeys.workspacePolicies(wsId),
    queryFn: () => api.listWorkspaceCapabilityPolicies(wsId),
    enabled: Boolean(wsId),
  });

export const workspaceMcpPinnedToolsOptions = (wsId: string, serverId: string) =>
  queryOptions({
    queryKey: annotationKeys.mcpPinnedTools(wsId, serverId),
    queryFn: () => api.listWorkspaceMcpPinnedTools(wsId, serverId),
    enabled: Boolean(wsId && serverId),
  });

export const workspaceCapabilityAuditOptions = (
  wsId: string,
  filters?: { agent_id?: string; task_id?: string; status?: string; server_name?: string; tool_name?: string; limit?: number },
) =>
  queryOptions({
    queryKey: annotationKeys.capabilityAudit(
      wsId,
      Object.fromEntries(
        Object.entries(filters ?? {})
          .filter(([, v]) => v !== undefined && v !== "")
          .map(([k, v]) => [k, String(v)]),
      ),
    ),
    queryFn: () => api.listWorkspaceCapabilityAudit(wsId, filters),
    enabled: Boolean(wsId),
  });

export const agentCapabilityPolicyOptions = (wsId: string, agentId: string) =>
  queryOptions({
    queryKey: annotationKeys.agentPolicy(wsId, agentId),
    queryFn: () => api.getAgentCapabilityPolicy(agentId),
    enabled: Boolean(wsId && agentId),
  });

export const agentCapabilityPolicyWorkspaceOptions = (wsId: string, agentId: string) =>
  queryOptions({
    queryKey: annotationKeys.agentPolicyWorkspace(wsId, agentId),
    queryFn: () => api.getAgentCapabilityPolicyWorkspace(agentId),
    enabled: Boolean(wsId && agentId),
  });

export const agentCapabilityAuditOptions = (
  wsId: string,
  agentId: string,
  filters?: { task_id?: string; status?: string; server_name?: string; tool_name?: string; limit?: number },
) =>
  queryOptions({
    queryKey: annotationKeys.agentCapabilityAudit(
      wsId,
      agentId,
      Object.fromEntries(
        Object.entries(filters ?? {})
          .filter(([, v]) => v !== undefined && v !== "")
          .map(([k, v]) => [k, String(v)]),
      ),
    ),
    queryFn: () => api.listAgentCapabilityAudit(agentId, filters),
    enabled: Boolean(wsId && agentId),
  });

export const assetImportProposalsOptions = (
  wsId: string,
  chatSessionId = "",
  status = "pending",
  issueId = "",
) =>
  queryOptions({
    queryKey: annotationKeys.importProposals(wsId, chatSessionId, status, issueId),
    queryFn: () => api.listAssetImportProposals(chatSessionId, status, issueId),
    enabled: Boolean(wsId && (chatSessionId || issueId)),
  });
