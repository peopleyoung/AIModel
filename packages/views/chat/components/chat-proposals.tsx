"use client";

import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Archive, Check, Cpu, Film, GitMerge, Loader2, ScanSearch, Sparkles, Wand2, X } from "lucide-react";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  annotationTasksOptions,
  assetImportProposalsOptions,
} from "@multica/core/annotations";
import { assetKeys } from "@multica/core/assets";
import {
  dataProcessingJobsOptions,
  dataProcessingKeys,
  type DataProcessingJob,
} from "@multica/core/data-processing";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { useNavigation } from "../../navigation";
import { TrainingProposalCards } from "../../training";
import { trainingJobsOptions } from "@multica/core/api/training-queries";
import type { TrainingJob } from "@multica/core/api/training-schemas";

const JOB_TYPE_LABEL: Record<DataProcessingJob["job_type"], string> = {
  merge: "数据集合并",
  augment: "数据增强",
  extract_frames: "视频抽帧",
  clean: "数据清洗去重",
  model_preannotate: "模型推理预标注",
};

const JOB_STATUS_LABEL: Record<DataProcessingJob["status"], string> = {
  proposed: "待确认",
  queued: "排队中",
  running: "处理中",
  succeeded: "已完成",
  failed: "失败",
  cancelled: "已取消",
  dismissed: "已忽略",
};

function jobTypeIcon(type: DataProcessingJob["job_type"]) {
  switch (type) {
    case "merge":
      return <GitMerge className="size-3.5 text-primary" />;
    case "augment":
      return <Wand2 className="size-3.5 text-primary" />;
    case "extract_frames":
      return <Film className="size-3.5 text-primary" />;
    case "clean":
      return <Sparkles className="size-3.5 text-primary" />;
    case "model_preannotate":
      return <Cpu className="size-3.5 text-primary" />;
  }
}

function summarizeDataJob(job: DataProcessingJob): string {
  const parts: string[] = [];
  if (job.suggested_name) {
    parts.push(
      job.suggested_version_label
        ? `目标：${job.suggested_name} (${job.suggested_version_label})`
        : `目标：${job.suggested_name}`,
    );
  }
  const preview = job.preview_summary ?? {};
  const report = job.report ?? {};
  if (job.status === "succeeded") {
    if (typeof report.output_images === "number") parts.push(`产出 ${report.output_images} 张`);
    if (typeof report.preannotated_items === "number") {
      parts.push(`已预标注 ${report.preannotated_items} 张`);
    }
    if (typeof report.total_marks === "number") parts.push(`共 ${report.total_marks} 个预测框`);
    if (typeof report.removed_images === "number") parts.push(`剔除 ${report.removed_images} 张`);
  } else {
    if (typeof preview.output_images === "number") parts.push(`预计产出 ${preview.output_images} 张`);
    if (typeof preview.estimated_output_frames === "number") {
      parts.push(`预计抽帧 ${preview.estimated_output_frames} 张`);
    }
    if (typeof preview.selected_model === "string") parts.push(`模型：${preview.selected_model}`);
    if (typeof preview.recommended_removals === "number") {
      parts.push(`建议剔除 ${preview.recommended_removals} 张`);
    }
  }
  if (job.status === "running" || job.status === "queued") {
    const pct =
      job.progress_total > 0
        ? Math.min(100, Math.round((job.progress_current / job.progress_total) * 100))
        : 0;
    parts.push(
      job.progress_total > 0
        ? `进度 ${job.progress_current}/${job.progress_total} (${pct}%)`
        : JOB_STATUS_LABEL[job.status],
    );
    if (job.progress_stage) parts.push(job.progress_stage);
  }
  if (job.status === "failed" && job.error_message) {
    parts.push(`错误：${job.error_message}`);
  }
  return parts.join(" · ");
}

/**
 * Displays pending agent-generated ZIP dataset import proposals and proposed
 * built-in annotation tasks inside a chat session OR an issue detail view so a
 * human member can review and confirm them with one click.
 */
export function ChatProposals({
  workspaceId,
  sessionId = "",
  issueId = "",
  running = false,
  className,
}: {
  workspaceId: string;
  sessionId?: string;
  issueId?: string;
  running?: boolean;
  className?: string;
}) {
  const client = useQueryClient();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const hasScope = Boolean(workspaceId && (sessionId || issueId));

  const importProposals = useQuery({
    ...assetImportProposalsOptions(workspaceId, sessionId, "pending", issueId),
    enabled: hasScope,
    refetchInterval: running ? 2500 : false,
  });
  const taskFilters: Record<string, string> = { status: "proposed" };
  if (sessionId) taskFilters.chat_session_id = sessionId;
  if (issueId) taskFilters.issue_id = issueId;
  const proposedTasks = useQuery({
    ...annotationTasksOptions(workspaceId, taskFilters),
    enabled: hasScope,
    refetchInterval: running ? 2500 : false,
  });

  const jobFilters: Record<string, string> = {};
  if (sessionId) jobFilters.chat_session_id = sessionId;
  if (issueId) jobFilters.issue_id = issueId;
  const dataJobs = useQuery({
    ...dataProcessingJobsOptions(workspaceId, jobFilters),
    enabled: hasScope,
    refetchInterval: (query) => {
      const items = query.state.data ?? [];
      if (running || items.some((j) => j.status === "queued" || j.status === "running")) {
        return 2500;
      }
      return false;
    },
  });
  const trainingJobs = useQuery({
    ...trainingJobsOptions(workspaceId, {
      chat_session_id: sessionId || undefined,
      issue_id: issueId || undefined,
    }),
    enabled: hasScope,
  });

  const wasRunning = useRef(running);
  useEffect(() => {
    if (wasRunning.current && !running && hasScope) {
      void client.invalidateQueries({
        queryKey: annotationKeys.importProposals(workspaceId, sessionId, "pending", issueId),
      });
      void client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) });
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(workspaceId) });
    }
    wasRunning.current = running;
  }, [running, client, workspaceId, sessionId, issueId, hasScope]);

  const confirmImport = useMutation({
    mutationFn: (proposalId: string) => api.confirmAssetImportProposal(proposalId, { auto_publish: true }),
    onSuccess: async (res) => {
      await Promise.all([
        client.invalidateQueries({
          queryKey: annotationKeys.importProposals(workspaceId, sessionId, "pending", issueId),
        }),
        client.invalidateQueries({ queryKey: assetKeys.all(workspaceId) }),
      ]);
      nav.push(paths.assetDetail(res.asset_id, res.version_id));
    },
  });

  const dismissImport = useMutation({
    mutationFn: (proposalId: string) => api.dismissAssetImportProposal(proposalId),
    onSuccess: () =>
      client.invalidateQueries({
        queryKey: annotationKeys.importProposals(workspaceId, sessionId, "pending", issueId),
      }),
  });

  const confirmTask = useMutation({
    mutationFn: (taskId: string) => api.confirmAnnotationTask(taskId),
    onSuccess: async (task) => {
      await client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) });
      nav.push(paths.annotationDetail(task.id));
    },
  });

  const cancelTask = useMutation({
    mutationFn: (taskId: string) => api.cancelAnnotationTask(taskId),
    onSuccess: () => client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) }),
  });

  const confirmDataJob = useMutation({
    mutationFn: (jobId: string) => api.confirmDataProcessingJob(workspaceId, jobId),
    onSuccess: () => client.invalidateQueries({ queryKey: dataProcessingKeys.all(workspaceId) }),
  });

  const dismissDataJob = useMutation({
    mutationFn: (jobId: string) => api.dismissDataProcessingJob(workspaceId, jobId),
    onSuccess: () => client.invalidateQueries({ queryKey: dataProcessingKeys.all(workspaceId) }),
  });

  const cancelDataJob = useMutation({
    mutationFn: (jobId: string) => api.cancelDataProcessingJob(workspaceId, jobId),
    onSuccess: () => client.invalidateQueries({ queryKey: dataProcessingKeys.all(workspaceId) }),
  });

  const pendingImports = importProposals.data ?? [];
  const pendingTasks = proposedTasks.data ?? [];
  const visibleDataJobs = (dataJobs.data ?? []).filter(
    (j) => j.status !== "dismissed" && j.status !== "cancelled",
  );
  const visibleTrainingJobs: TrainingJob[] = (trainingJobs.data?.items ?? []).filter(
    (job) => job.status === "proposed" || !!job.pending_cancel_proposal,
  );
  if (!hasScope) {
    return null;
  }
  if (!pendingImports.length && !pendingTasks.length && !visibleDataJobs.length && !visibleTrainingJobs.length) {
    return null;
  }

  return (
    <section
      className={className ?? "space-y-2 border-t bg-muted/30 px-3 py-2.5"}
      aria-label="待确认提案"
    >
      {pendingImports.map((p) => (
        <div key={p.id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-background p-2.5 text-caption">
          <div className="min-w-0 space-y-0.5">
            <div className="flex items-center gap-1.5 font-medium text-foreground">
              <Archive className="size-3.5 text-primary" />
              <span>ZIP 数据集入库提案：{p.suggested_name} ({p.suggested_version_label})</span>
            </div>
            <p className="text-muted-foreground">
              来源：{p.preview_summary.filename ?? p.attachment_id} · 共 {p.preview_summary.image_count ?? "?"} 张已验证图片
            </p>
          </div>
          <div className="flex items-center gap-1.5">
            <Button
              size="sm"
              disabled={confirmImport.isPending || dismissImport.isPending}
              onClick={() => confirmImport.mutate(p.id)}
            >
              <Check className="mr-1 size-3.5" />
              {confirmImport.isPending ? "导入中…" : "确认解包入库"}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={confirmImport.isPending || dismissImport.isPending}
              onClick={() => dismissImport.mutate(p.id)}
            >
              <X className="size-3.5" />
            </Button>
          </div>
        </div>
      ))}

      {pendingTasks.map((task) => (
        <div key={task.id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-background p-2.5 text-caption">
          <div className="min-w-0 space-y-0.5">
            <div className="flex items-center gap-1.5 font-medium text-foreground">
              <ScanSearch className="size-3.5 text-primary" />
              <span>内置标注任务提案：{task.title}</span>
            </div>
            <p className="text-muted-foreground">
              {task.total_items} 张图片 · 标签：{task.spec.labels.map((l) => l.name).join(" / ")} · 形态：{task.spec.geometry_types.join(", ")}
            </p>
          </div>
          <div className="flex items-center gap-1.5">
            <Button
              size="sm"
              disabled={confirmTask.isPending || cancelTask.isPending}
              onClick={() => confirmTask.mutate(task.id)}
            >
              <Check className="mr-1 size-3.5" />
              {confirmTask.isPending ? "确认中…" : "确认并进入标注台"}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={confirmTask.isPending || cancelTask.isPending}
              onClick={() => cancelTask.mutate(task.id)}
            >
              <X className="size-3.5" />
            </Button>
          </div>
        </div>
      ))}

      {visibleDataJobs.map((job) => {
        const pct =
          job.progress_total > 0
            ? Math.min(100, Math.round((job.progress_current / job.progress_total) * 100))
            : 0;
        const summary = summarizeDataJob(job);
        const busy = confirmDataJob.isPending || dismissDataJob.isPending || cancelDataJob.isPending;
        return (
          <div key={job.id} className="space-y-1.5 rounded-md border bg-background p-2.5 text-caption">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0 space-y-0.5">
                <div className="flex items-center gap-1.5 font-medium text-foreground">
                  {job.status === "running" || job.status === "queued" ? (
                    <Loader2 className="size-3.5 animate-spin text-primary" />
                  ) : (
                    jobTypeIcon(job.job_type)
                  )}
                  <span>
                    {JOB_TYPE_LABEL[job.job_type]}：{job.title || job.suggested_name}
                  </span>
                  <span className="rounded border px-1.5 py-0.5 text-[11px] font-normal text-muted-foreground">
                    {JOB_STATUS_LABEL[job.status]}
                  </span>
                </div>
                {summary && <p className="text-muted-foreground">{summary}</p>}
              </div>
              <div className="flex items-center gap-1.5">
                {job.status === "proposed" && (
                  <>
                    <Button
                      size="sm"
                      disabled={busy}
                      onClick={() => confirmDataJob.mutate(job.id)}
                    >
                      <Check className="mr-1 size-3.5" />
                      {confirmDataJob.isPending ? "提交中…" : "确认执行"}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => dismissDataJob.mutate(job.id)}
                    >
                      <X className="size-3.5" />
                    </Button>
                  </>
                )}
                {(job.status === "queued" || job.status === "running") && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => cancelDataJob.mutate(job.id)}
                  >
                    取消任务
                  </Button>
                )}
                {job.status === "succeeded" && job.result_asset_id && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => nav.push(paths.assetDetail(job.result_asset_id!, job.result_version_id))}
                  >
                    查看产出资产
                  </Button>
                )}
                {job.status === "succeeded" && job.target_annotation_task_id && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => nav.push(paths.annotationDetail(job.target_annotation_task_id!))}
                  >
                    进入标注台审阅
                  </Button>
                )}
              </div>
            </div>
            {(job.status === "queued" || job.status === "running") && (
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                <div
                  className="h-full bg-primary transition-all"
                  style={{ width: `${job.progress_total > 0 ? pct : 15}%` }}
                />
              </div>
            )}
          </div>
        );
      })}

      <TrainingProposalCards workspaceId={workspaceId} jobs={visibleTrainingJobs} />

      {(confirmImport.error || confirmTask.error || confirmDataJob.error || cancelDataJob.error) && (
        <p role="alert" className="text-caption text-destructive">
          {(confirmImport.error ?? confirmTask.error ?? confirmDataJob.error ?? cancelDataJob.error)?.message}
        </p>
      )}
    </section>
  );
}
