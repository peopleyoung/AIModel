"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTrainingCancelDecision, useTrainingJobAction, useTrainingPreflight } from "@multica/core/api/training-mutations";
import { trainingJobsOptions, trainingKeys } from "@multica/core/api/training-queries";
import { TrainingRecipeSchema } from "@multica/core/api/training-schemas";
import type { TrainingJob, TrainingRecipe } from "@multica/core/api/training-schemas";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../navigation";
import { useAssetLabels } from "../assets/asset-controls";
import { trainingDatasetLabel } from "./training-display";
import { useT } from "../i18n";

type EditableKey = "epochs" | "batch" | "imgsz" | "lr0" | "gpu_count" | "cpu_count" | "timeout_seconds" | "workers" | "device_type";
const EMPTY_DRAFT: Record<EditableKey, string> = { epochs: "", batch: "", imgsz: "", lr0: "", gpu_count: "", cpu_count: "", timeout_seconds: "", workers: "", device_type: "gpu" };

function draftValues(recipe: TrainingRecipe): Record<EditableKey, string> {
  return {
    epochs: String(recipe.hyperparameters.epochs),
    batch: String(recipe.hyperparameters.batch),
    imgsz: String(recipe.hyperparameters.imgsz),
    lr0: String(recipe.hyperparameters.lr0 ?? ""),
    gpu_count: String(recipe.resources.gpu_count),
    cpu_count: String(recipe.resources.cpu_count ?? 4),
    timeout_seconds: String(recipe.resources.timeout_seconds),
    workers: String(recipe.hyperparameters.workers ?? ""),
    device_type: recipe.resources.device_type ?? "gpu",
  };
}

function formatBytes(value: number) {
  if (!Number.isFinite(value) || value <= 0) return "0 MiB";
  const units = ["B", "KiB", "MiB", "GiB"];
  let index = 0;
  let current = value;
  while (current >= 1024 && index < units.length - 1) {
    current /= 1024;
    index += 1;
  }
  return `${current.toFixed(index > 1 ? 1 : 0)} ${units[index]}`;
}

function formatDuration(seconds: number) {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0 min";
  const minutes = Math.ceil(seconds / 60);
  return minutes >= 60 ? `${(minutes / 60).toFixed(1)} h` : `${minutes} min`;
}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "Request failed";
}

function isConflict(error: unknown) {
  return typeof error === "object" && error !== null && "status" in error && (error as { status?: number }).status === 409;
}

function candidateRecipe(recipe: TrainingRecipe, values: Record<EditableKey, string>) {
  const numberValue = (key: EditableKey) => {
    const value = values[key].trim();
    return value === "" ? undefined : Number(value);
  };
  const next = {
    ...recipe,
    hyperparameters: {
      ...recipe.hyperparameters,
      epochs: numberValue("epochs"),
      batch: numberValue("batch"),
      imgsz: numberValue("imgsz"),
      lr0: numberValue("lr0"),
      workers: numberValue("workers"),
    },
    resources: {
      ...recipe.resources,
      device_type: values.device_type === "cpu" ? "cpu" : undefined,
      gpu_count: values.device_type === "cpu" ? 0 : numberValue("gpu_count"),
      cpu_count: values.device_type === "cpu" ? numberValue("cpu_count") : undefined,
      timeout_seconds: numberValue("timeout_seconds"),
    },
  };
  const parsed = TrainingRecipeSchema.safeParse(next);
  return parsed.success ? parsed.data : null;
}

export function TrainingProposalCard({ workspaceId, job }: { workspaceId: string; job: TrainingJob }) {
  const { t } = useT("training");
  const paths = useWorkspacePaths();
  const assetLabel = useAssetLabels();
  const client = useQueryClient();
  const [recipe, setRecipe] = useState<TrainingRecipe | null>(job.recipe);
  const [values, setValues] = useState<Record<EditableKey, string>>(() => job.recipe ? draftValues(job.recipe) : EMPTY_DRAFT);
  const [dirty, setDirty] = useState(false);
  const [validationError, setValidationError] = useState("");
  const [base, setBase] = useState({ id: job.id, version: job.version, digest: job.recipe_digest });
  const preflight = useTrainingPreflight(workspaceId);
  const resetPreflight = preflight.reset;
  const action = useTrainingJobAction(workspaceId, job.id);
  const cancel = useTrainingCancelDecision(workspaceId, job.id);
  const pending = job.pending_cancel_proposal;

  useEffect(() => {
    if (job.id !== base.id || job.version !== base.version || job.recipe_digest !== base.digest) {
      setRecipe(job.recipe);
      if (job.recipe) setValues(draftValues(job.recipe));
      setDirty(false);
      setValidationError("");
      resetPreflight();
      setBase({ id: job.id, version: job.version, digest: job.recipe_digest });
    }
  }, [base.digest, base.id, base.version, job.id, job.recipe, job.recipe_digest, job.version, resetPreflight]);

  if (!recipe) return <article className="rounded-lg border p-3" role="alert">{t(($) => $.proposal)}</article>;

  const updateValue = (key: EditableKey, value: string) => {
    setValues(current => ({ ...current, [key]: value }));
    setDirty(true);
    setValidationError("");
    preflight.reset();
  };
  const runPreflight = () => {
    const candidate = candidateRecipe(recipe, values);
    if (!candidate) {
      setValidationError(t(($) => $.invalid_settings));
      return;
    }
    setRecipe(candidate);
    preflight.mutate(candidate);
  };
  const checked = preflight.data && JSON.stringify(preflight.variables) === JSON.stringify(recipe) ? preflight.data : undefined;
  const canConfirm = !dirty || Boolean(checked && checked.errors.length === 0);
  const conflict = isConflict(action.error);
  const deviceType = values.device_type || recipe.resources.device_type || "gpu";

  return <article className="space-y-3 rounded-lg border bg-card p-3 text-body">
    <header className="flex flex-wrap items-center justify-between gap-2"><div className="font-medium">{t(($) => $.proposal)} · {job.title || t($ => $.title)}</div><span>{t($ => $.job_status[job.status])}</span></header>
    <dl className="grid gap-x-5 gap-y-1 sm:grid-cols-3"><div><dt className="text-caption text-muted-foreground">{t(($) => $.dataset)}</dt><dd className="truncate">{trainingDatasetLabel(job)}</dd><dd>{t(($) => $.review_status)} · {job.dataset_review_status ? assetLabel(job.dataset_review_status, "review") : "—"}</dd><dd>{job.dataset_classes.length} {t(($) => $.classes)}</dd></div>
      <div><dt className="text-caption text-muted-foreground">{t(($) => $.model)}</dt><dd>{recipe.model_spec} · {recipe.task_type === "yolo_seg" ? t(($) => $.instance_segmentation) : t(($) => $.object_detection)}</dd><dd>{recipe.hyperparameters.epochs} {t(($) => $.epoch)} · {t(($) => $.image_size_value, { size: recipe.hyperparameters.imgsz })}</dd></div><div><dt className="text-caption text-muted-foreground">{t(($) => $.status)}</dt><dd>{t($ => $.job_status[job.status])}</dd><dd>{deviceType === "cpu" ? `${recipe.resources.cpu_count ?? 4} ${t(($) => $.cpu)}` : `${recipe.resources.gpu_count} ${t(($) => $.gpus)}`} · {Object.entries(recipe.resources.node_selector).map(([key, value]) => `${key}=${value}`).join(", ") || "—"}</dd></div></dl>
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-4"><label className="space-y-1"><span className="block text-caption">{t(($) => $.compute_device)}</span><select aria-label={t(($) => $.compute_device)} className="h-9 w-full rounded-md border bg-background px-2" value={values.device_type} onChange={event => updateValue("device_type", event.target.value)}><option value="gpu">{t(($) => $.gpu)}</option><option value="cpu">{t(($) => $.cpu)}</option></select></label><Editable label={t(($) => $.epoch)} value={values.epochs} onChange={value => updateValue("epochs", value)} min={1} max={300} /><Editable label={t(($) => $.batch)} value={values.batch} onChange={value => updateValue("batch", value)} min={1} max={256} /><Editable label={t(($) => $.image_size)} value={values.imgsz} onChange={value => updateValue("imgsz", value)} min={320} max={1280} /><Editable label={t(($) => $.learning_rate)} value={values.lr0} onChange={value => updateValue("lr0", value)} min={0.000001} max={1} step="any" />{deviceType === "cpu" ? <Editable label={t(($) => $.cpu)} value={values.cpu_count} onChange={value => updateValue("cpu_count", value)} min={1} max={64} /> : <Editable label={t(($) => $.gpus)} value={values.gpu_count} onChange={value => updateValue("gpu_count", value)} min={1} max={8} />}<Editable label={t(($) => $.timeout)} value={values.timeout_seconds} onChange={value => updateValue("timeout_seconds", value)} min={60} max={604800} /><Editable label={t(($) => $.workers)} value={values.workers} onChange={value => updateValue("workers", value)} min={0} max={16} />
      <Button size="sm" variant="outline" disabled={preflight.isPending} onClick={runPreflight}>{t(($) => $.preflight)}</Button></div>
    {deviceType === "cpu" && <p className="text-caption text-muted-foreground">{t(($) => $.cpu_training_hint)}</p>}
    {validationError && <p role="alert" className="text-destructive">{validationError}</p>}
    {preflight.isError && <p role="alert" className="text-destructive">{errorMessage(preflight.error)}</p>}
    {dirty && !checked && <p role="status" className="text-caption text-muted-foreground">{t(($) => $.preflight_required)}</p>}
    {job.warnings.map((warning, index) => <p key={`${warning}-${index}`} role="status" className="text-amber-700">{warning === "no_online_worker" ? t(($) => $.no_online_worker) : warning}</p>)}
    {checked && <div className="space-y-1"><p>{t(($) => $.metric)} · {t(($) => $.matching_workers, { count: checked.estimate.matching_workers })} · {deviceType === "cpu" ? t(($) => $.cpu_count_value, { count: checked.estimate.cpu_count }) : t(($) => $.gpu_memory_value, { bytes: formatBytes(checked.estimate.gpu_memory_bytes) })} · {t(($) => $.time_estimate_value, { seconds: formatDuration(checked.estimate.timeout_seconds) })}</p>{checked.warnings.map((warning, index) => <p key={`${warning}-${index}`} role="status" className="text-amber-700">{warning === "no_online_worker" ? t(($) => $.no_online_worker) : warning}</p>)}{checked.errors.map((error, index) => <p key={`${error}-${index}`} role="alert" className="text-destructive">{error}</p>)}</div>}
    {job.status === "proposed" && <footer className="flex flex-wrap gap-2"><Button size="sm" disabled={!canConfirm || action.isPending} onClick={() => action.mutate({ action: "confirm", version: job.version, ...(dirty && checked ? { recipe: checked.normalized_recipe, recipe_digest: job.recipe_digest } : {}) })}>{t(($) => $.confirm_training)}</Button><Button size="sm" variant="outline" disabled={action.isPending} onClick={() => action.mutate({ action: "dismiss", version: job.version })}>{t(($) => $.dismiss)}</Button></footer>}
    {action.isSuccess && action.data.status === "queued" && <p role="status">{t(($) => $.waiting_worker)} · <AppLink className="underline" href={paths.trainingJob(action.data.id)}>{action.data.title || t($ => $.title)}</AppLink></p>}
    {action.isError && <p role="alert" className="text-destructive">{errorMessage(action.error)} {conflict && <Button size="xs" variant="outline" onClick={() => { void client.invalidateQueries({ queryKey: trainingKeys.detail(workspaceId, job.id) }); void client.invalidateQueries({ queryKey: trainingKeys.jobs(workspaceId) }); }}>{t(($) => $.refresh)}</Button>}</p>}
    {pending && <section className="space-y-2 rounded-md bg-muted/40 p-3"><p className="font-medium">{t(($) => $.cancel_reason)} · {pending.reason}</p><p className="text-caption">{pending.proposed_by} · {pending.created_at}</p><p className="text-caption">{t(($) => $.job_version)} {pending.version}</p><div className="flex gap-2"><Button size="sm" variant="destructive" disabled={cancel.isPending} onClick={() => cancel.mutate({ proposalId: pending.id, action: "confirm", version: pending.version })}>{t(($) => $.confirm_cancel)}</Button><Button size="sm" variant="outline" disabled={cancel.isPending} onClick={() => cancel.mutate({ proposalId: pending.id, action: "reject", version: pending.version })}>{t(($) => $.reject_cancel)}</Button></div>{cancel.isError && <p role="alert" className="text-destructive">{errorMessage(cancel.error)}</p>}</section>}
  </article>;
}

function Editable({ label, value, onChange, min, max, step }: { label: string; value: string; onChange: (value: string) => void; min: number; max: number; step?: string | number }) {
  return <label className="space-y-1"><span className="block text-caption">{label}</span><Input type="number" min={min} max={max} step={step} value={value} onChange={event => onChange(event.target.value)} /></label>;
}

export function TrainingProposalCards({ workspaceId, chatSessionId = "", issueId = "", jobs: providedJobs }: { workspaceId: string; chatSessionId?: string; issueId?: string; jobs?: TrainingJob[] }) {
  const { t } = useT("training");
  const query = useQuery({ ...trainingJobsOptions(workspaceId, { chat_session_id: chatSessionId || undefined, issue_id: issueId || undefined }), enabled: providedJobs === undefined });
  const jobs = providedJobs ?? (query.data?.items ?? []).filter(job => job.status === "proposed" || !!job.pending_cancel_proposal);
  if (!jobs.length) return null;
  return <section className="space-y-2" aria-label={t(($) => $.proposal)}>{jobs.map(job => <TrainingProposalCard key={job.id} workspaceId={workspaceId} job={job} />)}</section>;
}
