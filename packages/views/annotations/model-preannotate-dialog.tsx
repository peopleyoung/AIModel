"use client";

import { useT } from "../i18n";
import { displayText } from "../common/display-text";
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

  const { t } = useT("assets");
  const MATCH_KIND_LABEL: Record<string, string> = {
    exact: t($ => $.labeling.exact), superset: t($ => $.labeling.superset_match),
    partial: t($ => $.labeling.partial), none: t($ => $.labeling.mismatch),
  };
  function formatMetric(match: EvaluatedModelMatch) {
    if (!match.has_metric || !match.metric_key) return t($ => $.labeling.no_metrics);
    const src = match.metric_source === "evaluation" ? t($ => $.labeling.evaluation) : t($ => $.labeling.metadata);
    return `${src} ${match.metric_key}=${match.metric_score.toFixed(4)}`;
  }
  function rejection(m: EvaluatedModelMatch) {
    const reason = m.reject_reason;
    if (reason && /publish|未发布/i.test(reason)) return t($ => $.flow.unpublished);
    if (reason && /onnx/i.test(reason)) return t($ => $.flow.no_onnx);
    if (!m.eligible || reason) return displayText(reason) || t($ => $.flow.rejected);
    const file = m.candidate.weights_relative_path;
    if (!m.candidate.has_weights || !(file ? /\.onnx$/i.test(file) : m.candidate.format?.toLowerCase() === "onnx")) {
      return t($ => $.flow.no_onnx);
    }
    return "";
  }
  const candidates = modelsQuery.data?.candidates ?? [];
  const best = modelsQuery.data?.selected;
  const recommended = best && !rejection(best) ? best : null;
  const selected = candidates.find(m => selectedModelKey === `${m.candidate.asset_id}:${m.candidate.version_id}`);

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
    !modelsQuery.isFetching && !modelsQuery.isError &&
    !startMutation.isPending &&
    !activeJobRunning &&
    (selectionMode === "auto_best" ? Boolean(recommended) : Boolean(selected && !rejection(selected)));

  const pct =
    activeJob && activeJob.progress_total > 0
      ? Math.min(100, Math.round((activeJob.progress_current / activeJob.progress_total) * 100))
      : 0;

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Cpu className="mr-1.5 size-3.5" />
        {t($ => $.labeling.preannotate)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t($ => $.labeling.infer)}</DialogTitle>
          <DialogDescription>
            {t($ => $.labeling.infer_hint)}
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
              {t($ => $.labeling.auto)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant={selectionMode === "explicit" ? "default" : "outline"}
              onClick={() => setSelectionMode("explicit")}
            >
              {t($ => $.labeling.explicit)}
            </Button>
            <label className="ml-auto flex items-center gap-1.5 text-caption text-muted-foreground">
              <input
                type="checkbox"
                checked={allowSuperset}
                onChange={(e) => setAllowSuperset(e.target.checked)}
              />
              {t($ => $.labeling.superset)}
            </label>
          </div>

          {modelsQuery.isPending ? (
            <p className="text-caption text-muted-foreground">{t($ => $.labeling.matching)}</p>
          ) : modelsQuery.isError ? (
            <p role="alert" className="text-caption text-destructive">
              {t($ => $.labeling.match_error)} {displayText(modelsQuery.error.message)}
            </p>
          ) : selectionMode === "auto_best" ? (
            recommended ? (
              <div className="space-y-1 rounded-md border bg-muted/30 p-3 text-caption">
                <div className="flex flex-wrap items-center justify-between gap-2 font-medium text-foreground">
                  <span>
                    {displayText(recommended.candidate.asset_name)} ({displayText(recommended.candidate.version_label)})
                  </span>
                  <span className="rounded border bg-background px-1.5 py-0.5 text-[11px]">
                    {MATCH_KIND_LABEL[recommended.label_match_kind] ?? recommended.label_match_kind}
                  </span>
                </div>
                <p className="text-muted-foreground">
                  {formatMetric(recommended)} {t($ => $.labeling.framework)} {recommended.candidate.framework || "ONNX"} {t($ => $.labeling.weights)}
                  {displayText(recommended.candidate.weights_relative_path) || t($ => $.labeling.ready)}
                </p>
                {recommended.ignored_classes.length > 0 && (
                  <p className="text-muted-foreground">
                    {t($ => $.labeling.ignored)} {displayText(recommended.ignored_classes.join(", "))}
                  </p>
                )}
              </div>
            ) : (
              <div className="rounded-md border border-dashed p-3 text-caption text-muted-foreground">
                {t($ => $.labeling.no_model)}{" "}
                {modelsQuery.data?.rejected_count ?? 0} {t($ => $.labeling.choose_model)}
              </div>
            )
          ) : (
            <div className="max-h-56 space-y-1.5 overflow-y-auto rounded-md border p-2">
              {candidates.length === 0 ? (
                <p className="p-2 text-caption text-muted-foreground">{t($ => $.labeling.no_published)}</p>
              ) : (
                candidates.map((m) => {
                  const key = `${m.candidate.asset_id}:${m.candidate.version_id}`;
                  const reason = rejection(m);
                  const checked = !reason && selectedModelKey === key;
                  return (
                    <label
                      key={key}
                      className={`flex cursor-pointer items-start gap-2 rounded-md border p-2 text-caption ${
                        checked ? "border-primary bg-accent/40" : "border-transparent hover:bg-accent/20"
                      } ${reason ? "opacity-60" : ""}`}
                    >
                      <input
                        type="radio"
                        name="explicit-model"
                        className="mt-0.5"
                        disabled={!!reason}
                        checked={checked}
                        onChange={() => setSelectedModelKey(key)}
                      />
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5 font-medium text-foreground">
                          <span className="truncate">
                            {displayText(m.candidate.asset_name)} ({displayText(m.candidate.version_label)})
                          </span>
                          <span className="rounded border px-1 py-0.5 text-[11px] font-normal">
                            {MATCH_KIND_LABEL[m.label_match_kind] ?? m.label_match_kind}
                          </span>
                        </div>
                        <p className="text-muted-foreground">
                          {formatMetric(m)} {t($ => $.labeling.classes)} {displayText(m.candidate.classes.join(", ")) || t($ => $.labeling.unspecified)}
                        </p>
                        {reason && (
                          <p className="text-amber-600 dark:text-amber-400">{reason}</p>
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
              <span>{t($ => $.labeling.confidence)} {confidence.toFixed(2)}</span>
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
              <span>{t($ => $.labeling.iou)} {iou.toFixed(2)}</span>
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
              <span>{t($ => $.labeling.scope)}</span>
              <select
                value={scope}
                onChange={(e) => setScope(e.target.value as "unannotated" | "all_unapproved")}
                className="w-full rounded-md border bg-background px-2 py-1 text-caption"
              >
                <option value="unannotated">{t($ => $.labeling.unannotated)}</option>
                <option value="all_unapproved">{t($ => $.labeling.unapproved)}</option>
              </select>
            </label>
          </div>

          {activeJob && (
            <div className="space-y-1.5 rounded-md border bg-muted/30 p-3 text-caption">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 font-medium">
                  {activeJobRunning && <Loader2 className="size-3.5 animate-spin text-primary" />}
                  {t($ => $.labeling.status)} {t($ => $.flow[activeJob.status === "failed" ? "job_failed" : activeJob.status])}
                  {activeJob.progress_stage ? ` · ${displayText(activeJob.progress_stage)}` : ""}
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
                  {t($ => $.labeling.result_images)} {String(activeJob.report.preannotated_items ?? 0)} {t($ => $.labeling.result_drafts)}{" "}
                  {String(activeJob.report.total_marks ?? 0)} {t($ => $.labeling.result_hint)}
                </p>
              )}
              {activeJob.status === "failed" && (
                <p role="alert" className="text-destructive">
                  {t($ => $.labeling.inference_error)} {displayText(activeJob.error_message) || t($ => $.labeling.unknown_error)}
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
              {t($ => $.labeling.cancel_inference)}
            </Button>
          )}
          <Button type="button" disabled={!canStart} onClick={() => startMutation.mutate()}>
            {startMutation.isPending ? t($ => $.labeling.starting) : activeJobRunning ? t($ => $.labeling.inferring) : t($ => $.labeling.run)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
