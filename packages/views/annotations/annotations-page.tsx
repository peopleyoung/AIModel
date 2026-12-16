"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ScanSearch, X } from "lucide-react";
import { api } from "@multica/core/api";
import { annotationKeys, annotationTasksOptions, type AnnotationTask } from "@multica/core/annotations";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { CollectionPageHeader } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";

type FilterTab = "all" | "mine_annotate" | "mine_review" | "proposed" | "approved";

const STATUS_LABELS: Record<AnnotationTask["status"], string> = {
  proposed: "待确认提案",
  draft: "待开始",
  in_progress: "标注中",
  awaiting_review: "待审核",
  returned: "退回修改",
  approved: "已审核通过",
  published: "已封版发布",
  cancelled: "已取消",
};

export function AnnotationsPage() {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id) ?? "";
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();

  const [tab, setTab] = useState<FilterTab>("all");
  const members = useQuery(memberListOptions(wsId));
  const tasks = useQuery(annotationTasksOptions(wsId));

  const confirmTask = useMutation({
    mutationFn: (taskId: string) => api.confirmAnnotationTask(taskId),
    onSuccess: async (task) => {
      await client.invalidateQueries({ queryKey: annotationKeys.all(wsId) });
      nav.push(paths.annotationDetail(task.id));
    },
  });

  const cancelTask = useMutation({
    mutationFn: (taskId: string) => api.cancelAnnotationTask(taskId),
    onSuccess: () => client.invalidateQueries({ queryKey: annotationKeys.all(wsId) }),
  });

  const memberName = (id: string) => members.data?.find((m) => m.user_id === id)?.name || id.slice(0, 8);

  const filtered = (tasks.data ?? []).filter((t) => {
    if (tab === "mine_annotate") return t.annotator_id === userId && ["draft", "in_progress", "returned"].includes(t.status);
    if (tab === "mine_review") return t.reviewer_id === userId && t.status === "awaiting_review";
    if (tab === "proposed") return t.status === "proposed";
    if (tab === "approved") return t.status === "approved" || t.status === "published";
    return true;
  });

  const tabs: { key: FilterTab; label: string }[] = [
    { key: "all", label: "全部任务" },
    { key: "mine_annotate", label: "待我标注" },
    { key: "mine_review", label: "待我审核" },
    { key: "proposed", label: "待确认提案" },
    { key: "approved", label: "已通过 / 已封版" },
  ];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader icon={ScanSearch} title="内置标注中心" />
      <div className="flex-1 space-y-5 overflow-auto p-4 md:p-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="标注任务筛选">
            {tabs.map((item) => (
              <Button
                key={item.key}
                type="button"
                size="sm"
                variant={tab === item.key ? "default" : "outline"}
                onClick={() => setTab(item.key)}
              >
                {item.label}
              </Button>
            ))}
          </div>
          <AppLink
            href={paths.assets()}
            className="inline-flex items-center rounded-md border px-3 py-1.5 text-body hover:bg-accent"
          >
            前往资产管理创建任务
          </AppLink>
        </div>

        {tasks.isPending && <p role="status" className="text-body text-muted-foreground">正在加载标注任务…</p>}
        {tasks.isError && (
          <p role="alert" className="text-body text-destructive">
            加载失败：
            <Button variant="outline" size="sm" className="ml-2" onClick={() => tasks.refetch()}>
              重试
            </Button>
          </p>
        )}

        {tasks.isSuccess && filtered.length === 0 && (
          <div className="rounded-lg border border-dashed p-8 text-center text-body text-muted-foreground">
            暂无符合条件的标注任务。请在「资产管理」上传或通过 ZIP 解包导入数据集并发布后，直接配置标签规范并发起内置标注任务。
          </div>
        )}

        <div className="grid gap-3">
          {filtered.map((task) => {
            const pct = task.total_items > 0 ? Math.round((task.completed_items / task.total_items) * 100) : 0;
            return (
              <div key={task.id} className="flex flex-wrap items-center justify-between gap-4 rounded-lg border p-4">
                <div className="min-w-0 flex-1 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    {task.status === "proposed" ? (
                      <span className="font-medium text-foreground">{task.title}</span>
                    ) : (
                      <AppLink
                        href={paths.annotationDetail(task.id)}
                        className="font-medium text-foreground underline underline-offset-4"
                      >
                        {task.title}
                      </AppLink>
                    )}
                    <span className="rounded-full border px-2 py-0.5 text-caption">
                      {STATUS_LABELS[task.status] ?? task.status}
                    </span>
                    {task.created_by_type === "agent" && (
                      <span className="rounded-full bg-primary/10 px-2 py-0.5 text-caption text-primary">
                        智能体提案
                      </span>
                    )}
                  </div>

                  <p className="text-caption text-muted-foreground">
                    数据集：{task.asset_name || task.asset_id.slice(0, 8)} ({task.version_label || task.version_id.slice(0, 8)}) ·
                    标注员：{memberName(task.annotator_id)} · 审核员：{memberName(task.reviewer_id)} ·
                    形态：{task.spec.geometry_types.join(" / ")}
                  </p>

                  <div className="flex flex-wrap items-center gap-3 text-caption">
                    <div className="h-1.5 w-36 overflow-hidden rounded-full bg-muted">
                      <div className="h-full bg-primary" style={{ width: `${pct}%` }} />
                    </div>
                    <span className="tabular-nums text-muted-foreground">
                      已标 {task.completed_items}/{task.total_items} · 已通过 {task.approved_items}/{task.total_items}
                    </span>
                    <div className="flex flex-wrap gap-1">
                      {task.spec.labels.map((l) => (
                        <span key={l.id} className="inline-flex items-center gap-1 rounded border px-1.5 py-0.2">
                          <span className="size-2 rounded-full" style={{ backgroundColor: l.color }} />
                          {l.name}
                        </span>
                      ))}
                    </div>
                  </div>
                </div>

                <div className="flex items-center gap-2">
                  {task.status === "proposed" ? (
                    <>
                      <Button
                        size="sm"
                        disabled={confirmTask.isPending}
                        onClick={() => confirmTask.mutate(task.id)}
                      >
                        <Check className="mr-1 size-3.5" />
                        确认并进入标注
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={cancelTask.isPending}
                        onClick={() => cancelTask.mutate(task.id)}
                      >
                        <X className="mr-1 size-3.5" />
                        驳回
                      </Button>
                    </>
                  ) : (
                    <>
                      <AppLink
                        href={paths.annotationDetail(task.id)}
                        className="inline-flex items-center rounded-md bg-primary px-3 py-1.5 text-caption font-medium text-primary-foreground hover:opacity-90"
                      >
                        打开标注工作台
                      </AppLink>
                      {task.output_version_id && (
                        <AppLink
                          href={paths.assetDetail(task.asset_id, task.output_version_id)}
                          className="inline-flex items-center rounded-md border px-3 py-1.5 text-caption hover:bg-accent"
                        >
                          查看封版资产
                        </AppLink>
                      )}
                    </>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
