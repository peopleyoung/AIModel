"use client";

import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Archive, Check, ScanSearch, X } from "lucide-react";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  annotationTasksOptions,
  assetImportProposalsOptions,
} from "@multica/core/annotations";
import { assetKeys } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { useNavigation } from "../../navigation";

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

  const wasRunning = useRef(running);
  useEffect(() => {
    if (wasRunning.current && !running && hasScope) {
      void client.invalidateQueries({
        queryKey: annotationKeys.importProposals(workspaceId, sessionId, "pending", issueId),
      });
      void client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) });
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

  const pendingImports = importProposals.data ?? [];
  const pendingTasks = proposedTasks.data ?? [];
  if (!hasScope || (pendingImports.length === 0 && pendingTasks.length === 0)) return null;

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

      {(confirmImport.error || confirmTask.error) && (
        <p role="alert" className="text-caption text-destructive">
          {(confirmImport.error ?? confirmTask.error)?.message}
        </p>
      )}
    </section>
  );
}
