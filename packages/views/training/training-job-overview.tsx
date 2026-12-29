"use client";

import { Activity, Cpu, Database, Layers } from "lucide-react";
import type { TrainingJob, TrainingWorker } from "@multica/core/api/training-schemas";
import { Badge } from "@multica/ui/components/ui/badge";
import { useT } from "../i18n";
import { isOnline } from "./training-capacity";

type OverviewProps = {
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

export function TrainingJobOverview({ job, worker, workersUpdatedAt }: OverviewProps) {
  const { t } = useT("training");
  const recipe = job.recipe;
  const resources = recipe?.resources;
  const taskType = recipe?.task_type || job.dataset_task_type;
  const taskLabel = taskType === "yolo_seg"
    ? t($ => $.instance_segmentation)
    : taskType === "yolo_detect"
      ? t($ => $.object_detection)
      : taskType || "—";

  const epochProgress = job.total_epochs > 0
    ? `${job.current_epoch}/${job.total_epochs}`
    : job.progress_total > 0
      ? `${job.progress_current}/${job.progress_total}`
      : "—";

  const deviceSummary = !resources
    ? "—"
    : resources.device_type === "cpu"
      ? `CPU × ${resources.cpu_count ?? 4}`
      : `GPU × ${resources.gpu_count}`;

  const selectorSummary = resources && Object.keys(resources.node_selector).length > 0
    ? Object.entries(resources.node_selector).map(([key, value]) => `${key}=${value}`).join(", ")
    : "—";

  const workerStatus = worker
    ? `${isOnline(worker, workersUpdatedAt) ? t($ => $.center.online) : t($ => $.center.offline)} · ${worker.state}`
    : job.status === "queued"
      ? t($ => $.waiting_worker)
      : "—";

  const datasetStatus = [
    job.dataset_publication_status,
    job.dataset_verification_status,
    job.dataset_review_status,
  ].filter(Boolean).join(" · ") || "—";

  const splitSummary = recipe
    ? `${recipe.split.train}/${recipe.split.val}/${recipe.split.test}`
    : "—";

  return (
    <section
      aria-label={t($ => $.detail.overview)}
      className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4"
    >
      <article className="space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Activity aria-hidden className="size-4" />
          {t($ => $.detail.status_card)}
        </h2>
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={job.status === "failed" ? "destructive" : "secondary"}>{job.status}</Badge>
          {job.progress_stage && job.progress_stage !== job.status && (
            <span className="text-caption text-muted-foreground">{job.progress_stage}</span>
          )}
        </div>
        <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.progress)}</dt>
            <dd className="font-mono tabular-nums">{epochProgress}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.center.updated)}</dt>
            <dd className="truncate" title={job.updated_at || undefined}>{formatTime(job.updated_at)}</dd>
          </div>
          <div className="col-span-2">
            <dt className="text-muted-foreground">{t($ => $.job_id)}</dt>
            <dd className="truncate font-mono" title={job.id}>{job.id}</dd>
          </div>
          {job.finished_at && (
            <div className="col-span-2">
              <dt className="text-muted-foreground">{t($ => $.detail.finished)}</dt>
              <dd>{formatTime(job.finished_at)}</dd>
            </div>
          )}
        </dl>
      </article>

      <article className="space-y-2 rounded-lg border bg-card p-3">
        <h2 className="flex items-center gap-1.5 text-label font-medium text-muted-foreground">
          <Database aria-hidden className="size-4" />
          {t($ => $.detail.dataset_card)}
        </h2>
        <p className="truncate font-medium" title={job.dataset_name || job.dataset_version_id || undefined}>
          {job.dataset_name || job.dataset_version_id || "—"}
          {job.dataset_version_label ? ` · ${job.dataset_version_label}` : ""}
        </p>
        <dl className="space-y-1 text-caption">
          <div>
            <dt className="text-muted-foreground">{t($ => $.classes)}</dt>
            <dd className="truncate" title={job.dataset_classes.join(", ") || undefined}>
              {job.dataset_classes.length > 0
                ? `${job.dataset_classes.length} · ${job.dataset_classes.join(", ")}`
                : "—"}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.review_status)}</dt>
            <dd className="truncate">{datasetStatus}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.digest)}</dt>
            <dd className="truncate font-mono" title={job.dataset_manifest_digest || undefined}>
              {job.dataset_manifest_digest ? job.dataset_manifest_digest.slice(0, 16) : "—"}
            </dd>
          </div>
        </dl>
      </article>

      <article className="space-y-2 rounded-lg border bg-card p-3">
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

      <article className="space-y-2 rounded-lg border bg-card p-3">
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
            <dd className="truncate" title={worker?.node_name || job.worker_id || undefined}>
              {worker?.node_name || job.worker_id || "—"}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.node_status)}</dt>
            <dd className="truncate">{workerStatus}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.detail.node_selector)}</dt>
            <dd className="truncate" title={selectorSummary}>{selectorSummary}</dd>
          </div>
        </dl>
      </article>
    </section>
  );
}
