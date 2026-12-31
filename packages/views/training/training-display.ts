import type { TFunction } from "i18next";
import { TrainingJobStatusSchema, type TrainingJob } from "@multica/core/api/training-schemas";

export function trainingStage(t: TFunction<"training">, stage: string) {
  if (stage === "training" || stage === "dataset_ready" || stage === "publishing" || stage === "export_onnx") {
    return t($ => $.stage[stage]);
  }
  const status = TrainingJobStatusSchema.unwrap().options.find(value => value === stage);
  return status ? t($ => $.job_status[status]) : stage;
}

export function trainingProgress(job: TrainingJob, metricEpoch = 0) {
  const total = job.total_epochs || job.progress_total;
  const current = Math.max(
    job.current_epoch,
    !job.progress_total || job.progress_total === total ? job.progress_current : 0,
    job.status === "running" && metricEpoch <= total ? metricEpoch : 0,
  );
  // Older workers cleared the counters on upload. Keep known early-stop epochs.
  const epoch = job.status === "succeeded" && !current ? total : current;
  return {
    progress: total > 0 ? `${epoch}/${total}` : "",
    stage: job.status === "succeeded" || job.progress_stage === job.status ? "" : job.progress_stage,
  };
}

export function trainingDatasetLabel(job: TrainingJob) {
  const version = job.dataset_version_label.replace(/([a-f\d]{8})-(?:[a-f\d]{4}-){3}[a-f\d]{12}/gi, "$1...");
  return [job.dataset_name, version].filter(Boolean).join(" · ") || "—";
}
