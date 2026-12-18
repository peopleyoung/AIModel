"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Cpu, Loader2, Sparkles } from "lucide-react";
import { api } from "@multica/core/api";
import { annotationKeys, safeRandomUUID } from "@multica/core/annotations";
import {
  dataProcessingJobOptions,
  dataProcessingKeys,
  matchingModelsOptions,
  type EvaluatedModelMatch,
} from "@multica/core/data-processing";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";

const MATCH_KIND_LABEL: Record<string, string> = {
  exact: "标签完全一致",
  superset: "标签完全覆盖（超集）",
  partial: "部分匹配",
  none: "标签不匹配",
};

function formatMetric(match: EvaluatedModelMatch): string {
  if (!match.has_metric || !match.metric_key) return "无评估指标（按发布时间优先）";
  const src = match.metric_source === "evaluation" ? "评估记录" : "元数据";
  return `${src} ${match.metric_key}=${match.metric_score.toFixed(4)}`;
}

export function ModelPreannotateDialog({
  workspaceId,
  taskId,
  taskTitle,
}: {
  workspaceId: string;
  taskId: string;
  taskTitle: string;
}) {
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [selectionMode, setSelectionMode] = useState<"auto_best" | "explicit">("auto_best");
  const [allowSuperset, setAllowSuperset] = useState(true);
  const [selectedModelKey, setSelectedModelKey] = useState("");
  const [confidence, setConfidence] = useState(0.25);
  const [iou, setIou] = useState(0.45);
  const [scope, setScope] = useState<"unannotated" | "all_unapproved">("unannotated");
  const [activeJobId, setActiveJobId] = useState("");

  const modelsQuery = useQuery({
    ...matchingModelsOptions(workspaceId, taskId, allowSuperset),
    enabled: open && Boolean(workspaceId && taskId),
  });

  const activeJobQuery = useQuery({
    ...dataProcessingJobOptions(workspaceId, activeJobId),
    enabled: Boolean(open && activeJobId),
    refetchInterval: (q) => {
      const st = q.state.data?.status;
      if (!st || st === "queued" || st === "running") return 2000;
      return false;
    },
  });

  const activeJob = activeJobQuery.data;
  const activeJobRunning = activeJob?.status === "queued" || activeJob?.status === "running";

  useEffect(() => {
    if (activeJob?.status === "succeeded") {
      void client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) });
    }
  }, [activeJob?.status, client, workspaceId]);

  const candidates = modelsQuery.data?.candidates ?? [];
  const recommended = modelsQuery.data?.selected ?? null;

  useEffect(() => {
    if (!selectedModelKey && recommended) {
      setSelectedModelKey(`${recommended.candidate.asset_id}:${recommended.candidate.version_id}`);
    }
  }, [recommended, selectedModelKey]);

  const startMutation = useMutation({
    mutationFn: async () => {
      const [explicitAssetId, explicitVersionId] = selectedModelKey.split(":");
      const params: Record<string, unknown> = {
        selection_mode: selectionMode,
        allow_superset: allowSuperset,
        confidence_threshold: confidence,
        iou_threshold: iou,
        scope,
      };
      if (selectionMode === "explicit" && explicitAssetId && explicitVersionId) {
        params.model_asset_id = explicitAssetId;
        params.model_version_id = explicitVersionId;
      }
      return api.createDataProcessingJob(workspaceId, {
        job_type: "model_preannotate",
        title: `模型预标注 · ${taskTitle}`,
        target_annotation_task_id: taskId,
        source_refs: {},
        params,
        operation_id: `preannotate_${taskId}_${safeRandomUUID().slice(0, 8)}`,
        auto_queue: true,
      });
    },
    onSuccess: (job) => {
      setActiveJobId(job.id);
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(workspaceId) });
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => api.cancelDataProcessingJob(workspaceId, activeJobId),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: dataProcessingKeys.job(workspaceId, activeJobId) });
    },
  });

  const canStart =
    !startMutation.isPending &&
    !activeJobRunning &&
    (selectionMode === "auto_best" ? Boolean(recommended) : Boolean(selectedModelKey));

  const pct =
    activeJob && activeJob.progress_total > 0
      ? Math.min(100, Math.round((activeJob.progress_current / activeJob.progress_total) * 100))
      : 0;

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Cpu className="mr-1.5 size-3.5" />
        模型预标注
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>使用平台模型推理预标注</DialogTitle>
          <DialogDescription>
            推理结果仅写入 AI 预标注草稿（ai_draft），绝不覆盖已人工标注或已审核通过的条目。
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 text-body">
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              size="sm"
              variant={selectionMode === "auto_best" ? "default" : "outline"}
              onClick={() => setSelectionMode("auto_best")}
            >
              <Sparkles className="mr-1 size-3.5" />
              自动选优（推荐）
            </Button>
            <Button
              type="button"
              size="sm"
              variant={selectionMode === "explicit" ? "default" : "outline"}
              onClick={() => setSelectionMode("explicit")}
            >
              指定模型版本
            </Button>
            <label className="ml-auto flex items-center gap-1.5 text-caption text-muted-foreground">
              <input
                type="checkbox"
                checked={allowSuperset}
                onChange={(e) => setAllowSuperset(e.target.checked)}
              />
              允许标签超集模型
            </label>
          </div>

          {modelsQuery.isPending ? (
            <p className="text-caption text-muted-foreground">正在检索与当前标签匹配的平台模型…</p>
          ) : modelsQuery.isError ? (
            <p role="alert" className="text-caption text-destructive">
              检索候选模型失败：{modelsQuery.error.message}
            </p>
          ) : selectionMode === "auto_best" ? (
            recommended ? (
              <div className="space-y-1 rounded-md border bg-muted/30 p-3 text-caption">
                <div className="flex flex-wrap items-center justify-between gap-2 font-medium text-foreground">
                  <span>
                    {recommended.candidate.asset_name} ({recommended.candidate.version_label})
                  </span>
                  <span className="rounded border bg-background px-1.5 py-0.5 text-[11px]">
                    {MATCH_KIND_LABEL[recommended.label_match_kind] ?? recommended.label_match_kind}
                  </span>
                </div>
                <p className="text-muted-foreground">
                  {formatMetric(recommended)} · 框架：{recommended.candidate.framework || "ONNX"} · 权重：
                  {recommended.candidate.weights_relative_path || "已就绪"}
                </p>
                {recommended.ignored_classes.length > 0 && (
                  <p className="text-muted-foreground">
                    将自动忽略模型多余类别：{recommended.ignored_classes.join("、")}
                  </p>
                )}
              </div>
            ) : (
              <div className="rounded-md border border-dashed p-3 text-caption text-muted-foreground">
                未找到与当前标注规范标签完全匹配的已发布且含权重模型（已筛除{" "}
                {modelsQuery.data?.rejected_count ?? 0} 个不兼容版本）。可切换「指定模型版本」查看详情。
              </div>
            )
          ) : (
            <div className="max-h-56 space-y-1.5 overflow-y-auto rounded-md border p-2">
              {candidates.length === 0 ? (
                <p className="p-2 text-caption text-muted-foreground">当前工作空间暂无已发布的模型版本。</p>
              ) : (
                candidates.map((m) => {
                  const key = `${m.candidate.asset_id}:${m.candidate.version_id}`;
                  const checked = selectedModelKey === key;
                  return (
                    <label
                      key={key}
                      className={`flex cursor-pointer items-start gap-2 rounded-md border p-2 text-caption ${
                        checked ? "border-primary bg-accent/40" : "border-transparent hover:bg-accent/20"
                      } ${!m.candidate.has_weights ? "opacity-60" : ""}`}
                    >
                      <input
                        type="radio"
                        name="explicit-model"
                        className="mt-0.5"
                        disabled={!m.candidate.has_weights}
                        checked={checked}
                        onChange={() => setSelectedModelKey(key)}
                      />
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5 font-medium text-foreground">
                          <span className="truncate">
                            {m.candidate.asset_name} ({m.candidate.version_label})
                          </span>
                          <span className="rounded border px-1 py-0.5 text-[11px] font-normal">
                            {MATCH_KIND_LABEL[m.label_match_kind] ?? m.label_match_kind}
                          </span>
                        </div>
                        <p className="text-muted-foreground">
                          {formatMetric(m)} · 类别：{m.candidate.classes.join(", ") || "未声明"}
                        </p>
                        {m.reject_reason && (
                          <p className="text-amber-600 dark:text-amber-400">说明：{m.reject_reason}</p>
                        )}
                      </div>
                    </label>
                  );
                })
              )}
            </div>
          )}

          <div className="grid gap-3 sm:grid-cols-3">
            <label className="space-y-1 text-caption">
              <span>置信度阈值：{confidence.toFixed(2)}</span>
              <input
                type="range"
                min={0.05}
                max={0.95}
                step={0.05}
                value={confidence}
                onChange={(e) => setConfidence(Number(e.target.value))}
                className="w-full"
              />
            </label>
            <label className="space-y-1 text-caption">
              <span>NMS IoU：{iou.toFixed(2)}</span>
              <input
                type="range"
                min={0.1}
                max={0.9}
                step={0.05}
                value={iou}
                onChange={(e) => setIou(Number(e.target.value))}
                className="w-full"
              />
            </label>
            <label className="space-y-1 text-caption">
              <span>预标注范围</span>
              <select
                value={scope}
                onChange={(e) => setScope(e.target.value as "unannotated" | "all_unapproved")}
                className="w-full rounded-md border bg-background px-2 py-1 text-caption"
              >
                <option value="unannotated">仅未标注图片</option>
                <option value="all_unapproved">所有未通过审核的图片（仅覆盖草稿）</option>
              </select>
            </label>
          </div>

          {activeJob && (
            <div className="space-y-1.5 rounded-md border bg-muted/30 p-3 text-caption">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 font-medium">
                  {activeJobRunning && <Loader2 className="size-3.5 animate-spin text-primary" />}
                  任务状态：{activeJob.status}
                  {activeJob.progress_stage ? ` · ${activeJob.progress_stage}` : ""}
                </span>
                {activeJob.progress_total > 0 && (
                  <span className="tabular-nums text-muted-foreground">
                    {activeJob.progress_current} / {activeJob.progress_total} ({pct}%)
                  </span>
                )}
              </div>
              {activeJobRunning && (
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className="h-full bg-primary transition-all"
                    style={{ width: `${activeJob.progress_total > 0 ? pct : 15}%` }}
                  />
                </div>
              )}
              {activeJob.status === "succeeded" && (
                <p className="text-emerald-600 dark:text-emerald-400">
                  预标注完成！已为 {String(activeJob.report.preannotated_items ?? 0)} 张图片写入{" "}
                  {String(activeJob.report.total_marks ?? 0)} 个 AI 预标注草稿。关闭弹窗即可在画布中直接编辑或采纳。
                </p>
              )}
              {activeJob.status === "failed" && (
                <p role="alert" className="text-destructive">
                  推理失败：{activeJob.error_message || "未知错误"}
                </p>
              )}
            </div>
          )}

          {startMutation.isError && (
            <p role="alert" className="text-caption text-destructive">
              {startMutation.error.message}
            </p>
          )}
        </div>

        <DialogFooter>
          {activeJobRunning && (
            <Button
              type="button"
              variant="outline"
              disabled={cancelMutation.isPending}
              onClick={() => cancelMutation.mutate()}
            >
              取消推理
            </Button>
          )}
          <Button type="button" disabled={!canStart} onClick={() => startMutation.mutate()}>
            {startMutation.isPending ? "正在启动…" : activeJobRunning ? "推理运行中…" : "开始推理预标注"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
