"use client";

import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { trainingJobOptions, trainingLogsOptions, trainingMetricsOptions, trainingWorkersOptions } from "@multica/core/api/training-queries";
import { useTrainingJobAction } from "@multica/core/api/training-mutations";
import type { TrainingJob, TrainingMetric } from "@multica/core/api/training-schemas";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { CollectionPageHeader } from "../layout/collection-page";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { TrainingProposalCard } from "./training-proposal-card";
import { ArrowLeft, Cpu, Database, ListChecks, Server } from "lucide-react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { capacity } from "./training-capacity";
import { TrainingCreateDrawer } from "./training-create-drawer";
import { TrainingJobsTab } from "./training-jobs-tab";
import { metricCatalog } from "./training-metric-catalog";
import { TrainingWorkersPanel } from "./training-workers-tab";

const TERMINAL_STATUSES = new Set(["succeeded", "failed", "cancelled"]);
const CANCELLABLE_STATUSES = new Set(["queued", "claimed", "preparing", "running", "uploading"]);
const ERROR_KEYS = {
  worker_offline: "failure_worker_offline",
  dataset_integrity: "failure_dataset_integrity",
  pretrained_weight_unavailable: "failure_pretrained_weight_unavailable",
  onnx_validation_failed: "failure_onnx_validation_failed",
  artifact_validation_failed: "failure_artifact_validation_failed",
} as const;
type ErrorTranslationKey = "error" | typeof ERROR_KEYS[keyof typeof ERROR_KEYS];

export function MetricCurve({ label, values }: { label: string; values: TrainingMetric[] }) {
  const { t } = useT("training");
  const points = values.map((point, index, all) => ({
    x: all.length < 2 ? 150 : index / (all.length - 1) * 300,
    y: point.metric_value,
  }));
  let min = 0;
  let max = 1;
  for (const point of points) {
    if (point.y < min) min = point.y;
    if (point.y > max) max = point.y;
  }
  const range = max - min || 1;
  const coordinates = points.map((point) => ({ x: point.x, y: 96 - (point.y - min) / range * 88 }));
  const path = coordinates.map((point, index) => `${index ? "L" : "M"}${point.x.toFixed(1)},${point.y.toFixed(1)}`).join(" ");
  return <figure className="rounded-md border p-2"><figcaption className="flex justify-between gap-2 break-all text-caption">
    {label}<span className="tabular-nums">{values.at(-1)?.metric_value}</span>
  </figcaption>{!points.length ? <p className="grid h-24 place-items-center text-caption text-muted-foreground">{t($ => $.metrics.empty)}</p> : <svg viewBox="0 0 300 100" role="img" aria-label={label} className="h-24 w-full">
    {path && <path d={path} fill="none" stroke="currentColor" strokeWidth="2" />}
    {coordinates.length === 1 && coordinates[0] && <circle cx={coordinates[0].x} cy={coordinates[0].y} r="3" fill="currentColor" />}
  </svg>}</figure>;
}

export function safeReportUrl(raw: unknown): string {
  if (typeof raw !== "string" || !raw) return "";
  if (raw.startsWith("/") && !raw.startsWith("//") && !raw.startsWith("/\\")) return raw;
  try {
    const url = new URL(raw);
    return url.protocol === "http:" || url.protocol === "https:" ? raw : "";
  } catch {
    return "";
  }
}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "Request failed";
}

function errorText(job: TrainingJob, translate: (key: ErrorTranslationKey) => string) {
  if (!job.error_code && job.error_message) return job.error_message;
  if (!job.error_code) return translate("error");
  const known = ERROR_KEYS[job.error_code as keyof typeof ERROR_KEYS];
  if (known) return translate(known);
  return `${translate("error")} · ${job.error_code}${job.error_message ? ` · ${job.error_message}` : ""}`;
}

export function TrainingPage({ jobId = "" }: { jobId?: string }) {
  const wsId = useWorkspaceId();
  return jobId ? <TrainingJobDetail key={jobId} jobId={jobId} wsId={wsId} /> : <TrainingCenter key={wsId} wsId={wsId} />;
}

function TrainingCenter({ wsId }: { wsId: string }) {
  const { t } = useT("training");
  const [tab, setTab] = useState("jobs");
  const workers = useQuery(trainingWorkersOptions(wsId));
  const nodes = workers.data?.items ?? [];
  const stats = capacity(nodes, workers.dataUpdatedAt);
  const label = workers.isError ? t($ => $.center.load_failed)
    : workers.isPending ? t($ => $.center.loading) : t($ => $.center.capacity, stats);

  return <div className="flex min-h-0 min-w-0 flex-1 flex-col">
    <CollectionPageHeader icon={Server} title={t($ => $.center.title)} actions={<>
      <Button size="sm" variant="outline" className="max-w-64 rounded-full lg:max-w-96" title={label}
        aria-label={t($ => $.center.nodes) + " · " + label} onClick={() => setTab("nodes")}>
        <Cpu aria-hidden />
        <span className="hidden truncate md:inline">{label}</span>
        <span className="md:hidden">{workers.data ? stats.online : "—"}</span>
      </Button>
      <TrainingCreateDrawer wsId={wsId} workers={nodes} now={workers.dataUpdatedAt} />
    </>} />
    <Tabs className="min-h-0 flex-1 gap-0" value={tab} onValueChange={value => setTab(String(value))}>
      <div className="border-b px-4 py-2">
        <TabsList variant="line" aria-label={t($ => $.center.title)} activateOnFocus>
          <TabsTrigger value="jobs"><ListChecks aria-hidden />{t($ => $.center.jobs)}</TabsTrigger>
          <TabsTrigger value="nodes"><Server aria-hidden />{t($ => $.center.nodes)}</TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value="jobs" keepMounted className="min-h-0 overflow-y-auto p-4">
        <TrainingJobsTab wsId={wsId} workers={nodes} />
      </TabsContent>
      <TabsContent value="nodes" className="min-h-0 overflow-y-auto p-4">
        <TrainingWorkersPanel wsId={wsId} workers={workers} />
      </TabsContent>
    </Tabs>
  </div>;
}

function TrainingJobDetail({ wsId, jobId }: { wsId: string; jobId: string }) {
  const { t } = useT("training");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const job = useQuery(trainingJobOptions(wsId, jobId));
  const active = !job.data || !TERMINAL_STATUSES.has(job.data.status);
  const workers = useQuery(trainingWorkersOptions(wsId, active));
  const metrics = useQuery(trainingMetricsOptions(client, wsId, jobId, active));
  const logs = useQuery(trainingLogsOptions(client, wsId, jobId, active));
  const cancel = useTrainingJobAction(wsId, jobId);
  const task = job.data?.recipe?.task_type || job.data?.dataset_task_type;
  const series = useMemo(() => metricCatalog(task, metrics.data?.items ?? []), [task, metrics.data]);
  const back = <AppLink href={paths.training()} className="inline-flex items-center gap-1 text-label hover:underline">
    <ArrowLeft aria-hidden className="size-4" />{t($ => $.center.back)}
  </AppLink>;
  if (job.isPending) return <p role="status" className="p-6">{t($ => $.center.loading)}</p>;
  if (job.isError || !job.data) return <div className="space-y-3 p-6">{back}<p role="alert">{t($ => $.center.load_failed)}</p>
    <Button variant="outline" onClick={() => void job.refetch()}>{t($ => $.retry)}</Button>
  </div>;

  const currentJob = job.data;
  const result = currentJob.result;
  const recipe = currentJob.recipe;
  const reportUrl = safeReportUrl(result.report.report_url) || safeReportUrl(result.report.url);
  const recentLogs = logs.data?.items ?? [];
  const logLines = recentLogs.slice(-2000);
  const logsTruncated = Boolean(logs.data?.truncated) || recentLogs.length > logLines.length;

  return <div className="flex min-h-0 flex-1 flex-col"><CollectionPageHeader icon={Database} title={currentJob.title || t(($) => $.title)} actions={back} />
    <div className="space-y-5 overflow-auto p-4 md:p-6">
      <header className="flex flex-wrap items-center justify-between gap-3"><dl className="grid gap-x-5 gap-y-2 sm:grid-cols-4"><div><dt className="text-caption text-muted-foreground">{t(($) => $.status)}</dt><dd>{currentJob.status} · {currentJob.progress_current}/{currentJob.progress_total}</dd></div><div><dt className="text-caption text-muted-foreground">{t(($) => $.job_id)}</dt><dd>{currentJob.id}</dd></div><div><dt className="text-caption text-muted-foreground">{t(($) => $.dataset)}</dt><dd>{currentJob.dataset_name || currentJob.dataset_version_id}</dd></div><div><dt className="text-caption text-muted-foreground">{t(($) => $.model)}</dt><dd>{recipe?.model_spec || "—"}</dd></div></dl>
        {CANCELLABLE_STATUSES.has(currentJob.status) && !currentJob.pending_cancel_proposal && <Button variant="destructive" disabled={cancel.isPending} onClick={() => cancel.mutate({ action: "cancel", version: currentJob.version })}>{t(($) => $.cancel)}</Button>}
      </header>
      {currentJob.status === "proposed" || currentJob.pending_cancel_proposal ? <TrainingProposalCard key={currentJob.id} workspaceId={wsId} job={currentJob} /> : <p>{t(($) => $.model)} · {recipe?.model_spec || "—"} · {recipe?.task_type || "—"} · {workers.data?.items.find(worker => worker.id === currentJob.worker_id)?.node_name || (currentJob.worker_id ? currentJob.worker_id : t(($) => $.waiting_worker))}</p>}
      {currentJob.status === "queued" && <p role="status">{t(($) => $.waiting_worker)}</p>}
      {currentJob.status === "failed" && <p role="alert" className="rounded-md border border-destructive p-3">{errorText(currentJob, key => t(($) => $[key]))}</p>}
      <section className="space-y-2">
        <h2 className="text-title-sm font-medium">{t($ => $.metric)}</h2>
        {task === "yolo_seg" && <p className="text-caption text-muted-foreground">{t($ => $.metrics.merged)}</p>}
        <div className="grid gap-3 md:grid-cols-2">
          {series.map(({ key, values, conflictingNames }) => <div key={key} className="min-w-0">
            <MetricCurve label={task === "yolo_seg" && key.startsWith("map") ? "box " + key : key} values={values} />
            {conflictingNames.length > 0 && <p className="text-caption text-muted-foreground">
              {t($ => $.metrics.alias, { name: conflictingNames[0] })}
            </p>}
          </div>)}
        </div>
      </section>
      <section className="space-y-2"><h2 className="text-title-sm font-medium">{t(($) => $.logs)}</h2>{logsTruncated && <p role="status" className="text-caption text-muted-foreground">{t(($) => $.logs_truncated)}</p>}<div className="max-h-80 overflow-auto rounded-md bg-muted p-3"><pre className="whitespace-pre-wrap break-words text-caption">{logLines.map(line => `[${line.sequence}] ${line.level} ${line.stage} ${line.message}`).join("\n")}</pre></div></section>
      <section className="space-y-2"><h2 className="text-title-sm font-medium">{t(($) => $.artifacts)}</h2><p>{t(($) => $.best_model)} · {currentJob.status === "succeeded" && result.artifacts_complete && result.outputs.some(output => output.relative_path.endsWith("best.onnx")) ? t(($) => $.validated) : t(($) => $.validation_pending)}</p>
        {currentJob.output_asset_id && <AppLink className="underline" href={paths.assetDetail(currentJob.output_asset_id, currentJob.output_version_id ?? "")}>{t(($) => $.lineage)}</AppLink>}
        {reportUrl && <a className="ml-3 underline" href={reportUrl} target="_blank" rel="noopener noreferrer">{t(($) => $.report)}</a>}
        {result.outputs.length > 0 && <ul className="list-disc pl-5 text-caption">{result.outputs.map(output => <li key={`${output.relative_path}-${output.sha256}`}>{output.relative_path} · {output.role} · {output.size} B</li>)}</ul>}
        {result.report && <p className="text-caption">{String(result.report.protocol ?? "—")} · {String(result.report.device ?? "—")} · {result.evaluation_context}</p>}
        <dl className="grid gap-2 sm:grid-cols-3">{Object.entries(result.metrics).map(([key, value]) => <div key={key}><dt className="text-caption text-muted-foreground">{key}</dt><dd>{value}</dd></div>)}</dl>
      </section>
      {cancel.isError && <p role="alert" className="text-destructive">{errorMessage(cancel.error)}</p>}
    </div>
  </div>;
}
