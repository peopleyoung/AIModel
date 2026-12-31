"use client";

import { displayText } from "../common/display-text";
import { useEffect, useRef, useState } from "react";
import { safeRandomUUID } from "@multica/core/annotations";
import { useCreateDatasetTraining, useTrainingJobAction, useTrainingPreflight } from "@multica/core/api/training-mutations";
import { defaultTrainingRecipe, TrainingRecipeSchema } from "@multica/core/api/training-schemas";
import type { AssetDetail } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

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

function errorMessage(error: unknown) {
  return error instanceof Error ? displayText(error.message) : "Request failed";
}

export function DatasetTrainingDialog({ detail }: { detail: AssetDetail }) {
  const { t } = useT("training");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const [open, setOpen] = useState(false);
  const [recipe, setRecipe] = useState(() => defaultTrainingRecipe(detail.version.id, detail.version.metadata.taskType));
  const operationId = useRef(safeRandomUUID());
  const preflight = useTrainingPreflight(wsId);
  const create = useCreateDatasetTraining(wsId, detail.asset.id, detail.version.id);
  const confirm = useTrainingJobAction(wsId, create.data?.id ?? "");
  const resetPreflight = preflight.reset;
  const resetCreate = create.reset;
  const resetConfirm = confirm.reset;
  const activeRecipe = recipe.dataset_version_id === detail.version.id ? recipe : defaultTrainingRecipe(detail.version.id, detail.version.metadata.taskType);
  useEffect(() => {
    setRecipe(defaultTrainingRecipe(detail.version.id, detail.version.metadata.taskType));
    operationId.current = safeRandomUUID();
    resetPreflight();
    resetCreate();
    resetConfirm();
  }, [detail.asset.id, detail.version.id, detail.version.metadata.taskType, resetConfirm, resetCreate, resetPreflight]);
  const eligible = detail.asset.kind === "dataset" && !detail.asset.archivedAt && detail.version.publicationStatus === "published" && detail.version.verificationStatus === "verified" && detail.version.reviewStatus === "approved" && !!detail.version.manifestDigest;
  const checked = preflight.data?.normalized_recipe.dataset_version_id === detail.version.id && JSON.stringify(preflight.variables) === JSON.stringify(activeRecipe) ? preflight.data : undefined;

  const updateRecipe = (update: (current: typeof activeRecipe) => typeof activeRecipe) => {
    preflight.reset();
    resetCreate();
    resetConfirm();
    operationId.current = safeRandomUUID();
    setRecipe(update(activeRecipe));
  };

  const resetForm = () => {
    resetPreflight();
    resetCreate();
    resetConfirm();
    operationId.current = safeRandomUUID();
  };

  return <>
    <Dialog open={open} onOpenChange={next => { setOpen(next); if (!next) resetForm(); else operationId.current = safeRandomUUID(); }}>
      <DialogTrigger render={<Button size="sm" disabled={!eligible} />}>{t($ => $.start_training)}</DialogTrigger>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogHeader><DialogTitle>{t($ => $.start_training)}</DialogTitle><DialogDescription>{displayText(detail.asset.name + " · " + detail.version.label)}</DialogDescription></DialogHeader>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="space-y-1"><span className="block text-caption">{t($ => $.model)}</span><select className="h-9 w-full rounded-md border bg-background px-2" value={activeRecipe.model_spec} onChange={event => { const parsed = TrainingRecipeSchema.shape.model_spec.safeParse(event.target.value); if (parsed.success) updateRecipe(current => ({ ...current, model_spec: parsed.data })); }}>{["yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"].map(model => <option key={model}>{model}</option>)}</select></label>
          <label className="space-y-1"><span className="block text-caption">{t($ => $.epoch)}</span><Input type="number" min={1} max={300} value={activeRecipe.hyperparameters.epochs} onChange={event => updateRecipe(current => ({ ...current, hyperparameters: { ...current.hyperparameters, epochs: Number(event.target.value) } }))} /></label>
          <label className="space-y-1"><span className="block text-caption">{t($ => $.image_size)}</span><select className="h-9 w-full rounded-md border bg-background px-2" value={activeRecipe.hyperparameters.imgsz} onChange={event => { const parsed = TrainingRecipeSchema.shape.hyperparameters.shape.imgsz.safeParse(Number(event.target.value)); if (parsed.success) updateRecipe(current => ({ ...current, hyperparameters: { ...current.hyperparameters, imgsz: parsed.data } })); }}>{[320, 416, 512, 640, 960, 1280].map(size => <option key={size}>{size}</option>)}</select></label>
        </div>
        {checked && <div className="space-y-1 rounded-md bg-muted/40 p-3 text-body"><p>{t($ => $.metric)} · {checked.estimate.matching_workers} · {t($ => $.gpu_memory_value, { bytes: formatBytes(checked.estimate.gpu_memory_bytes) })}</p>
          {checked.warnings.map((warning, index) => <p key={`${warning}-${index}`} role="status" className="text-amber-700">{warning === "no_online_worker" ? t($ => $.no_online_worker) : displayText(warning)}</p>)}
          {checked.errors.map((error, index) => <p key={`${error}-${index}`} role="alert" className="text-destructive">{displayText(error)}</p>)}
        </div>}
        {preflight.isError && <p role="alert" className="text-destructive">{errorMessage(preflight.error)}</p>}
        {create.isSuccess && !confirm.isSuccess && create.data.dataset_version_id === detail.version.id && <p role="status">{create.data.status === "queued" ? t($ => $.waiting_worker) : t($ => $.proposal)} · <AppLink className="underline" href={paths.trainingJob(create.data.id)}>{displayText(create.data.title) || t($ => $.title)}</AppLink></p>}
        {confirm.isSuccess && confirm.data.status === "queued" && <p role="status">{t($ => $.waiting_worker)} · <AppLink className="underline" href={paths.trainingJob(confirm.data.id)}>{displayText(confirm.data.title) || t($ => $.title)}</AppLink></p>}
        {create.isError && <p role="alert" className="text-destructive">{errorMessage(create.error)}</p>}
        {confirm.isError && <p role="alert" className="text-destructive">{errorMessage(confirm.error)}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={!eligible || preflight.isPending || create.isPending} onClick={() => preflight.mutate(activeRecipe)}>{t($ => $.preflight)}</Button>
          {!create.isSuccess ? <Button disabled={!eligible || !checked || checked.errors.length > 0 || preflight.isPending || create.isPending} aria-busy={create.isPending} onClick={() => { if (checked) create.mutate({ recipe: checked.normalized_recipe, title: detail.asset.name, operation_id: operationId.current, auto_queue: false }); }}>{t($ => $.start_training)}</Button> : create.data.status === "proposed" && !confirm.isSuccess && <Button disabled={confirm.isPending} aria-busy={confirm.isPending} onClick={() => confirm.mutate({ action: "confirm", version: create.data.version, recipe: create.data.recipe ?? undefined, recipe_digest: create.data.recipe_digest })}>{t($ => $.confirm_and_queue)}</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
    {!eligible && <p className="text-caption text-muted-foreground">{t($ => $.published_required)}</p>}
  </>;
}
