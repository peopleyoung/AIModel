"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ShieldCheck, Lock } from "lucide-react";
import { api } from "@multica/core/api";
import {
  agentCapabilityPolicyOptions,
  annotationKeys,
  capabilityPoliciesOptions,
  type CapabilityPolicyMode,
} from "@multica/core/annotations";
import { projectListOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";

export function AgentCapabilityPolicy({
  workspaceId,
  agentId,
  canEdit,
}: {
  workspaceId: string;
  agentId: string;
  canEdit: boolean;
}) {
  const client = useQueryClient();
  const policies = useQuery(capabilityPoliciesOptions(workspaceId));
  const current = useQuery(agentCapabilityPolicyOptions(workspaceId, agentId));
  const projects = useQuery(projectListOptions(workspaceId));

  const [mode, setMode] = useState<CapabilityPolicyMode>("standard");
  const [policyId, setPolicyId] = useState("");
  const [projectId, setProjectId] = useState("");
  const [savedNotice, setSavedNotice] = useState(false);

  useEffect(() => {
    if (!current.data) return;
    setMode(current.data.mode);
    setPolicyId(current.data.policy_id);
    setProjectId(current.data.project_id);
  }, [current.data]);

  const selectedTemplate = policies.data?.find((p) => p.policy_id === policyId) ?? current.data?.policy ?? null;

  const save = useMutation({
    mutationFn: () =>
      api.saveAgentCapabilityPolicy(agentId, {
        mode,
        policy_id: mode === "strict_allowlist" ? policyId : "",
        project_id: mode === "strict_allowlist" ? projectId : "",
      }),
    onSuccess: (updated) => {
      client.setQueryData(annotationKeys.agentPolicy(workspaceId, agentId), updated);
      setSavedNotice(true);
      setTimeout(() => setSavedNotice(false), 3000);
    },
  });

  return (
    <section className="space-y-3 rounded-lg border p-4" aria-label="Capability Policy">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <ShieldCheck className="size-4 text-primary" />
          <h3 className="text-body font-medium">能力边界策略（Capability Policy）</h3>
        </div>
        {mode === "strict_allowlist" && selectedTemplate && (
          <span className="inline-flex items-center gap-1 rounded-full bg-primary/10 px-2.5 py-0.5 text-caption font-medium text-primary">
            <Lock className="size-3" />
            严格白名单
          </span>
        )}
      </div>

      <p className="text-caption text-muted-foreground">
        启用严格白名单策略后，运行期会从 DeepSeek Harness 工具清单与服务端 API 双重锁死，智能体仅可执行策略声明的领域操作，禁止其他一切业务写入、Shell 与外部 MCP。
      </p>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block space-y-1 text-label">
          <span>策略模式</span>
          <select
            className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
            disabled={!canEdit || save.isPending}
            value={mode === "strict_allowlist" ? policyId || "data-annotation-v1" : "__standard__"}
            onChange={(e) => {
              const v = e.target.value;
              if (v === "__standard__") {
                setMode("standard");
                setPolicyId("");
                setProjectId("");
              } else {
                setMode("strict_allowlist");
                setPolicyId(v);
              }
            }}
          >
            <option value="__standard__">标准模式（常规工作区权限）</option>
            {(policies.data ?? []).map((p) => (
              <option key={p.policy_id} value={p.policy_id}>
                {p.title} ({p.policy_id})
              </option>
            ))}
          </select>
        </label>

        {mode === "strict_allowlist" && (
          <label className="block space-y-1 text-label">
            <span>项目作用域（可选）</span>
            <select
              className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
              disabled={!canEdit || save.isPending}
              value={projectId}
              onChange={(e) => setProjectId(e.target.value)}
            >
              <option value="">工作区全部项目</option>
              {(projects.data ?? []).map((proj) => (
                <option key={proj.id} value={proj.id}>
                  {proj.title}
                </option>
              ))}
            </select>
          </label>
        )}
      </div>

      {mode === "strict_allowlist" && selectedTemplate && (
        <div className="space-y-2 rounded-md bg-muted/40 p-3 text-caption">
          <p className="text-foreground">{selectedTemplate.description}</p>
          <div className="flex flex-wrap gap-1.5">
            {!selectedTemplate.sandbox.shell && <span className="rounded border px-2 py-0.5 text-destructive">禁用 Shell</span>}
            {!selectedTemplate.sandbox.write_files && <span className="rounded border px-2 py-0.5 text-destructive">禁用写文件</span>}
            {!selectedTemplate.sandbox.external_mcp && <span className="rounded border px-2 py-0.5 text-destructive">禁用外部 MCP</span>}
            {!selectedTemplate.sandbox.generic_multica_request && (
              <span className="rounded border px-2 py-0.5 text-destructive">禁用通用 multica_request</span>
            )}
            {selectedTemplate.state_guards.forbid_review_actions && (
              <span className="rounded border px-2 py-0.5 text-destructive">禁止代审与直接发布</span>
            )}
          </div>
          <div>
            <p className="mb-1 font-medium text-muted-foreground">允许的工具白名单（{selectedTemplate.allowed_tools.length}）：</p>
            <div className="flex flex-wrap gap-1">
              {selectedTemplate.allowed_tools.map((tool) => (
                <code key={tool} className="rounded bg-background px-1.5 py-0.5 font-mono text-[11px] border">
                  {tool}
                </code>
              ))}
            </div>
          </div>
        </div>
      )}

      {save.isError && (
        <p role="alert" className="text-caption text-destructive">
          {save.error instanceof Error ? save.error.message : "保存策略失败"}
        </p>
      )}
      {savedNotice && (
        <p role="status" className="text-caption text-emerald-600">
          能力策略已保存，新发起的运行将锁定该修订版本。
        </p>
      )}

      {canEdit && (
        <div className="flex justify-end">
          <Button
            type="button"
            size="sm"
            disabled={save.isPending || (mode === "strict_allowlist" && !policyId)}
            onClick={() => save.mutate()}
          >
            {save.isPending ? "保存中…" : "保存策略"}
          </Button>
        </div>
      )}
    </section>
  );
}
