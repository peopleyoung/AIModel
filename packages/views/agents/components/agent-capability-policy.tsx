"use client";

import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Lock, ShieldCheck } from "lucide-react";
import { api } from "@multica/core/api";
import {
  agentCapabilityPolicyOptions,
  annotationKeys,
  workspaceCapabilityPoliciesOptions,
  type CapabilityPolicyMode,
  type CapabilityPolicyTemplate,
  type CapabilityToolGrant,
  type WorkspaceCapabilityPolicyVersion,
} from "@multica/core/annotations";
import { projectListOptions } from "@multica/core/projects/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function AgentCapabilityPolicy({
  workspaceId,
  agentId,
  canEdit,
}: {
  workspaceId: string;
  agentId: string;
  canEdit: boolean;
}) {
  const { t } = useT("settings");
  const client = useQueryClient();
  const catalog = useQuery(workspaceCapabilityPoliciesOptions(workspaceId));
  const current = useQuery(agentCapabilityPolicyOptions(workspaceId, agentId));
  const projects = useQuery(projectListOptions(workspaceId));

  const [mode, setMode] = useState<CapabilityPolicyMode>("standard");
  const [policyId, setPolicyId] = useState("");
  const [policyVersionId, setPolicyVersionId] = useState("");
  const [projectId, setProjectId] = useState("");
  const [savedNotice, setSavedNotice] = useState(false);

  useEffect(() => {
    if (!current.data) return;
    setMode(current.data.mode);
    setPolicyId(current.data.policy_id);
    setPolicyVersionId(current.data.policy_version_id ?? "");
    setProjectId(current.data.project_id);
  }, [current.data]);

  const builtins = useMemo(() => catalog.data?.builtins ?? [], [catalog.data]);
  const customVersions = useMemo(() => {
    const out: WorkspaceCapabilityPolicyVersion[] = [];
    for (const group of catalog.data?.custom_policies ?? []) {
      for (const v of group.versions) {
        if (v.status === "active" || v.id === policyVersionId) {
          out.push(v);
        }
      }
    }
    return out;
  }, [catalog.data, policyVersionId]);

  const selectedVersion = useMemo(
    () =>
      policyVersionId
        ? customVersions.find((v) => v.id === policyVersionId) ?? null
        : null,
    [customVersions, policyVersionId],
  );

  const selectedTemplate: CapabilityPolicyTemplate | null = useMemo(() => {
    if (selectedVersion) return selectedVersion.compiled_policy;
    if (policyId) {
      return (
        builtins.find((p) => p.policy_id === policyId) ??
        current.data?.policy ??
        null
      );
    }
    return current.data?.policy ?? null;
  }, [builtins, current.data?.policy, policyId, selectedVersion]);

  const selectValue =
    mode !== "strict_allowlist"
      ? "__standard__"
      : policyVersionId
        ? `version:${policyVersionId}`
        : `builtin:${policyId || builtins[0]?.policy_id || "data-annotation-v1"}`;

  const save = useMutation({
    mutationFn: () =>
      api.saveAgentCapabilityPolicy(agentId, {
        mode,
        policy_id: mode === "strict_allowlist" ? policyId : "",
        policy_version_id: mode === "strict_allowlist" ? policyVersionId : "",
        project_id: mode === "strict_allowlist" ? projectId : "",
      }),
    onSuccess: (updated) => {
      client.setQueryData(
        annotationKeys.agentPolicy(workspaceId, agentId),
        updated,
      );
      setSavedNotice(true);
      setTimeout(() => setSavedNotice(false), 3000);
    },
  });

  const builtinGrants: CapabilityToolGrant[] =
    selectedTemplate?.allowed_builtin_tools &&
    selectedTemplate.allowed_builtin_tools.length > 0
      ? selectedTemplate.allowed_builtin_tools
      : (selectedTemplate?.allowed_tools ?? []).map((name) => ({ name }));
  const customGrants = selectedTemplate?.allowed_custom_tools ?? [];

  return (
    <section
      className="space-y-3 rounded-lg border border-surface-border p-4"
      aria-label={t(($) => $.capability_policies.agent_title)}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <ShieldCheck className="size-4 text-primary" aria-hidden="true" />
          <h3 className="text-body font-medium">
            {t(($) => $.capability_policies.agent_title)}
          </h3>
        </div>
        {mode === "strict_allowlist" && selectedTemplate ? (
          <span className="inline-flex items-center gap-1 rounded-full bg-primary/10 px-2.5 py-0.5 text-caption font-medium text-primary">
            <Lock className="size-3" aria-hidden="true" />
            {t(($) => $.capability_policies.strict_badge)}
          </span>
        ) : null}
      </div>

      <p className="text-caption text-muted-foreground">
        {t(($) => $.capability_policies.agent_description)}
      </p>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block space-y-1 text-label">
          <span>{t(($) => $.capability_policies.agent_mode_label)}</span>
          <select
            className="w-full rounded-md border border-input bg-background px-2.5 py-1.5 text-body text-foreground"
            disabled={!canEdit || save.isPending}
            value={selectValue}
            onChange={(e) => {
              const v = e.target.value;
              if (v === "__standard__") {
                setMode("standard");
                setPolicyId("");
                setPolicyVersionId("");
                setProjectId("");
              } else if (v.startsWith("version:")) {
                const vid = v.slice("version:".length);
                const found = customVersions.find((item) => item.id === vid);
                setMode("strict_allowlist");
                setPolicyVersionId(vid);
                setPolicyId(found?.policy_id ?? "");
              } else if (v.startsWith("builtin:")) {
                setMode("strict_allowlist");
                setPolicyVersionId("");
                setPolicyId(v.slice("builtin:".length));
              }
            }}
          >
            <option value="__standard__">
              {t(($) => $.capability_policies.agent_mode_standard)}
            </option>
            {builtins.length > 0 ? (
              <optgroup
                label={t(($) => $.capability_policies.agent_group_builtins)}
              >
                {builtins.map((p) => (
                  <option key={p.policy_id} value={`builtin:${p.policy_id}`}>
                    {p.title || p.policy_id} ({p.policy_id})
                  </option>
                ))}
              </optgroup>
            ) : null}
            {customVersions.length > 0 ? (
              <optgroup
                label={t(($) => $.capability_policies.agent_group_custom)}
              >
                {customVersions.map((v) => {
                  const statusSuffix =
                    v.status === "deprecated"
                      ? ` · ${t(($) => $.capability_policies.status_deprecated)}`
                      : "";
                  const label = `${v.title || v.policy_id} (${v.policy_id} · v${v.version_num}${statusSuffix})`;
                  return (
                    <option key={v.id} value={`version:${v.id}`}>
                      {label}
                    </option>
                  );
                })}
              </optgroup>
            ) : null}
          </select>
        </label>

        {mode === "strict_allowlist" ? (
          <label className="block space-y-1 text-label">
            <span>{t(($) => $.capability_policies.agent_project_scope)}</span>
            <select
              className="w-full rounded-md border border-input bg-background px-2.5 py-1.5 text-body text-foreground"
              disabled={!canEdit || save.isPending}
              value={projectId}
              onChange={(e) => setProjectId(e.target.value)}
            >
              <option value="">
                {t(($) => $.capability_policies.agent_project_all)}
              </option>
              {(projects.data ?? []).map((proj) => (
                <option key={proj.id} value={proj.id}>
                  {proj.title}
                </option>
              ))}
            </select>
          </label>
        ) : null}
      </div>

      {mode === "strict_allowlist" && selectedTemplate ? (
        <div className="space-y-2.5 rounded-md bg-muted/40 p-3 text-caption">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-foreground">{selectedTemplate.description}</p>
            <div className="flex flex-wrap items-center gap-1.5">
              {selectedVersion ? (
                <Badge
                  variant={
                    selectedVersion.status === "active"
                      ? "secondary"
                      : "destructive"
                  }
                >
                  {`v${selectedVersion.version_num} · ${
                    selectedVersion.status === "active"
                      ? t(($) => $.capability_policies.status_active)
                      : t(($) => $.capability_policies.status_deprecated)
                  }`}
                </Badge>
              ) : (
                <Badge variant="secondary">
                  {t(($) => $.capability_policies.builtin_badge)}
                </Badge>
              )}
              {(selectedVersion?.content_sha256 ||
                selectedTemplate.content_sha256) ? (
                <code className="font-mono text-micro text-muted-foreground">
                  {(
                    selectedVersion?.content_sha256 ||
                    selectedTemplate.content_sha256 ||
                    ""
                  ).slice(0, 19)}
                </code>
              ) : null}
            </div>
          </div>

          <div className="flex flex-wrap gap-1.5">
            {!selectedTemplate.sandbox.shell ? (
              <span className="rounded border border-destructive/30 px-2 py-0.5 text-destructive">
                {t(($) => $.capability_policies.guard_no_shell)}
              </span>
            ) : null}
            {!selectedTemplate.sandbox.write_files ? (
              <span className="rounded border border-destructive/30 px-2 py-0.5 text-destructive">
                {t(($) => $.capability_policies.guard_no_write_files)}
              </span>
            ) : null}
            {!selectedTemplate.sandbox.external_mcp ? (
              <span className="rounded border border-destructive/30 px-2 py-0.5 text-destructive">
                {t(($) => $.capability_policies.guard_no_external_mcp)}
              </span>
            ) : null}
            {!selectedTemplate.sandbox.generic_multica_request ? (
              <span className="rounded border border-destructive/30 px-2 py-0.5 text-destructive">
                {t(($) => $.capability_policies.guard_no_generic_request)}
              </span>
            ) : null}
            {selectedTemplate.state_guards.forbid_review_actions ? (
              <span className="rounded border border-destructive/30 px-2 py-0.5 text-destructive">
                {t(($) => $.capability_policies.guard_no_review)}
              </span>
            ) : null}
          </div>

          {builtinGrants.length > 0 ? (
            <div>
              <p className="mb-1 font-medium text-muted-foreground">
                {t(($) => $.capability_policies.agent_builtin_tools, {
                  count: builtinGrants.length,
                })}
              </p>
              <div className="flex flex-wrap gap-1">
                {builtinGrants.map((grant) => (
                  <code
                    key={grant.name}
                    className="rounded border border-surface-border bg-background px-1.5 py-0.5 font-mono text-micro"
                  >
                    {grant.name}
                    {grant.max_calls ? ` ≤${grant.max_calls}` : ""}
                  </code>
                ))}
              </div>
            </div>
          ) : null}

          {customGrants.length > 0 ? (
            <div>
              <p className="mb-1 font-medium text-muted-foreground">
                {t(($) => $.capability_policies.agent_custom_tools, {
                  count: customGrants.reduce(
                    (acc, s) => acc + s.tools.length,
                    0,
                  ),
                })}
              </p>
              <div className="flex flex-wrap gap-1">
                {customGrants.flatMap((serverGrant) =>
                  serverGrant.tools.map((toolGrant) => (
                    <code
                      key={`${serverGrant.server}:${toolGrant.name}`}
                      className="rounded border border-primary/30 bg-primary/5 px-1.5 py-0.5 font-mono text-micro"
                    >
                      {serverGrant.server}/{toolGrant.name}
                      {toolGrant.max_calls ? ` ≤${toolGrant.max_calls}` : ""}
                    </code>
                  )),
                )}
              </div>
            </div>
          ) : null}
        </div>
      ) : null}

      {save.isError ? (
        <p role="alert" className="text-caption text-destructive">
          {save.error instanceof Error
            ? save.error.message
            : t(($) => $.capability_policies.agent_save_failed)}
        </p>
      ) : null}
      {savedNotice ? (
        <p role="status" className="text-caption text-emerald-600">
          {t(($) => $.capability_policies.agent_saved_notice)}
        </p>
      ) : null}

      {canEdit ? (
        <div className="flex justify-end">
          <Button
            type="button"
            size="sm"
            disabled={
              save.isPending ||
              (mode === "strict_allowlist" && !policyId && !policyVersionId)
            }
            aria-busy={save.isPending || undefined}
            onClick={() => save.mutate()}
          >
            {save.isPending
              ? t(($) => $.capability_policies.agent_saving)
              : t(($) => $.capability_policies.agent_save)}
          </Button>
        </div>
      ) : null}
    </section>
  );
}
