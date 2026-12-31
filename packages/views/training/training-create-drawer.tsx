"use client";

import { displayText } from "../common/display-text";
import { Pagination } from "../common/pagination";
import { useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { LoaderCircle, Plus, X } from "lucide-react";
import { trainingCapabilitiesOptions, trainingDatasetsOptions } from "@multica/core/api/training-queries";
import { useSubmitTraining, useTrainingPreflight, type TrainingSubmission } from "@multica/core/api/training-mutations";
import {
  defaultTrainingRecipe, trainingConflict, TrainingRecipeSchema,
  type TrainingDataset, type TrainingRecipe, type TrainingWorker,
} from "@multica/core/api/training-schemas";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Sheet, SheetClose, SheetContent, SheetFooter, SheetHeader, SheetTitle, SheetTrigger } from "@multica/ui/components/ui/sheet";
import { useAssetLabels } from "../assets/asset-controls";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { recommendedDevice } from "./training-capacity";
import { trainingOperation } from "./training-operation";
import { BlockingReasons, TrainingPreflightSummary } from "./training-preflight";
import { TrainingRecipeFields } from "./training-recipe-fields";

type DrawerProps = {
  wsId: string;
  workers: TrainingWorker[];
  now: number;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hideTrigger?: boolean;
  initialRecipe?: TrainingRecipe | null;
  initialTitle?: string;
  initialDatasetId?: string;
};
type Device = "cpu" | "gpu";

export function cloneTrainingRecipe(recipe: TrainingRecipe): TrainingRecipe {
  return {
    ...recipe,
    split: { ...recipe.split },
    hyperparameters: { ...recipe.hyperparameters },
    resources: {
      ...recipe.resources,
      node_selector: { ...recipe.resources.node_selector },
    },
  };
}

export function TrainingCreateDrawer(props: DrawerProps) {
  const { t } = useT("training");
  const [internalOpen, setInternalOpen] = useState(false);
  const open = props.open ?? internalOpen;
  const setOpen = props.onOpenChange ?? setInternalOpen;
  const submit = useSubmitTraining(props.wsId);
  const heading = props.initialRecipe ? t($ => $.create.retrain_title) : t($ => $.center.new);
  return <Sheet open={open} onOpenChange={next => {
    if (submit.isPending) return;
    submit.reset();
    setOpen(next);
  }}>
    {!props.hideTrigger && <SheetTrigger render={<Button size="sm" aria-label={t($ => $.center.new)} />}>
      <Plus aria-hidden /><span className="hidden sm:inline">{t($ => $.center.new)}</span>
    </SheetTrigger>}
    <SheetContent showCloseButton={false} className="gap-0 data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
      <SheetHeader className="flex-row items-center justify-between border-b">
        <SheetTitle>{heading}</SheetTitle>
        <SheetClose render={<Button variant="ghost" size="icon-sm" disabled={submit.isPending} aria-label={t($ => $.close)} />}><X /></SheetClose>
      </SheetHeader>
      {open && <CreateForm {...props} submit={submit} close={() => setOpen(false)} />}
    </SheetContent>
  </Sheet>;
}

function CreateForm({ wsId, workers, now, initialRecipe, initialTitle, initialDatasetId, submit, close }: DrawerProps & {
  submit: ReturnType<typeof useSubmitTraining>;
  close: () => void;
}) {
  const { t } = useT("training");
  const assetLabel = useAssetLabels();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const [size, setSize] = useState(10);
  const [page, setPage] = useState(1);
  const [target, setTarget] = useState(initialDatasetId || initialRecipe?.dataset_version_id);
  const datasets = useInfiniteQuery(trainingDatasetsOptions(wsId, size));
  const capabilities = useQuery(trainingCapabilitiesOptions(wsId));
  const versions = datasets.data?.pages.flatMap(page => page.items) ?? [];
  const models = TrainingRecipeSchema.shape.model_spec.options.filter(model => capabilities.data?.models.includes(model));
  const [draft, setDraft] = useState(() => initialRecipe ? cloneTrainingRecipe(initialRecipe) : defaultTrainingRecipe(""));
  const [title, setTitle] = useState(() => initialTitle ?? "");
  const [manual, setManual] = useState<Device | null>(() => initialRecipe ? (initialRecipe.resources.device_type ?? "gpu") : null);
  const [fallback, setFallback] = useState(false);
  const [review, setReview] = useState(false);
  const operation = useRef<TrainingSubmission | null>(null);
  const [chosen, setChosen] = useState<TrainingDataset>();
  const selected = versions.find(item => item.version_id === draft.dataset_version_id) ??
    (chosen?.version_id === draft.dataset_version_id ? chosen : undefined);
  const suggestion = fallback ? "cpu" : recommendedDevice(workers, draft.model_spec, now);
  const device = manual ?? suggestion;
  const recipe = useMemo(() => {
    const { node_selector, timeout_seconds, cpu_count, gpu_count } = draft.resources;
    const resources = device === "cpu"
      ? { device_type: device, cpu_count: cpu_count ?? 4, gpu_count: 0, node_selector, timeout_seconds }
      : { device_type: device, gpu_count: draft.resources.device_type === "cpu" ? 1 : gpu_count, node_selector, timeout_seconds };
    return { ...draft, resources };
  }, [draft, device]);
  const eligible = selected?.eligible === true && models.includes(recipe.model_spec);
  const candidate = useMemo(() => {
    const parsed = eligible && TrainingRecipeSchema.safeParse(recipe);
    return parsed && parsed.success ? parsed.data : null;
  }, [eligible, recipe]);
  const { mutate: check, reset, variables, data, error, isPending } = useTrainingPreflight(wsId);
  const canFallBackToCPU = useEffectEvent(() => !review && !manual && device === "gpu");
  useEffect(() => {
    reset();
    if (!candidate) return;
    let current = true;
    const timer = setTimeout(() => check(candidate, {
      onSuccess: result => {
        if (current && canFallBackToCPU() && !result.estimate.matching_workers &&
            result.normalized_recipe.dataset_version_id === candidate.dataset_version_id) setFallback(true);
      },
    }), 300);
    return () => { current = false; clearTimeout(timer); };
  }, [candidate, check, reset]);

  // Mutation variables identify this edit even if the user changes a value and then undoes it.
  const result = variables === candidate && !isPending ? data : undefined;
  const mismatched = result && result.normalized_recipe.dataset_version_id !== selected?.version_id;
  const switchingToCPU = !review && !manual && device === "gpu" && result?.estimate.matching_workers === 0;
  const preview = mismatched || switchingToCPU ? undefined : result;
  const preflightError = variables === candidate ? error ?? mismatched : null;
  const problem = submit.error ?? preflightError;
  const conflict = trainingConflict(problem, selected?.blocking_reasons);
  const invalidTitle = new TextEncoder().encode(title).length > 200;
  const ready = preview && !preview.errors.length && !invalidTitle && !submit.isPending && !conflict;
  const forgetSubmission = () => {
    operation.current = null;
    submit.reset();
  };
  const edit = (next: TrainingRecipe) => {
    forgetSubmission();
    if (next.model_spec !== draft.model_spec) setFallback(false);
    if (next.resources !== recipe.resources && (next.resources.gpu_count !== recipe.resources.gpu_count ||
        next.resources.cpu_count !== recipe.resources.cpu_count)) setManual(device);
    setDraft(next);
  };
  const selectVersion = (dataset: TrainingDataset) => {
    if (!dataset.eligible) return;
    setTarget(undefined);
    setChosen(dataset);
    const next = defaultTrainingRecipe(dataset.version_id, dataset.task_type);
    next.model_spec = models[0] ?? next.model_spec;
    setManual(null);
    setFallback(false);
    setTitle(dataset.name);
    forgetSubmission();
    setDraft(next);
  };
  const applyTarget = useEffectEvent((item: TrainingDataset, n: number) => {
    setPage(n);
    setTarget(undefined);
    setChosen(item);
    if (!initialRecipe) selectVersion(item);
  });
  useEffect(() => {
    if (!target || !models.length || datasets.isFetching || datasets.isError) return;
    const pages = datasets.data?.pages ?? [];
    const index = pages.findIndex(part => part.items.some(item => item.version_id === target));
    const item = pages[index]?.items.find(item => item.version_id === target);
    if (item) applyTarget(item, index + 1);
    else if (datasets.hasNextPage) void datasets.fetchNextPage();
    else setTarget(undefined);
  }, [target, datasets, models.length]);
  const chooseDevice = (mode: Device) => {
    if (mode === manual) return;
    forgetSubmission();
    setManual(mode);
    setDraft({ ...draft, resources: {
      device_type: mode, gpu_count: mode === "gpu" ? 1 : 0, cpu_count: mode === "cpu" ? 4 : undefined,
      node_selector: draft.resources.node_selector, timeout_seconds: draft.resources.timeout_seconds,
    } });
  };
  const save = (intent: TrainingSubmission["intent"]) => {
    if (!ready || !preview || (intent === "queue" && !review)) return;
    operation.current = trainingOperation(operation.current, intent, { recipe: preview.normalized_recipe, title });
    submit.mutate(operation.current, {
      onSuccess: job => { close(); navigation.push(paths.trainingJob(job.id)); },
    });
  };
  const refresh = () => {
    if (conflict) forgetSubmission();
    setReview(false);
    setFallback(false);
    setDraft({ ...draft });
    void datasets.refetch();
  };

  return <>
    <div className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-4">
      {review ? <section className="space-y-2">
        <h3 className="text-title-sm font-medium">{t($ => $.create.review_title)}</h3>
        <p className="break-words">{title} · {displayText(selected?.name)} {displayText(selected?.version_label)}</p>
        <p>{t($ => $.create.queue_hint)}</p>
      </section> : <fieldset disabled={submit.isPending} className="min-w-0 space-y-4">
        <fieldset className="min-w-0 space-y-2">
          <legend className="mb-2 font-medium">{t($ => $.dataset)}</legend>
          {(datasets.isPending || capabilities.isPending) && <p role="status">{t($ => $.center.loading)}</p>}
          {(datasets.isError || capabilities.isError || (capabilities.isSuccess && !models.length)) && <p role="alert">
            {t($ => $.center.load_failed)} <Button size="sm" variant="outline" onClick={() => {
              if (datasets.isFetchNextPageError) void datasets.fetchNextPage();
              else if (datasets.isError) void datasets.refetch();
              if (capabilities.isError || !models.length) void capabilities.refetch();
            }}>{t($ => $.retry)}</Button>
          </p>}
          {datasets.isSuccess && !versions.length && <p role="status">{t($ => $.create.no_datasets)}</p>}
          {datasets.isSuccess && Boolean(draft.dataset_version_id) && !selected && (
            <p role="status" className="text-caption text-muted-foreground">{t($ => $.create.dataset_not_loaded)}</p>
          )}
          <div className="max-h-52 space-y-2 overflow-y-auto">
            {datasets.data?.pages[page - 1]?.items.map(item => <label key={item.version_id}
              className="flex items-start gap-3 rounded-lg border p-3 has-checked:border-brand has-checked:bg-brand/5 has-enabled:cursor-pointer has-enabled:hover:bg-surface-hover has-checked:hover:bg-brand/10">
              <input type="radio" name="training-dataset" className="mt-1 accent-brand" disabled={!item.eligible || !models.length}
                checked={item.version_id === selected?.version_id} onChange={() => selectVersion(item)} />
              <span className="min-w-0 break-words">
                <span className="block font-medium">{displayText(item.name)} · {displayText(item.version_label)}</span>
                <span className="block text-caption text-muted-foreground">
                  {item.task_type} · {t($ => $.create.samples, { total: item.sample_count })} · {displayText(item.classes.join(", ")) || "—"}
                </span>
                <span className="block text-caption text-muted-foreground">{assetLabel(item.publication_status)} · {assetLabel(item.verification_status)} · {assetLabel(item.review_status, "review")}</span>
                {!item.eligible && <BlockingReasons reasons={[...new Set(item.blocking_reasons)].map(code => ({ code }))} />}
              </span>
            </label>)}
          </div>
          <Pagination page={page} size={size} pages={Math.max(1, (datasets.data?.pages.length ?? 0) + Number(datasets.hasNextPage))}
            busy={datasets.isFetching} onSize={value => { setSize(value); setPage(1); }}
            onPage={async next => {
              if (next > (datasets.data?.pages.length ?? 0)) {
                const result = await datasets.fetchNextPage();
                if (!result.data?.pages[next - 1]) return;
              }
              setPage(next);
            }} />
          {initialDatasetId && !selected && !target && <p role="alert">{t($ => $.create.dataset_not_loaded)}</p>}
        </fieldset>
        {selected && <>
          <label className="grid gap-1 text-caption">{t($ => $.create.title)}
            <Input value={title} aria-invalid={invalidTitle} onChange={event => { forgetSubmission(); setTitle(event.target.value); }} />
          </label>
          {invalidTitle && <p role="alert" className="text-destructive">{t($ => $.create.invalid_title)}</p>}
          <TrainingRecipeFields recipe={recipe} models={models} recommendation={suggestion} update={edit} chooseDevice={chooseDevice} />
        </>}
      </fieldset>}
      {selected && !candidate && <p role="alert" className="text-destructive">{t($ => $.invalid_settings)}</p>}
      {candidate && !preview && !preflightError && <p role="status">{t($ => $.create.checking)}</p>}
      {preview && <TrainingPreflightSummary preview={preview} />}
      {problem && <div role="alert" className="space-y-2 text-label text-destructive">
        {conflict?.reasons.length ? <BlockingReasons reasons={conflict.reasons} />
          : conflict ? t($ => $.create.conflict) : preflightError ? t($ => $.center.load_failed) : t($ => $.create.submit_failed)}
        {(preflightError || conflict) && <div><Button variant="outline" size="sm" onClick={refresh}>{conflict ? t($ => $.refresh) : t($ => $.retry)}</Button></div>}
      </div>}
    </div>
    <SheetFooter className="flex-row flex-wrap justify-end border-t">
      {submit.isPending && <LoaderCircle aria-hidden className="size-4 self-center motion-safe:animate-spin" />}
      {review ? <>
        <Button variant="outline" disabled={submit.isPending} onClick={() => { forgetSubmission(); setReview(false); }}>{t($ => $.create.edit)}</Button>
        <Button disabled={!ready} aria-busy={submit.isPending} onClick={() => save("queue")}>{t($ => $.confirm_and_queue)}</Button>
      </> : <>
        <Button variant="outline" disabled={!ready} aria-busy={submit.isPending} onClick={() => save("save")}>{t($ => $.create.save)}</Button>
        <Button disabled={!ready} onClick={() => {
          forgetSubmission();
          setManual(device);
          setReview(true);
        }}>{t($ => $.create.review)}</Button>
      </>}
    </SheetFooter>
  </>;
}
