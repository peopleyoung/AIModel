"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  Copy,
  FileCode2,
  Loader2,
  RefreshCw,
  ScrollText,
  ShieldCheck,
  Upload,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  workspaceCapabilityAuditOptions,
  workspaceCapabilityPoliciesOptions,
  type CapabilityBrokerAuditStatus,
  type CapabilityPolicyValidateResult,
  type CapabilityToolGrant,
  type WorkspaceCapabilityPolicyVersion,
} from "@multica/core/annotations";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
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
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";

const MAX_POLICY_SOURCE_BYTES = 64 * 1024;

const STARTER_POLICY_YAML = `schema_version: 2
policy_id: custom-annotation-policy
domain: data_annotation
mode: strict_allowlist
title: Custom Annotation Policy
description: Strict allowlist combining built-in annotation tools and pinned HTTP MCP tools.
sandbox:
  shell: false
  write_files: false
  read_files: false
  skills: false
  external_mcp: false
  generic_multica_request: false
scope:
  workspace_bound: true
  project_scope: all
  asset_kinds: [dataset, annotation_spec, annotation_task]
allowed_builtin_tools:
  - name: annotation_list_assets
    max_calls: 30
  - name: annotation_list_tasks
    max_calls: 30
  - name: annotation_read_image
    max_calls: 200
  - name: annotation_save_ai_draft
    max_calls: 200
allowed_custom_tools: []
state_guards:
  forbid_asset_direct_write: true
  forbid_human_mark_overwrite: true
  forbid_review_actions: true
  allowed_geometry_types: [bbox, polygon, mask]
  require_human_confirmations: [asset_import, annotation_task_create]
`;

const AUDIT_STATUSES: CapabilityBrokerAuditStatus[] = [
  "allowed",
  "denied_policy",
  "denied_schema",
  "denied_drift",
  "denied_limit",
  "denied_claim",
  "credential_revoked",
  "upstream_error",
];

function auditStatusBadgeVariant(
  status: CapabilityBrokerAuditStatus,
): "default" | "secondary" | "destructive" | "outline" {
  if (status === "allowed") return "secondary";
  if (status === "upstream_error") return "outline";
  return "destructive";
}

export function CapabilityPoliciesTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const currentMember = useCurrentMember(wsId);
  const canManage =
    currentMember.role === "owner" || currentMember.role === "admin";
  const queryClient = useQueryClient();

  const [activeView, setActiveView] = useState<"policies" | "audit">("policies");

  // --- Policies & Editor state ---
  const policiesQuery = useQuery(workspaceCapabilityPoliciesOptions(wsId));
  const [sourceFormat, setSourceFormat] = useState<"yaml" | "json">("yaml");
  const [source, setSource] = useState(STARTER_POLICY_YAML);
  const [validation, setValidation] = useState<CapabilityPolicyValidateResult | null>(
    null,
  );
  const [deprecatingVersion, setDeprecatingVersion] =
    useState<WorkspaceCapabilityPolicyVersion | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // --- Audit Log state ---
  const [auditStatus, setAuditStatus] = useState("");
  const [auditServerName, setAuditServerName] = useState("");
  const [auditToolName, setAuditToolName] = useState("");
  const auditQuery = useQuery({
    ...workspaceCapabilityAuditOptions(wsId, {
      status: auditStatus || undefined,
      server_name: auditServerName.trim() || undefined,
      tool_name: auditToolName.trim() || undefined,
      limit: 100,
    }),
    enabled: Boolean(wsId && activeView === "audit"),
  });

  const validateMutation = useMutation({
    mutationFn: () =>
      api.validateWorkspaceCapabilityPolicy(wsId, source, sourceFormat),
    onSuccess: (result) => {
      setValidation(result);
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.capability_policies.validate_failed),
      );
    },
  });

  const publishMutation = useMutation({
    mutationFn: () =>
      api.createWorkspaceCapabilityPolicy(wsId, source, sourceFormat),
    onSuccess: (version) => {
      setValidation(null);
      void queryClient.invalidateQueries({
        queryKey: annotationKeys.workspacePolicies(wsId),
      });
      toast.success(
        t(($) => $.capability_policies.published_toast, {
          policyId: version.policy_id,
          version: version.version_num,
        }),
      );
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.capability_policies.publish_failed),
      );
    },
  });

  const deprecateMutation = useMutation({
    mutationFn: (versionId: string) =>
      api.deprecateWorkspaceCapabilityPolicy(wsId, versionId),
    onSuccess: (res) => {
      setDeprecatingVersion(null);
      void queryClient.invalidateQueries({
        queryKey: annotationKeys.workspacePolicies(wsId),
      });
      toast.success(
        t(($) => $.capability_policies.deprecated_toast, {
          policyId: res.version.policy_id,
          version: res.version.version_num,
          count: res.bound_agent_count,
        }),
      );
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.capability_policies.deprecate_failed),
      );
    },
  });

  const handleFileUpload = async (file: File | undefined) => {
    if (!file) return;
    if (file.size > MAX_POLICY_SOURCE_BYTES) {
      toast.error(t(($) => $.capability_policies.file_too_large));
      return;
    }
    const text = await file.text();
    const ext = file.name.toLowerCase().endsWith(".json") ? "json" : "yaml";
    setSourceFormat(ext);
    setSource(text);
    setValidation(null);
  };

  const loadSourceIntoEditor = (raw: string, format: "yaml" | "json") => {
    setSourceFormat(format);
    setSource(raw);
    setValidation(null);
  };

  const builtins = policiesQuery.data?.builtins ?? [];
  const customPolicies = policiesQuery.data?.custom_policies ?? [];
  const auditItems = auditQuery.data ?? [];

  return (
    <SettingsTab
      title={t(($) => $.capability_policies.title)}
      description={t(($) => $.capability_policies.description)}
      scope="workspace"
    >
      {!canManage && !currentMember.isLoading ? (
        <SettingsReadOnlyNotice wsId={wsId} />
      ) : null}

      <div
        role="tablist"
        aria-label={t(($) => $.capability_policies.title)}
        className="flex items-center gap-2 border-b border-surface-border pb-3"
      >
        <Button
          type="button"
          role="tab"
          aria-selected={activeView === "policies"}
          variant={activeView === "policies" ? "brand" : "ghost"}
          size="sm"
          onClick={() => setActiveView("policies")}
        >
          <ShieldCheck className="size-4" aria-hidden="true" />
          {t(($) => $.capability_policies.tab_policies)}
        </Button>
        <Button
          type="button"
          role="tab"
          aria-selected={activeView === "audit"}
          variant={activeView === "audit" ? "brand" : "ghost"}
          size="sm"
          onClick={() => setActiveView("audit")}
        >
          <ScrollText className="size-4" aria-hidden="true" />
          {t(($) => $.capability_policies.tab_audit)}
        </Button>
      </div>

      {activeView === "policies" ? (
        <div className="space-y-8">
          <SettingsSection
            title={t(($) => $.capability_policies.builtins_title)}
            description={t(($) => $.capability_policies.builtins_description)}
          >
            <SettingsCard>
              {policiesQuery.isLoading ? (
                <div className="flex items-center justify-center py-8 text-muted-foreground">
                  <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                </div>
              ) : builtins.length === 0 ? (
                <div className="px-4 py-6 text-center text-caption text-muted-foreground">
                  {t(($) => $.capability_policies.builtins_empty)}
                </div>
              ) : (
                <ul className="divide-y divide-surface-border">
                  {builtins.map((builtin) => (
                    <li key={builtin.policy_id} className="space-y-2.5 p-4">
                      <div className="flex flex-wrap items-start justify-between gap-2">
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-body font-medium text-foreground">
                              {builtin.title || builtin.policy_id}
                            </span>
                            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
                              {builtin.policy_id}
                            </code>
                            <Badge variant="secondary">
                              {t(($) => $.capability_policies.builtin_badge)}
                            </Badge>
                            {builtin.content_sha256 ? (
                              <code className="font-mono text-micro text-muted-foreground">
                                {builtin.content_sha256.slice(0, 19)}
                              </code>
                            ) : null}
                          </div>
                          {builtin.description ? (
                            <p className="text-caption text-muted-foreground">
                              {builtin.description}
                            </p>
                          ) : null}
                        </div>
                        {canManage && builtin.raw_source ? (
                          <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            onClick={() =>
                              loadSourceIntoEditor(
                                builtin.raw_source!,
                                builtin.source_format === "json" ? "json" : "yaml",
                              )
                            }
                          >
                            <Copy className="size-3.5" aria-hidden="true" />
                            {t(($) => $.capability_policies.load_into_editor)}
                          </Button>
                        ) : null}
                      </div>

                      <div className="flex flex-wrap gap-1">
                        {(builtin.allowed_builtin_tools &&
                        builtin.allowed_builtin_tools.length > 0
                          ? builtin.allowed_builtin_tools
                          : builtin.allowed_tools.map((name): CapabilityToolGrant => ({ name }))
                        ).map((grant) => (
                          <code
                            key={grant.name}
                            className="rounded border border-surface-border bg-background px-1.5 py-0.5 font-mono text-micro text-foreground"
                          >
                            {grant.name}
                            {grant.max_calls ? ` ≤${grant.max_calls}` : ""}
                          </code>
                        ))}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SettingsCard>
          </SettingsSection>

          <SettingsSection
            title={t(($) => $.capability_policies.custom_title)}
            description={t(($) => $.capability_policies.custom_description)}
          >
            <SettingsCard>
              {policiesQuery.isLoading ? (
                <div className="flex items-center justify-center py-8 text-muted-foreground">
                  <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                </div>
              ) : customPolicies.length === 0 ? (
                <div className="px-4 py-8 text-center text-caption text-muted-foreground">
                  {t(($) => $.capability_policies.custom_empty)}
                </div>
              ) : (
                <ul className="divide-y divide-surface-border">
                  {customPolicies.map((group) => (
                    <li key={group.policy_id} className="space-y-3 p-4">
                      <div className="space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-body font-medium text-foreground">
                            {group.title || group.policy_id}
                          </span>
                          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
                            {group.policy_id}
                          </code>
                          <Badge variant="outline">
                            {t(($) => $.capability_policies.version_count, {
                              count: group.versions.length,
                            })}
                          </Badge>
                        </div>
                        {group.description ? (
                          <p className="text-caption text-muted-foreground">
                            {group.description}
                          </p>
                        ) : null}
                      </div>

                      <div className="space-y-2">
                        {group.versions.map((version) => {
                          const customGrants =
                            version.compiled_policy.allowed_custom_tools ?? [];
                          return (
                            <div
                              key={version.id}
                              className="rounded-lg border border-surface-border bg-muted/20 p-3"
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <div className="flex flex-wrap items-center gap-2">
                                  <Badge
                                    variant={
                                      version.status === "active"
                                        ? "secondary"
                                        : "outline"
                                    }
                                  >
                                    {`v${version.version_num} · ${
                                      version.status === "active"
                                        ? t(($) => $.capability_policies.status_active)
                                        : t(($) => $.capability_policies.status_deprecated)
                                    }`}
                                  </Badge>
                                  <code className="font-mono text-micro text-muted-foreground">
                                    {version.content_sha256.slice(0, 19)}
                                  </code>
                                  <span className="text-micro text-muted-foreground">
                                    {version.source_format.toUpperCase()}
                                  </span>
                                </div>

                                {canManage ? (
                                  <div className="flex items-center gap-1.5">
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="xs"
                                      onClick={() =>
                                        loadSourceIntoEditor(
                                          version.raw_source,
                                          version.source_format,
                                        )
                                      }
                                    >
                                      <FileCode2 className="size-3.5" aria-hidden="true" />
                                      {t(($) => $.capability_policies.load_into_editor)}
                                    </Button>
                                    {version.status === "active" ? (
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        size="xs"
                                        className="text-muted-foreground hover:text-destructive"
                                        onClick={() => setDeprecatingVersion(version)}
                                      >
                                        <Archive className="size-3.5" aria-hidden="true" />
                                        {t(($) => $.capability_policies.deprecate_action)}
                                      </Button>
                                    ) : null}
                                  </div>
                                ) : null}
                              </div>

                              {customGrants.length > 0 ? (
                                <div className="mt-2 flex flex-wrap gap-1.5">
                                  {customGrants.flatMap((serverGrant) =>
                                    serverGrant.tools.map((toolGrant) => (
                                      <code
                                        key={`${serverGrant.server}:${toolGrant.name}`}
                                        className="rounded border border-primary/30 bg-primary/5 px-1.5 py-0.5 font-mono text-micro text-foreground"
                                      >
                                        {serverGrant.server}/{toolGrant.name}
                                        {toolGrant.max_calls
                                          ? ` ≤${toolGrant.max_calls}`
                                          : ""}
                                      </code>
                                    )),
                                  )}
                                </div>
                              ) : null}
                            </div>
                          );
                        })}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </SettingsCard>
          </SettingsSection>

          {canManage ? (
            <SettingsSection
              title={t(($) => $.capability_policies.editor_title)}
              description={t(($) => $.capability_policies.editor_description)}
              action={
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".yaml,.yml,.json,application/json,text/yaml"
                    className="sr-only"
                    onChange={(event) => {
                      void handleFileUpload(event.target.files?.[0]);
                      event.target.value = "";
                    }}
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <Upload className="size-4" aria-hidden="true" />
                    {t(($) => $.capability_policies.upload_file)}
                  </Button>
                  <select
                    aria-label={t(($) => $.capability_policies.format_label)}
                    className="h-8 rounded-md border border-input bg-background px-2.5 text-caption text-foreground"
                    value={sourceFormat}
                    onChange={(e) => {
                      setSourceFormat(e.target.value as "yaml" | "json");
                      setValidation(null);
                    }}
                  >
                    <option value="yaml">YAML</option>
                    <option value="json">JSON</option>
                  </select>
                </div>
              }
            >
              <SettingsCard className="space-y-4 p-4">
                <label className="block space-y-1.5">
                  <span className="text-label font-medium text-foreground">
                    {t(($) => $.capability_policies.source_label)}
                  </span>
                  <textarea
                    rows={16}
                    spellCheck={false}
                    className="w-full rounded-lg border border-input bg-background p-3 font-mono text-caption text-foreground focus-visible:border-ring focus-visible:outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
                    value={source}
                    onChange={(e) => {
                      setSource(e.target.value);
                      setValidation(null);
                    }}
                  />
                </label>

                {validation ? (
                  validation.valid ? (
                    <div
                      role="status"
                      className="space-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 text-caption"
                    >
                      <div className="flex items-center gap-2 font-medium text-emerald-700 dark:text-emerald-400">
                        <CheckCircle2 className="size-4" aria-hidden="true" />
                        {t(($) => $.capability_policies.validation_passed)}
                      </div>
                      <p className="font-mono text-micro text-muted-foreground">
                        {t(($) => $.capability_policies.validation_summary, {
                          policyId: validation.policy?.policy_id ?? "",
                          sha: validation.content_sha256.slice(0, 24),
                          builtinCount:
                            validation.policy?.allowed_builtin_tools?.length ?? 0,
                          customCount: (
                            validation.policy?.allowed_custom_tools ?? []
                          ).reduce((acc, s) => acc + s.tools.length, 0),
                        })}
                      </p>
                    </div>
                  ) : (
                    <div
                      role="alert"
                      className="space-y-1.5 rounded-lg border border-destructive/40 bg-destructive/5 p-3 text-caption text-destructive"
                    >
                      <div className="flex items-center gap-2 font-medium">
                        <AlertTriangle className="size-4" aria-hidden="true" />
                        {t(($) => $.capability_policies.validation_failed, {
                          count: validation.errors.length,
                        })}
                      </div>
                      <ul className="space-y-1 font-mono text-micro">
                        {validation.errors.map((err, idx) => (
                          <li key={`${err.path}:${err.line}:${err.column}:${idx}`}>
                            {`L${err.line}:C${err.column} ${err.path ? `[${err.path}] ` : ""}${err.message} (${err.code})`}
                          </li>
                        ))}
                      </ul>
                    </div>
                  )
                ) : null}

                <div className="flex flex-wrap items-center justify-end gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={
                      !source.trim() ||
                      validateMutation.isPending ||
                      publishMutation.isPending
                    }
                    aria-busy={validateMutation.isPending || undefined}
                    onClick={() => validateMutation.mutate()}
                  >
                    {validateMutation.isPending ? (
                      <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                    ) : null}
                    {t(($) => $.capability_policies.validate_action)}
                  </Button>
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    disabled={
                      !source.trim() ||
                      publishMutation.isPending ||
                      validateMutation.isPending
                    }
                    aria-busy={publishMutation.isPending || undefined}
                    onClick={() => publishMutation.mutate()}
                  >
                    {publishMutation.isPending ? (
                      <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                    ) : null}
                    {t(($) => $.capability_policies.publish_action)}
                  </Button>
                </div>
              </SettingsCard>
            </SettingsSection>
          ) : null}
        </div>
      ) : (
        <SettingsSection
          title={t(($) => $.capability_policies.audit_title)}
          description={t(($) => $.capability_policies.audit_description)}
          action={
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={auditQuery.isFetching}
              onClick={() => void auditQuery.refetch()}
            >
              <RefreshCw
                className={
                  auditQuery.isFetching ? "size-4 animate-spin" : "size-4"
                }
                aria-hidden="true"
              />
              {t(($) => $.capability_policies.audit_refresh)}
            </Button>
          }
        >
          <div className="mb-3 flex flex-wrap items-center gap-2">
            <select
              aria-label={t(($) => $.capability_policies.audit_filter_status)}
              className="h-8 rounded-md border border-input bg-background px-2.5 text-caption text-foreground"
              value={auditStatus}
              onChange={(e) => setAuditStatus(e.target.value)}
            >
              <option value="">
                {t(($) => $.capability_policies.audit_status_all)}
              </option>
              {AUDIT_STATUSES.map((status) => (
                <option key={status} value={status}>
                  {status}
                </option>
              ))}
            </select>
            <Input
              className="h-8 w-44"
              placeholder={t(($) => $.capability_policies.audit_filter_server)}
              aria-label={t(($) => $.capability_policies.audit_filter_server)}
              value={auditServerName}
              onChange={(e) => setAuditServerName(e.target.value)}
            />
            <Input
              className="h-8 w-44"
              placeholder={t(($) => $.capability_policies.audit_filter_tool)}
              aria-label={t(($) => $.capability_policies.audit_filter_tool)}
              value={auditToolName}
              onChange={(e) => setAuditToolName(e.target.value)}
            />
            <Button
              type="button"
              variant={auditServerName === "multica-builtin" ? "brand" : "outline"}
              size="xs"
              onClick={() =>
                setAuditServerName((prev) =>
                  prev === "multica-builtin" ? "" : "multica-builtin",
                )
              }
            >
              {"multica-builtin"}
            </Button>
          </div>

          <SettingsCard>
            {auditQuery.isLoading ? (
              <div className="flex items-center justify-center py-8 text-muted-foreground">
                <Loader2 className="size-4 animate-spin" aria-hidden="true" />
              </div>
            ) : auditItems.length === 0 ? (
              <div className="px-4 py-8 text-center text-caption text-muted-foreground">
                {t(($) => $.capability_policies.audit_empty)}
              </div>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-caption">
                  <thead className="border-b border-surface-border bg-muted/30 text-micro font-medium text-muted-foreground">
                    <tr>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_time)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_server)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_tool)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_status)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_policy)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_duration)}
                      </th>
                      <th className="px-3 py-2">
                        {t(($) => $.capability_policies.audit_col_details)}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-surface-border">
                    {auditItems.map((item) => (
                      <tr key={item.id} className="align-top hover:bg-muted/20">
                        <td className="whitespace-nowrap px-3 py-2 font-mono text-micro text-muted-foreground">
                          {item.created_at
                            ? new Date(item.created_at).toLocaleString()
                            : "—"}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2">
                          <Badge
                            variant={
                              item.server_name === "multica-builtin"
                                ? "secondary"
                                : "outline"
                            }
                          >
                            {item.server_name}
                          </Badge>
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 font-mono text-micro text-foreground">
                          {item.tool_name}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2">
                          <Badge variant={auditStatusBadgeVariant(item.status)}>
                            {item.status}
                          </Badge>
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 font-mono text-micro text-muted-foreground">
                          {item.policy_id || "—"}
                        </td>
                        <td className="whitespace-nowrap px-3 py-2 font-mono text-micro text-muted-foreground">
                          {`${item.duration_ms}ms`}
                        </td>
                        <td className="max-w-xs px-3 py-2">
                          {item.error_code ? (
                            <p className="font-mono text-micro text-destructive">
                              {item.error_code}
                            </p>
                          ) : null}
                          {item.arguments_preview ? (
                            <p className="truncate font-mono text-micro text-muted-foreground">
                              {item.arguments_preview}
                            </p>
                          ) : null}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </SettingsCard>
        </SettingsSection>
      )}

      <AlertDialog
        open={deprecatingVersion !== null}
        onOpenChange={(open) => {
          if (!open) setDeprecatingVersion(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.capability_policies.deprecate_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.capability_policies.deprecate_description, {
                policyId: deprecatingVersion?.policy_id ?? "",
                version: deprecatingVersion?.version_num ?? 0,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deprecateMutation.isPending}>
              {t(($) => $.mcp.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={deprecateMutation.isPending || !deprecatingVersion}
              onClick={(event) => {
                event.preventDefault();
                if (deprecatingVersion) {
                  deprecateMutation.mutate(deprecatingVersion.id);
                }
              }}
            >
              {deprecateMutation.isPending ? (
                <Loader2 className="size-4 animate-spin" aria-hidden="true" />
              ) : null}
              {t(($) => $.capability_policies.deprecate_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
