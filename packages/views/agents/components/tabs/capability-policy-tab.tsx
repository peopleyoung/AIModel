"use client";

import { usePagedRows } from "../../../common/pagination";
import { displayText, policyEditor } from "../../../common/display-text";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  Archive,
  ArrowRight,
  CheckCircle2,
  FileCode2,
  History,
  Loader2,
  Lock,
  RefreshCw,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Upload,
} from "lucide-react";
import {
  agentCapabilityAuditOptions,
  agentCapabilityPolicyWorkspaceOptions,
  annotationKeys,
  capabilityPolicyValidationErrorResponseSchema,
  type AgentAssignedMcpServer,
  type AgentCapabilityPolicyVersion,
  type CapabilityPolicyMode,
  type CapabilityPolicyValidateResult,
  type CapabilityPolicyValidationError,
  type SelectedCapabilityServer,
} from "@multica/core/annotations";
import { api, ApiError, parseWithFallback } from "@multica/core/api";
import { projectListOptions } from "@multica/core/projects/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { toast } from "sonner";
import { useT } from "../../../i18n";

const DEFAULT_AGENT_POLICY_YAML = `schema_version: 2
policy_id: agent-capability-policy
domain: agent_custom
mode: strict_allowlist
title: 智能体能力边界策略
description: 仅放行已分配给该智能体的共享 HTTP MCP 服务中勾选的已审批工具。
sandbox:
  shell: false
  write_files: false
  read_files: false
  skills: false
  generic_multica_request: false
scope:
  workspace_bound: true
  project_scope: all
  asset_kinds:
    - dataset
    - model
allowed_builtin_tools:
  - name: read_attachment
state_guards:
  forbid_asset_direct_write: true
  forbid_human_mark_overwrite: true
  forbid_review_actions: true
  allowed_geometry_types: []
  require_human_confirmations: []
`;

type PolicySubTab = "visual" | "source" | "audit";

type ToolSelectionMap = Record<string, { checked: boolean; maxCalls: string }>;

function extractErrorDetails(err: unknown): CapabilityPolicyValidationError[] {
  if (err instanceof ApiError) {
    return parseWithFallback(
      err.body,
      capabilityPolicyValidationErrorResponseSchema,
      { errors: [] },
      { endpoint: "agent capability policy error" },
    ).errors;
  }
  return [];
}

function buildInitialSelections(
  assignedServers: AgentAssignedMcpServer[],
  activeCustomTools?: { server: string; tools: { name: string; max_calls?: number }[] }[],
): ToolSelectionMap {
  const map: ToolSelectionMap = {};
  const grantedByServer = new Map<string, Map<string, number | undefined>>();
  for (const grant of activeCustomTools ?? []) {
    const toolMap = new Map<string, number | undefined>();
    for (const tg of grant.tools) {
      toolMap.set(tg.name, tg.max_calls);
    }
    grantedByServer.set(grant.server, toolMap);
  }
  for (const srv of assignedServers) {
    const granted = grantedByServer.get(srv.name);
    for (const tool of srv.approved_tools) {
      const key = `${srv.id}\0${tool.tool_name}`;
      if (granted && granted.has(tool.tool_name)) {
        const mc = granted.get(tool.tool_name);
        map[key] = { checked: true, maxCalls: mc && mc > 0 ? String(mc) : "" };
      } else {
        map[key] = { checked: false, maxCalls: "" };
      }
    }
  }
  return map;
}

export function AgentCapabilityPolicyTab({
  workspaceId,
  agentId,
  canEdit,
  onNavigateToMcpConfig,
}: {
  workspaceId: string;
  agentId: string;
  canEdit: boolean;
  onNavigateToMcpConfig: () => void;
}) {
  const { t } = useT("settings");
  const qc = useQueryClient();
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const [subTab, setSubTab] = useState<PolicySubTab>("visual");
  const [mode, setMode] = useState<CapabilityPolicyMode>("standard");
  const [projectId, setProjectId] = useState<string>("");
  const [title, setTitle] = useState<string>("");
  const [selections, setSelections] = useState<ToolSelectionMap>({});
  const [savingVisual, setSavingVisual] = useState(false);

  // Source / version editor state
  const [sourceFormat, setSourceFormat] = useState<"yaml" | "json">("yaml");
  const [rawSource, setRawSource] = useState<string>(DEFAULT_AGENT_POLICY_YAML);
  const [validating, setValidating] = useState(false);
  const [publishingSource, setPublishingSource] = useState(false);
  const [activatingId, setActivatingId] = useState<string | null>(null);
  const [validation, setValidation] = useState<CapabilityPolicyValidateResult | null>(null);
  const [deprecateTarget, setDeprecateTarget] = useState<AgentCapabilityPolicyVersion | null>(null);
  const [deprecating, setDeprecating] = useState(false);

  // Agent-scoped audit filter state
  const [auditStatus, setAuditStatus] = useState<string>("all");
  const [auditServer, setAuditServer] = useState<string>("");
  const [auditTool, setAuditTool] = useState<string>("");

  const workspaceQuery = useQuery(agentCapabilityPolicyWorkspaceOptions(workspaceId, agentId));
  const projectsQuery = useQuery(projectListOptions(workspaceId));
  const auditQuery = useQuery({
    ...agentCapabilityAuditOptions(workspaceId, agentId, {
      status: auditStatus === "all" ? undefined : auditStatus,
      server_name: auditServer.trim() || undefined,
      tool_name: auditTool.trim() || undefined,
      limit: 200,
    }),
    enabled: Boolean(workspaceId && agentId && subTab === "audit"),
  });

  const wsData = workspaceQuery.data;
  const current = wsData?.current;
  const versions = wsData?.versions ?? [];
  const universalTools = wsData?.universal_tools ?? [];
  const assignedServers = useMemo(
    () => wsData?.assigned_mcp_servers ?? [],
    [wsData?.assigned_mcp_servers],
  );

  useEffect(() => {
    setValidation(null);
  }, [agentId]);

  useEffect(() => {
    if (!wsData) return;
    setMode(wsData.current.mode);
    setProjectId(wsData.current.project_id ?? "");
    setTitle(wsData.current.policy?.title ?? "");
    setSelections(
      buildInitialSelections(
        wsData.assigned_mcp_servers,
        wsData.current.policy?.allowed_custom_tools,
      ),
    );
    const activeVer = wsData.versions.find((v) => v.id === wsData.current.policy_version_id) ?? wsData.versions[0];
    if (activeVer && activeVer.raw_source) {
      setSourceFormat(activeVer.source_format);
      setRawSource(activeVer.raw_source);
    } else {
      setSourceFormat("yaml");
      setRawSource(DEFAULT_AGENT_POLICY_YAML);
    }
    setValidation(null);
  }, [wsData]);

  const invalidateAgentPolicy = () => {
    void qc.invalidateQueries({ queryKey: annotationKeys.agentPolicyWorkspace(workspaceId, agentId) });
    void qc.invalidateQueries({ queryKey: annotationKeys.agentPolicy(workspaceId, agentId) });
  };

  const toggleTool = (serverId: string, toolName: string, checked: boolean) => {
    const key = `${serverId}\0${toolName}`;
    setSelections((prev) => ({
      ...prev,
      [key]: { checked, maxCalls: prev[key]?.maxCalls ?? "" },
    }));
  };

  const setToolMaxCalls = (serverId: string, toolName: string, value: string) => {
    const key = `${serverId}\0${toolName}`;
    setSelections((prev) => ({
      ...prev,
      [key]: { checked: prev[key]?.checked ?? true, maxCalls: value },
    }));
  };

  const selectAllForServer = (srv: AgentAssignedMcpServer, checked: boolean) => {
    setSelections((prev) => {
      const next = { ...prev };
      for (const tool of srv.approved_tools) {
        const key = `${srv.id}\0${tool.tool_name}`;
        next[key] = { checked, maxCalls: prev[key]?.maxCalls ?? "" };
      }
      return next;
    });
  };

  const selectedServersPayload = useMemo<SelectedCapabilityServer[]>(() => {
    const out: SelectedCapabilityServer[] = [];
    for (const srv of assignedServers) {
      if (!srv.enabled || srv.transport !== "http") continue;
      const tools: { name: string; max_calls?: number }[] = [];
      for (const tool of srv.approved_tools) {
        const state = selections[`${srv.id}\0${tool.tool_name}`];
        if (!state?.checked) continue;
        const parsedMax = Number.parseInt(state.maxCalls.trim(), 10);
        tools.push(
          Number.isFinite(parsedMax) && parsedMax > 0
            ? { name: tool.tool_name, max_calls: parsedMax }
            : { name: tool.tool_name },
        );
      }
      if (tools.length > 0) {
        out.push({ server_id: srv.id, tools });
      }
    }
    return out;
  }, [assignedServers, selections]);

  const handleSaveVisual = async () => {
    setSavingVisual(true);
    try {
      if (mode === "standard") {
        await api.saveAgentCapabilityPolicy(agentId, {
          policy_id: "",
          policy_version_id: "",
          mode: "standard",
          project_id: "",
        });
        toast.success(t(($) => $.capability_policies.switch_standard_toast));
        invalidateAgentPolicy();
        return;
      }
      if (selectedServersPayload.length === 0) {
        toast.error(t(($) => $.capability_policies.visual_need_tool_error));
        return;
      }
      const res = await api.createAgentCapabilityPolicyVersion(agentId, {
        title: title.trim() || undefined,
        project_id: projectId || undefined,
        selected_servers: selectedServersPayload,
        activate: true,
      });
      toast.success(
        t(($) => $.capability_policies.visual_published_toast, {
          version: res.version.version_num,
        }),
      );
      invalidateAgentPolicy();
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.capability_policies.agent_save_failed),
      );
    } finally {
      setSavingVisual(false);
    }
  };

  const handleUploadFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > 64 * 1024) {
      toast.error(t(($) => $.capability_policies.file_too_large));
      return;
    }
    const text = await file.text();
    const detected: "yaml" | "json" = file.name.toLowerCase().endsWith(".json") ? "json" : "yaml";
    setSourceFormat(detected);
    setRawSource(text);
    setValidation(null);
  };

  const handleValidateSource = async () => {
    setValidating(true);
    try {
      const res = await api.validateAgentCapabilityPolicy(agentId, {
        source_format: sourceFormat,
        raw_source: rawSource,
      });
      setValidation(res);
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : t(($) => $.capability_policies.validate_failed),
      );
    } finally {
      setValidating(false);
    }
  };

  const handlePublishSource = async (activate: boolean) => {
    setPublishingSource(true);
    try {
      const res = await api.createAgentCapabilityPolicyVersion(agentId, {
        source_format: sourceFormat,
        raw_source: rawSource,
        project_id: projectId || undefined,
        activate,
      });
      setValidation(null);
      toast.success(
        t(($) => $.capability_policies.visual_published_toast, {
          version: res.version.version_num,
        }),
      );
      invalidateAgentPolicy();
    } catch (err) {
      const errs = extractErrorDetails(err);
      if (errs.length > 0) {
        setValidation({
          valid: false,
          source_format: sourceFormat,
          content_sha256: "",
          policy: null,
          errors: errs,
        });
      }
      toast.error(
        err instanceof Error ? err.message : t(($) => $.capability_policies.publish_failed),
      );
    } finally {
      setPublishingSource(false);
    }
  };

  const handleActivateVersion = async (ver: AgentCapabilityPolicyVersion) => {
    setActivatingId(ver.id);
    try {
      await api.saveAgentCapabilityPolicy(agentId, {
        policy_id: ver.compiled.policy_id || "agent-capability-policy",
        policy_version_id: ver.id,
        mode: "strict_allowlist",
        project_id: projectId || "",
      });
      toast.success(
        t(($) => $.capability_policies.activated_version_toast, {
          version: ver.version_num,
        }),
      );
      invalidateAgentPolicy();
    } catch (err) {
      toast.error(
        err instanceof Error
          ? err.message
          : t(($) => $.capability_policies.activate_version_failed),
      );
    } finally {
      setActivatingId(null);
    }
  };

  const handleConfirmDeprecate = async () => {
    if (!deprecateTarget) return;
    setDeprecating(true);
    try {
      await api.deprecateAgentCapabilityPolicyVersion(agentId, deprecateTarget.id);
      toast.success(
        t(($) => $.capability_policies.deprecated_toast, {
          policyId: deprecateTarget.compiled.policy_id || "agent-policy",
          version: deprecateTarget.version_num,
          count: current?.policy_version_id === deprecateTarget.id ? 1 : 0,
        }),
      );
      setDeprecateTarget(null);
      invalidateAgentPolicy();
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : t(($) => $.capability_policies.deprecate_failed),
      );
    } finally {
      setDeprecating(false);
    }
  };

  const sourceView = policyEditor(rawSource);
  const auditPage = usePagedRows(auditQuery.data ?? [], JSON.stringify([agentId, auditStatus, auditServer, auditTool]));
  const auditItems = auditPage.items;

  const projectItems = useMemo(
    () => [
      { value: "__all__", label: t(($) => $.capability_policies.agent_project_all) },
      ...(projectsQuery.data ?? []).map((p) => ({ value: p.id, label: p.title })),
    ],
    [projectsQuery.data, t],
  );

  const sourceFormatItems = useMemo(
    () => [
      { value: "yaml", label: "YAML" },
      { value: "json", label: "JSON" },
    ],
    [],
  );

  const auditStatusItems = useMemo(
    () => [
      { value: "all", label: t(($) => $.capability_policies.audit_status_all) },
      { value: "allowed", label: t($ => $.capability_policies.audit_states.allowed) },
      { value: "denied_policy", label: t($ => $.capability_policies.audit_states.denied_policy) },
      { value: "denied_schema", label: t($ => $.capability_policies.audit_states.denied_schema) },
      { value: "denied_drift", label: t($ => $.capability_policies.audit_states.denied_drift) },
      { value: "denied_limit", label: t($ => $.capability_policies.audit_states.denied_limit) },
      { value: "denied_claim", label: t($ => $.capability_policies.audit_states.denied_claim) },
      { value: "credential_revoked", label: t($ => $.capability_policies.audit_states.credential_revoked) },
      { value: "upstream_error", label: t($ => $.capability_policies.audit_states.upstream_error) },
    ],
    [t],
  );

  const riskBadgeLabel = (risk: "read" | "write" | "compute") => {
    if (risk === "write") return t(($) => $.capability_policies.risk_write);
    if (risk === "compute") return t(($) => $.capability_policies.risk_compute);
    return t(($) => $.capability_policies.risk_read);
  };

  if (workspaceQuery.isLoading) {
    return (
      <div className="flex items-center gap-2 py-8 text-caption text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-caption text-muted-foreground">
          {t(($) => $.capability_policies.agent_description)}
        </p>
        {current?.mode === "strict_allowlist" && (
          <Badge variant="outline" className="gap-1 border-amber-500/40 text-amber-600 dark:text-amber-400">
            <Lock className="h-3 w-3" aria-hidden="true" />
            {t(($) => $.capability_policies.strict_badge)}
            {current.policy_version_num > 0 ? ` · v${current.policy_version_num}` : ""}
          </Badge>
        )}
      </div>

      {/* Sub-tabs */}
      <div className="flex flex-wrap items-center gap-2 border-b pb-2" role="tablist">
        <Button
          type="button"
          role="tab"
          aria-selected={subTab === "visual"}
          size="sm"
          variant={subTab === "visual" ? "secondary" : "ghost"}
          onClick={() => setSubTab("visual")}
        >
          <ShieldCheck className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
          {t(($) => $.capability_policies.tab_visual)}
        </Button>
        <Button
          type="button"
          role="tab"
          aria-selected={subTab === "source"}
          size="sm"
          variant={subTab === "source" ? "secondary" : "ghost"}
          onClick={() => setSubTab("source")}
        >
          <FileCode2 className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
          {t(($) => $.capability_policies.tab_source)}
          {versions.length > 0 && (
            <Badge variant="outline" className="ml-1.5 px-1.5 py-0 text-xs">
              {versions.length}
            </Badge>
          )}
        </Button>
        <Button
          type="button"
          role="tab"
          aria-selected={subTab === "audit"}
          size="sm"
          variant={subTab === "audit" ? "secondary" : "ghost"}
          onClick={() => setSubTab("audit")}
        >
          <History className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
          {t(($) => $.capability_policies.tab_agent_audit)}
        </Button>
      </div>

      {subTab === "visual" && (
        <div className="space-y-6">
          {/* Mode selector */}
          <div className="grid gap-3 sm:grid-cols-2">
            <button
              type="button"
              disabled={!canEdit}
              onClick={() => setMode("standard")}
              className={`rounded-lg border p-3.5 text-left transition-colors ${
                mode === "standard"
                  ? "border-primary bg-primary/5"
                  : "border-surface-border hover:bg-muted/30"
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-body font-medium">
                  {t(($) => $.capability_policies.agent_mode_standard)}
                </span>
                {mode === "standard" && <CheckCircle2 className="h-4 w-4 text-primary" aria-hidden="true" />}
              </div>
              <p className="mt-1 text-caption text-muted-foreground">
                {t(($) => $.capability_policies.mode_standard_desc)}
              </p>
            </button>
            <button
              type="button"
              disabled={!canEdit}
              onClick={() => setMode("strict_allowlist")}
              className={`rounded-lg border p-3.5 text-left transition-colors ${
                mode === "strict_allowlist"
                  ? "border-amber-500/60 bg-amber-500/5"
                  : "border-surface-border hover:bg-muted/30"
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-body font-medium">
                  {t(($) => $.capability_policies.mode_strict)}
                </span>
                {mode === "strict_allowlist" && <Lock className="h-4 w-4 text-amber-600 dark:text-amber-400" aria-hidden="true" />}
              </div>
              <p className="mt-1 text-caption text-muted-foreground">
                {t(($) => $.capability_policies.mode_strict_desc)}
              </p>
            </button>
          </div>

          {/* Universal always-on read-only tools */}
          <div className="rounded-lg border bg-muted/20 p-3.5 space-y-2">
            <div className="flex items-center gap-1.5 text-body font-medium">
              <Shield className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
              <span>{t(($) => $.capability_policies.universal_title)}</span>
            </div>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.capability_policies.universal_desc)}
            </p>
            <div className="flex flex-wrap gap-1.5 pt-1">
              {universalTools.map((tool) => (
                <Badge key={tool.name} variant="secondary" className="font-mono text-xs" title={displayText(tool.description)}>
                  {tool.name}
                </Badge>
              ))}
            </div>
          </div>

          {mode === "strict_allowlist" && (
            <>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="agent-policy-title">
                    {t(($) => $.capability_policies.policy_title_label)}
                  </Label>
                  <Input
                    id="agent-policy-title"
                    disabled={!canEdit}
                    value={title}
                    onChange={(e) => setTitle(e.target.value)}
                    placeholder={t(($) => $.capability_policies.policy_title_placeholder)}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="agent-policy-project">
                    {t(($) => $.capability_policies.agent_project_scope)}
                  </Label>
                  <Select
                    disabled={!canEdit}
                    items={projectItems}
                    value={projectId || "__all__"}
                    onValueChange={(v) => setProjectId(v === "__all__" ? "" : (v ?? ""))}
                  >
                    <SelectTrigger id="agent-policy-project">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {projectItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>

              {/* Sandbox invariants strip */}
              <div className="flex flex-wrap gap-1.5">
                <Badge variant="outline">{t(($) => $.capability_policies.guard_no_shell)}</Badge>
                <Badge variant="outline">{t(($) => $.capability_policies.guard_no_write_files)}</Badge>
                <Badge variant="outline">{t(($) => $.capability_policies.guard_no_external_mcp)}</Badge>
                <Badge variant="outline">{t(($) => $.capability_policies.guard_no_generic_request)}</Badge>
                <Badge variant="outline">{t(($) => $.capability_policies.guard_no_review)}</Badge>
              </div>

              {/* Assigned shared HTTP MCP servers */}
              <section className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h3 className="text-body font-medium">
                      {t(($) => $.capability_policies.assigned_servers_title)}
                    </h3>
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.capability_policies.assigned_servers_desc)}
                    </p>
                  </div>
                  <Button type="button" size="sm" variant="outline" onClick={onNavigateToMcpConfig}>
                    {t(($) => $.capability_policies.goto_mcp_config)}
                    <ArrowRight className="ml-1.5 h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                </div>

                {assignedServers.length === 0 ? (
                  <div className="rounded-lg border border-dashed p-5 text-center space-y-3">
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.capability_policies.assigned_servers_empty)}
                    </p>
                    <Button type="button" size="sm" variant="outline" onClick={onNavigateToMcpConfig}>
                      {t(($) => $.capability_policies.goto_mcp_config)}
                      <ArrowRight className="ml-1.5 h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                  </div>
                ) : (
                  <div className="space-y-3">
                    {assignedServers.map((srv) => {
                      const usable = srv.enabled && srv.transport === "http";
                      return (
                        <div key={srv.id} className="rounded-lg border bg-surface-raised/40 p-4 space-y-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex items-center gap-2">
                              <span className="font-mono text-body font-medium">{srv.name}</span>
                              <Badge variant="outline">{srv.transport.toUpperCase()}</Badge>
                              {!srv.enabled && (
                                <Badge variant="secondary">
                                  {t(($) => $.capability_policies.server_disabled_badge)}
                                </Badge>
                              )}
                              {srv.transport !== "http" && (
                                <Badge variant="secondary">
                                  {t(($) => $.capability_policies.server_non_http_badge)}
                                </Badge>
                              )}
                            </div>
                            {canEdit && usable && srv.approved_tools.length > 0 && (
                              <div className="flex items-center gap-1.5">
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="ghost"
                                  onClick={() => selectAllForServer(srv, true)}
                                >
                                  {t(($) => $.capability_policies.select_all_tools)}
                                </Button>
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="ghost"
                                  onClick={() => selectAllForServer(srv, false)}
                                >
                                  {t(($) => $.capability_policies.clear_tools)}
                                </Button>
                              </div>
                            )}
                          </div>

                          {usable && srv.approved_tools.length === 0 ? (
                            <p className="text-caption text-muted-foreground">
                              {t(($) => $.capability_policies.server_no_approved_pins)}
                            </p>
                          ) : usable ? (
                            <div className="divide-y rounded-md border bg-background">
                              {srv.approved_tools.map((tool) => {
                                const key = `${srv.id}\0${tool.tool_name}`;
                                const state = selections[key] ?? { checked: false, maxCalls: "" };
                                return (
                                  <div
                                    key={tool.tool_name}
                                    className="flex flex-wrap items-start justify-between gap-3 px-3 py-2.5"
                                  >
                                    <label className="flex min-w-0 flex-1 items-start gap-2.5 cursor-pointer">
                                      <Checkbox
                                        checked={state.checked}
                                        disabled={!canEdit}
                                        onCheckedChange={(checked) =>
                                          toggleTool(srv.id, tool.tool_name, checked === true)
                                        }
                                        className="mt-0.5"
                                      />
                                      <div className="min-w-0 flex-1 space-y-0.5">
                                        <div className="flex flex-wrap items-center gap-1.5">
                                          <span className="font-mono text-caption font-medium">
                                            {tool.tool_name}
                                          </span>
                                          <Badge variant="outline" className="text-[11px]">
                                            {riskBadgeLabel(tool.risk)}
                                          </Badge>
                                        </div>
                                        {tool.description && (
                                          <p className="text-caption text-muted-foreground">
                                            {tool.description}
                                          </p>
                                        )}
                                      </div>
                                    </label>
                                    {state.checked && (
                                      <Input
                                        type="number"
                                        min={1}
                                        max={256}
                                        disabled={!canEdit}
                                        value={state.maxCalls}
                                        onChange={(e) =>
                                          setToolMaxCalls(srv.id, tool.tool_name, e.target.value)
                                        }
                                        placeholder={t(($) => $.capability_policies.max_calls_placeholder)}
                                        className="h-8 w-24 shrink-0 font-mono text-xs"
                                      />
                                    )}
                                  </div>
                                );
                              })}
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                )}
              </section>
            </>
          )}

          {canEdit && (
            <div className="flex items-center justify-end gap-2 border-t pt-4">
              <Button type="button" onClick={() => void handleSaveVisual()} disabled={savingVisual}>
                {savingVisual && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                {mode === "standard"
                  ? t(($) => $.capability_policies.save_standard_action)
                  : t(($) => $.capability_policies.save_visual_action)}
              </Button>
            </div>
          )}
        </div>
      )}

      {subTab === "source" && (
        <div className="space-y-6">
          {/* Source editor */}
          <section className="rounded-lg border p-4 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="text-body font-medium">
                  {t(($) => $.capability_policies.editor_title)}
                </h3>
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.capability_policies.editor_description)}
                </p>
              </div>
              {canEdit && (
                <div className="flex items-center gap-2">
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".yaml,.yml,.json"
                    className="hidden"
                    onChange={(e) => void handleUploadFile(e)}
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <Upload className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
                    {t(($) => $.capability_policies.upload_file)}
                  </Button>
                  <Select
                    items={sourceFormatItems}
                    value={sourceFormat}
                    onValueChange={(v) => {
                      setSourceFormat(v === "json" ? "json" : "yaml");
                      setValidation(null);
                    }}
                  >
                    <SelectTrigger className="h-8 w-24" aria-label={t(($) => $.capability_policies.format_label)}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {sourceFormatItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}
            </div>

            <Textarea
              value={sourceView.text}
              readOnly={!canEdit}
              onChange={(e) => {
                setRawSource(sourceView.restore(e.target.value));
                setValidation(null);
              }}
              rows={16}
              spellCheck={false}
              aria-label={t(($) => $.capability_policies.source_label)}
              className="font-mono text-xs leading-relaxed"
            />

            {validation && (
              <div
                className={`rounded-md border p-3 text-caption ${
                  validation.valid
                    ? "border-emerald-500/40 bg-emerald-500/5 text-emerald-700 dark:text-emerald-300"
                    : "border-destructive/40 bg-destructive/5 text-destructive"
                }`}
              >
                {validation.valid ? (
                  <div className="flex items-center gap-2">
                    <CheckCircle2 className="h-4 w-4 shrink-0" aria-hidden="true" />
                    <div>
                      <p className="font-medium">{t(($) => $.capability_policies.validation_passed)}</p>
                      <p className="font-mono text-xs opacity-80">
                        {t(($) => $.capability_policies.validation_summary, {
                          policyId: displayText(validation.policy?.policy_id),
                          builtinCount: validation.policy?.allowed_builtin_tools?.length ?? 0,
                          customCount:
                            validation.policy?.allowed_custom_tools?.reduce(
                              (sum, g) => sum + g.tools.length,
                              0,
                            ) ?? 0,
                        })}
                      </p>
                    </div>
                  </div>
                ) : (
                  <div className="space-y-1.5">
                    <div className="flex items-center gap-1.5 font-medium">
                      <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                      <span>
                        {t(($) => $.capability_policies.validation_failed, {
                          count: validation.errors.length,
                        })}
                      </span>
                    </div>
                    <ul className="space-y-1 pl-5 list-disc font-mono text-xs">
                      {validation.errors.map((err, i) => (
                        <li key={`${err.path}-${err.line}-${i}`}>
                          {err.line > 0 ? `L${err.line}:${err.column} ` : ""}
                          {err.path ? `[${err.path}] ` : ""}
                          {displayText(err.message)}
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            )}

            {canEdit && (
              <div className="flex flex-wrap items-center justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void handleValidateSource()}
                  disabled={validating || !rawSource.trim()}
                >
                  {validating && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                  {t(($) => $.capability_policies.validate_action)}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => void handlePublishSource(false)}
                  disabled={publishingSource || !rawSource.trim()}
                >
                  {t(($) => $.capability_policies.publish_only)}
                </Button>
                <Button
                  type="button"
                  onClick={() => void handlePublishSource(true)}
                  disabled={publishingSource || !rawSource.trim()}
                >
                  {publishingSource && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                  {t(($) => $.capability_policies.publish_and_activate)}
                </Button>
              </div>
            )}
          </section>

          {/* Agent version history */}
          <section className="space-y-3">
            <h3 className="text-body font-medium">
              {t(($) => $.capability_policies.agent_versions_title)}
            </h3>
            {versions.length === 0 ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.capability_policies.agent_versions_empty)}
              </p>
            ) : (
              <div className="divide-y rounded-lg border">
                {versions.map((ver) => {
                  const isCurrent =
                    current?.mode === "strict_allowlist" && current.policy_version_id === ver.id;
                  return (
                    <div key={ver.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono text-body font-medium">{`v${ver.version_num}`}</span>
                          <span className="truncate text-body">{displayText(ver.title || ver.compiled.policy_id)}</span>
                          {isCurrent && (
                            <Badge variant="default">
                              {t(($) => $.capability_policies.version_current_badge)}
                            </Badge>
                          )}
                          <Badge variant={ver.status === "active" ? "secondary" : "outline"}>
                            {ver.status === "active"
                              ? t(($) => $.capability_policies.status_active)
                              : t(($) => $.capability_policies.status_deprecated)}
                          </Badge>
                        </div>
                        <p className="font-mono text-xs text-muted-foreground">
                          {ver.source_format.toUpperCase()}
                        </p>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() => {
                            setSourceFormat(ver.source_format);
                            setRawSource(ver.raw_source);
                            setValidation(null);
                          }}
                        >
                          {t(($) => $.capability_policies.load_into_editor)}
                        </Button>
                        {canEdit && ver.status === "active" && !isCurrent && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={activatingId === ver.id}
                            onClick={() => void handleActivateVersion(ver)}
                          >
                            {activatingId === ver.id && (
                              <Loader2 className="mr-1 h-3 w-3 animate-spin" aria-hidden="true" />
                            )}
                            {t(($) => $.capability_policies.activate_version_action)}
                          </Button>
                        )}
                        {canEdit && ver.status === "active" && (
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            onClick={() => setDeprecateTarget(ver)}
                          >
                            <Archive className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
                            {t(($) => $.capability_policies.deprecate_action)}
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </div>
      )}

      {subTab === "audit" && (
        <section className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-caption text-muted-foreground">
              {t(($) => $.capability_policies.agent_audit_description)}
            </p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void auditQuery.refetch()}
              disabled={auditQuery.isFetching}
            >
              <RefreshCw
                className={`mr-1.5 h-3.5 w-3.5 ${auditQuery.isFetching ? "animate-spin" : ""}`}
                aria-hidden="true"
              />
              {t(($) => $.capability_policies.audit_refresh)}
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Select
              items={auditStatusItems}
              value={auditStatus}
              onValueChange={(v) => setAuditStatus(v ?? "all")}
            >
              <SelectTrigger className="h-8 w-44" aria-label={t(($) => $.capability_policies.audit_filter_status)}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {auditStatusItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Input
              value={auditServer}
              onChange={(e) => setAuditServer(e.target.value)}
              placeholder={t(($) => $.capability_policies.audit_filter_server)}
              className="h-8 w-44"
            />
            <Input
              value={auditTool}
              onChange={(e) => setAuditTool(e.target.value)}
              placeholder={t(($) => $.capability_policies.audit_filter_tool)}
              className="h-8 w-48"
            />
          </div>

          {auditQuery.isLoading ? (
            <div className="flex items-center gap-2 py-8 text-caption text-muted-foreground">
              <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
            </div>
          ) : auditItems.length === 0 ? (
            <p className="rounded-lg border border-dashed py-8 text-center text-caption text-muted-foreground">
              {t(($) => $.capability_policies.audit_empty)}
            </p>
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <table className="w-full text-left text-xs">
                <thead className="border-b bg-muted/40 text-muted-foreground">
                  <tr>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_time)}</th>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_server)}</th>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_tool)}</th>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_status)}</th>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_duration)}</th>
                    <th className="px-3 py-2 font-medium">{t(($) => $.capability_policies.audit_col_details)}</th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {auditItems.map((item) => (
                    <tr key={item.id} className="hover:bg-muted/20">
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-muted-foreground">
                        {item.created_at ? new Date(item.created_at).toLocaleString() : "-"}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono">{displayText(item.server_name)}</td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono font-medium">{displayText(item.tool_name)}</td>
                      <td className="whitespace-nowrap px-3 py-2">
                        <Badge
                          variant={item.status === "allowed" ? "secondary" : "destructive"}
                          className="font-mono text-[11px]"
                        >
                          {item.status !== "allowed" && (
                            <ShieldAlert className="mr-1 h-3 w-3" aria-hidden="true" />
                          )}
                          {auditStatusItems.find(entry => entry.value === item.status)?.label ?? "—"}
                        </Badge>
                      </td>
                      <td className="whitespace-nowrap px-3 py-2 font-mono text-muted-foreground">
                        {`${item.duration_ms}ms`}
                      </td>
                      <td className="max-w-xs truncate px-3 py-2 font-mono text-muted-foreground" title={displayText(item.arguments_preview || item.error_code)}>
                        {item.error_code ? `${displayText(item.error_code)} ` : ""}
                        {displayText(item.arguments_preview)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {auditPage.controls}
            </div>
          )}
        </section>
      )}

      <AlertDialog
        open={deprecateTarget !== null}
        onOpenChange={(open) => !open && !deprecating && setDeprecateTarget(null)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.capability_policies.deprecate_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.capability_policies.deprecate_description, {
                policyId: displayText(deprecateTarget?.compiled.policy_id),
                version: deprecateTarget?.version_num ?? 0,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deprecating}>
              {t(($) => $.members.confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => void handleConfirmDeprecate()}
              disabled={deprecating}
            >
              {deprecating && <Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
              {t(($) => $.capability_policies.deprecate_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
