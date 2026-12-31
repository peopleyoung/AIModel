"use client";

import { useState } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, CircleCheck, CircleX, ClipboardCheck, Search } from "lucide-react";
import { trainingJobsOptions } from "@multica/core/api/training-queries";
import { TrainingJobStatusSchema, type TrainingJob, type TrainingJobFilters, type TrainingWorker } from "@multica/core/api/training-schemas";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useDebouncedValue } from "../common/use-debounced-value";
import { trainingDatasetLabel, trainingProgress, trainingStage } from "./training-display";
import { useT } from "../i18n";
import { AppLink } from "../navigation";

const buckets = [
  ["proposed", ClipboardCheck], ["active", Activity], ["succeeded", CircleCheck], ["failed", CircleX],
] as const;
const limit = 50;
const selectStyle = "h-9 min-w-0 max-w-full rounded-md border bg-background px-2 text-label focus-visible:ring-2 focus-visible:ring-ring";

export function TrainingJobsTab({ wsId, workers }: { wsId: string; workers: TrainingWorker[] }) {
  const { t } = useT("training");
  const client = useQueryClient();
  const [filters, setFilters] = useState<TrainingJobFilters>({});
  const [cursors, setCursors] = useState<string[]>([]);
  const input = filters.q?.trim() ?? "";
  const search = useDebouncedValue(input, 250);
  const q = input && search ? search : undefined;
  const waiting = !!input && input !== search;
  const options = (cursor?: string) => trainingJobsOptions(wsId, { ...filters, q, cursor, limit });
  const jobs = useQuery({
    ...options(cursors.at(-1)),
    enabled: !!wsId && !waiting,
    placeholderData: keepPreviousData,
  });
  const advancing = cursors.length > 0 && (jobs.isPlaceholderData || !jobs.data);
  const previous = advancing ? client.getQueryData(options(cursors.at(-2)).queryKey) : undefined;
  const page = advancing ? previous : jobs.data;
  const rows = page?.items ?? [];
  const summary = page?.summary;
  const filtered = !!(filters.status || filters.device_type || filters.created_by_type || input);
  const loading = waiting || jobs.isPending || jobs.isPlaceholderData;
  const offset = (cursors.length - Number(advancing)) * limit;
  const update = (patch: TrainingJobFilters) => {
    setFilters(current => ({ ...current, ...patch }));
    setCursors([]);
  };
  const clear = () => { setFilters({}); setCursors([]); };
  const names = new Map(workers.map(worker => [worker.id, worker.node_name]));

  return <div className="space-y-4">
    <section aria-label={t($ => $.center.workspace)} className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      {buckets.map(([key, Icon]) => {
        const selected = filters.status === key;
        return <Button key={key} type="button" variant={selected ? "brand" : "outline"} aria-pressed={selected}
          className="h-auto min-w-0 flex-col items-stretch gap-2 rounded-xl p-3 text-left whitespace-normal"
          onClick={() => update({ status: selected ? undefined : key })}>
          <span className="flex items-center justify-between gap-2 text-label">{t($ => $.center[key])}<Icon aria-hidden /></span>
          <span className="text-display-sm font-semibold tabular-nums">{summary?.[key]?.toLocaleString() ?? "—"}</span>
        </Button>;
      })}
    </section>

    <div className="flex flex-wrap items-center gap-2">
      <div className="relative min-w-0 basis-full md:flex-1">
        <Search aria-hidden className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input type="search" className="pl-9" aria-label={t($ => $.center.search)} placeholder={t($ => $.center.search)}
          maxLength={256} value={filters.q ?? ""} onChange={event => update({ q: event.target.value })} />
      </div>
      <select className={selectStyle} aria-label={t($ => $.status)} value={filters.status ?? ""}
        onChange={event => update({ status: event.target.value || undefined })}>
        <option value="">{t($ => $.center.status)}</option>
        <option value="active">{t($ => $.center.active)}</option>
        {TrainingJobStatusSchema.unwrap().options.map(status => <option key={status} value={status}>{t($ => $.job_status[status])}</option>)}
      </select>
      <select className={selectStyle} aria-label={t($ => $.compute_device)} value={filters.device_type ?? ""}
        onChange={({ target: { value } }) => update({ device_type: value === "cpu" || value === "gpu" ? value : undefined })}>
        <option value="">{t($ => $.center.device)}</option>
        <option value="cpu">CPU</option><option value="gpu">GPU</option>
      </select>
      <select className={selectStyle} aria-label={t($ => $.center.source)} value={filters.created_by_type ?? ""}
        onChange={({ target: { value } }) => update({ created_by_type: value === "member" || value === "agent" ? value : undefined })}>
        <option value="">{t($ => $.center.source)}</option>
        <option value="member">{t($ => $.center.member)}</option><option value="agent">{t($ => $.center.agent)}</option>
      </select>
      {filtered && <Button variant="ghost" size="sm" onClick={clear}>{t($ => $.center.clear)}</Button>}
    </div>

    {jobs.isError && !waiting && <div role="alert" className="flex items-center gap-3 text-destructive">
      {t($ => $.center.load_failed)}
      <Button variant="outline" size="sm" onClick={() => void jobs.refetch()}>{t($ => $.retry)}</Button>
    </div>}
    {loading && !advancing ? <div role="status" className="space-y-2">
      <span className="sr-only">{t($ => $.center.loading)}</span>
      {[1, 2, 3, 4].map(n => <div key={n} className="h-16 rounded-lg bg-muted motion-safe:animate-pulse" />)}
    </div> : rows.length ? <div className="divide-y rounded-xl border">
      {rows.map(job => <TrainingRow key={job.id} job={job} node={job.worker_id ? names.get(job.worker_id) : undefined} />)}
    </div> : !jobs.isError && <p role="status" className="rounded-xl border border-dashed p-10 text-center text-muted-foreground">
      {filtered || cursors.length ? t($ => $.center.none) : t($ => $.empty_jobs)}
    </p>}

    {(cursors.length > 0 || (!!page?.next_cursor && !loading)) && <footer className="flex flex-wrap items-center justify-end gap-2">
      <span role="status" className="mr-auto text-caption text-muted-foreground">
        {loading ? t($ => $.center.next_loading) : rows.length > 0 && t($ => $.center.range, { from: offset + 1, to: offset + rows.length })}
      </span>
      <Button variant="outline" disabled={!cursors.length || loading} onClick={() => setCursors(cursors.slice(0, -1))}>{t($ => $.center.previous)}</Button>
      <Button variant="outline" disabled={!page?.next_cursor || loading || advancing} aria-busy={loading}
        onClick={() => page?.next_cursor && setCursors([...cursors, page.next_cursor])}>{t($ => $.next_page)}</Button>
    </footer>}
  </div>;
}

function TrainingRow({ job, node }: { job: TrainingJob; node?: string }) {
  const { t } = useT("training");
  const paths = useWorkspacePaths();
  const recipe = job.recipe;
  const device = recipe?.resources;
  const source = job.created_by_type;
  const updated = new Date(job.updated_at);
  const metric = recipe?.task_type === "yolo_seg" ? "mask_map50_95" : "map50_95";
  const value = job.result.metrics[metric];
  const { progress, stage } = trainingProgress(job);
  return <AppLink href={paths.trainingJob(job.id)}
    className="grid items-center gap-2 p-3 first:rounded-t-xl last:rounded-b-xl hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring md:grid-cols-[2fr_1.4fr_1.4fr_1fr_1fr]">
    <div className="min-w-0">
      <p className="truncate font-medium">{job.title || t($ => $.title)}</p>
      <p className="truncate text-caption text-muted-foreground">
        {source === "member" || source === "agent" ? t($ => $.center[source]) : "—"} · {recipe?.model_spec ?? "—"}
      </p>
    </div>
    <div className="min-w-0 text-label">
      <p className="truncate">{t($ => $.job_status[job.status])}{stage && " · " + trainingStage(t, stage)}</p>
      {progress && <p className="text-caption tabular-nums text-muted-foreground">{t($ => $.epoch)} {progress}</p>}
      {job.pending_cancel_proposal && <p className="text-caption font-medium">{t($ => $.center.pending_cancel)}</p>}
    </div>
    <div className="min-w-0 text-label">
      <p className="truncate">{trainingDatasetLabel(job)}</p>
      <p className="truncate text-caption text-muted-foreground">{recipe?.task_type ?? job.dataset_task_type}</p>
    </div>
    <div className="min-w-0 text-label">
      <p>{!device ? "—" : device.device_type === "cpu" ? `CPU × ${device.cpu_count ?? 4}` : `GPU × ${device.gpu_count}`}</p>
      <p className="truncate text-caption text-muted-foreground">{node || "—"}</p>
    </div>
    <div className="min-w-0 text-caption text-muted-foreground md:text-right">
      {value !== undefined && <p className="tabular-nums">{metric} · {value.toFixed(3)}</p>}
      {Number.isFinite(updated.getTime()) && <time dateTime={job.updated_at} title={updated.toLocaleString()}>{t($ => $.center.updated)} {updated.toLocaleDateString()}</time>}
    </div>
  </AppLink>;
}
