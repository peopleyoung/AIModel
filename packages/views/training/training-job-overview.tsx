"use client";

import { displayText } from "../common/display-text";

import { Activity, Cpu, Database, Layers } from "lucide-react";
import type { TrainingJob, TrainingWorker } from "@multica/core/api/training-schemas";
import { Badge } from "@multica/ui/components/ui/badge";
import { useAssetLabels } from "../assets/asset-controls";
import { useT } from "../i18n";
import { isOnline } from "./training-capacity";
import { trainingDatasetLabel, trainingProgress, trainingStage } from "./training-display";

type OverviewProps = {
  metricEpoch: number;
  job: TrainingJob;
  worker?: TrainingWorker;
  workersUpdatedAt: number;
};

function formatTime(raw: string | null | undefined) {
  if (!raw) return "—";
  const parsed = new Date(raw);
  return Number.isFinite(parsed.getTime()) ? parsed.toLocaleString() : raw;
}

function formatDuration(seconds: number) {
  if (!Number.isFinite(seconds) || seconds <= 0) return "—";
  const minutes = Math.ceil(seconds / 60);
  return minutes >= 60 ? `${(minutes / 60).toFixed(1)} h` : `${minutes} min`;
}

export function TrainingJobOverview({ job, worker, workersUpdatedAt, metricEpoch }: OverviewProps) {
  const { t } = useT("training");
  const recipe = job.recipe;
  const resources = recipe?.resources;
  const taskType = recipe?.task_type || job.dataset_task_type;
  const taskLabel = taskType === "yolo_seg"
    ? t($ => $.instance_segmentation)
    : taskType === "yolo_detect"
      ? t($ => $.object_detection)
      : taskType || "—";

  const { progress, stage } = trainingProgress(job, metricEpoch);
  const assetLabel = useAssetLabels();

  const deviceSummary = !resources
    ? "—"
    : resources.device_type === "cpu"
      ? `CPU × ${resources.cpu_count ?? 4}`
      : `GPU × ${resources.gpu_count}`;

  const selectorSummary = resources && Object.keys(resources.node_selector).length > 0
    ? Object.entries(resources.node_selector).map(([key, value]) => `${key}=${value}`).join(", ")
    : "—";

  const workerStatus = worker
    ? `${isOnline(worker, workersUpdatedAt) ? t($ => $.center.online) : t($ => $.center.offline)} · ${t($ => $.worker_state[worker.state])}`
    : job.status === "queued"
      ? t($ => $.waiting_worker)
      : "—";

  const datasetStatus = [
    job.dataset_publication_status && assetLabel(job.dataset_publication_status),
    job.dataset_verification_status && assetLabel(job.dataset_verification_status),
    job.dataset_review_status && assetLabel(job.dataset_review_status, "review"),
  ].filter(Boolean).join(" · ") || "—";

  const splitSummary = recipe
    ? `${recipe.split.train}/${recipe.split.val}/${recipe.split.test}`
    : "—";

  return (
    <section
      aria-label={t($ => $.detail.overview)}
      className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4"
    >
      <article className="min-w-0 space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Activity aria-hidden className="size-4" />
          {t($ => $.detail.status_card)}
        </h2>
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={job.status === "failed" ? "destructive" : "secondary"}>{t($ => $.job_status[job.status])}</Badge>
          {stage && (
            <span className="text-caption text-muted-foreground">{trainingStage(t, stage)}</span>
          )}
        </div>
        <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.progress)}</dt>
            <dd className="font-mono tabular-nums">{progress || "—"}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.center.updated)}</dt>
            <dd className="truncate" title={job.updated_at || undefined}>{formatTime(job.updated_at)}</dd>
          </div>
          {job.finished_at && (
            <div className="col-span-2">
              <dt className="text-muted-foreground">{t($ => $.detail.finished)}</dt>
              <dd>{formatTime(job.finished_at)}</dd>
            </div>
          )}
        </dl>
      </article>

      <article className="min-w-0 space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Database aria-hidden className="size-4" />
          {t($ => $.detail.dataset_card)}
        </h2>
        <p className="truncate font-medium">{displayText(trainingDatasetLabel(job))}</p>
        <dl className="space-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.classes)}</dt>
            <dd className="truncate" title={displayText(job.dataset_classes.join(", ")) || undefined}>
              {job.dataset_classes.length > 0
                ? `${job.dataset_classes.length} · ${displayText(job.dataset_classes.join(", "))}`
                : "—"}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.review_status)}</dt>
            <dd className="truncate">{datasetStatus}</dd>
          </div>
        </dl>
      </article>

      <article className="min-w-0 space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Layers aria-hidden className="size-4" />
          {t($ => $.detail.model_card)}
        </h2>
        <p className="truncate font-medium">
          {recipe?.model_spec || "—"} · {taskLabel}
        </p>
        <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.epoch)}</dt>
            <dd className="tabular-nums">{recipe ? recipe.hyperparameters.epochs : "—"}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.batch)}</dt>
            <dd className="tabular-nums">{recipe ? recipe.hyperparameters.batch : "—"}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.image_size)}</dt>
            <dd className="tabular-nums">
              {recipe ? t($ => $.image_size_value, { size: recipe.hyperparameters.imgsz }) : "—"}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.create.optimizer)}</dt>
            <dd>{recipe ? recipe.hyperparameters.optimizer : "—"}</dd>
          </div>
          <div className="col-span-2">
            <dt className="text-muted-foreground">
              {t($ => $.learning_rate)} / {t($ => $.detail.split)}
            </dt>
            <dd className="truncate tabular-nums">
              {recipe?.hyperparameters.lr0 ?? "—"} · {splitSummary}
            </dd>
          </div>
        </dl>
      </article>

      <article className="min-w-0 space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Cpu aria-hidden className="size-4" />
          {t($ => $.detail.compute_card)}
        </h2>
        <p className="truncate font-medium">
          {deviceSummary} · {resources ? formatDuration(resources.timeout_seconds) : "—"}
        </p>
        <dl className="space-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.node_name)}</dt>
            <dd className="truncate" title={displayText(worker?.node_name) || undefined}>
              {displayText(worker?.node_name) || "—"}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.node_status)}</dt>
            <dd className="truncate">{workerStatus}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.node_selector)}</dt>
            <dd className="truncate" title={displayText(selectorSummary)}>{displayText(selectorSummary)}</dd>
          </div>
        </dl>
      </article>
    </section>
  );
}
