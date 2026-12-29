"use client";

import { useMemo } from "react";
import type { TrainingJob, TrainingMetric } from "@multica/core/api/training-schemas";
import { useT } from "../i18n";
import { metricCatalog } from "./training-metric-catalog";

export function formatMetricValue(value: number): string {
  if (!Number.isFinite(value)) return "—";
  const abs = Math.abs(value);
  if (abs === 0) return "0";
  if (abs < 0.001 || abs >= 10000) return value.toExponential(2);
  if (abs < 0.01) return value.toFixed(5);
  return Number(value.toFixed(4)).toString();
}

export function computeYBounds(values: number[]): { min: number; max: number } {
  const finite = values.filter(Number.isFinite);
  if (!finite.length) return { min: 0, max: 1 };
  let dataMin = finite[0]!;
  let dataMax = finite[0]!;
  for (const value of finite) {
    if (value < dataMin) dataMin = value;
    if (value > dataMax) dataMax = value;
  }
  if (dataMin === dataMax) {
    if (dataMin === 0) return { min: 0, max: 1 };
    const pad = Math.abs(dataMin) * 0.1 || 0.1;
    return {
      min: dataMin >= 0 ? Math.max(0, dataMin - pad) : dataMin - pad,
      max: dataMax + pad,
    };
  }
  const pad = (dataMax - dataMin) * 0.05;
  return {
    min: dataMin >= 0 ? Math.max(0, dataMin - pad) : dataMin - pad,
    max: dataMax + pad,
  };
}

export function MetricCurve({ label, values }: { label: string; values: TrainingMetric[] }) {
  const { t } = useT("training");
  const points = values.map((point, index, all) => ({
    x: all.length < 2 ? 150 : (index / (all.length - 1)) * 300,
    y: point.metric_value,
  }));
  const { min, max } = computeYBounds(points.map(point => point.y));
  const range = max - min || 1;
  const coordinates = points.map(point => ({
    x: point.x,
    y: 96 - ((point.y - min) / range) * 88,
  }));
  const path = coordinates
    .map((point, index) => `${index ? "L" : "M"}${point.x.toFixed(1)},${point.y.toFixed(1)}`)
    .join(" ");
  const latest = values.at(-1)?.metric_value;

  return (
    <figure className="rounded-md border bg-card p-3">
      <figcaption className="flex flex-wrap items-baseline justify-between gap-2 break-all text-caption">
        <span className="font-medium text-foreground">{label}</span>
        <span className="font-mono tabular-nums text-foreground">
          {latest !== undefined ? formatMetricValue(latest) : "—"}
        </span>
      </figcaption>
      {!points.length ? (
        <p className="grid h-24 place-items-center text-caption text-muted-foreground">
          {t($ => $.metrics.empty)}
        </p>
      ) : (
        <>
          <svg
            viewBox="0 0 300 100"
            role="img"
            aria-label={label}
            className="mt-1 h-24 w-full"
          >
            {path && <path d={path} fill="none" stroke="currentColor" strokeWidth="2" />}
            {coordinates.length === 1 && coordinates[0] && (
              <circle cx={coordinates[0].x} cy={coordinates[0].y} r="3" fill="currentColor" />
            )}
          </svg>
          <p className="mt-1 text-caption tabular-nums text-muted-foreground">
            {t($ => $.metrics.range, { min: formatMetricValue(min), max: formatMetricValue(max) })}
          </p>
        </>
      )}
    </figure>
  );
}

type MetricsTabProps = {
  job: TrainingJob;
  metrics: TrainingMetric[];
};

export function TrainingJobMetricsTab({ job, metrics }: MetricsTabProps) {
  const { t } = useT("training");
  const task = job.recipe?.task_type || job.dataset_task_type;
  const series = useMemo(() => metricCatalog(task, metrics), [task, metrics]);
  const summaryEntries = useMemo<Array<[string, number]>>(() => {
    const entries: Array<[string, number]> = [];
    for (const [key, value] of Object.entries(job.result.metrics)) {
      if (Number.isFinite(value)) entries.push([key, value]);
    }
    if (entries.length > 0) return entries;
    const derived: Array<[string, number]> = [];
    for (const item of series) {
      const latest = item.values.at(-1)?.metric_value;
      if (latest !== undefined && Number.isFinite(latest)) {
        derived.push([item.key, latest]);
      }
    }
    return derived;
  }, [job.result.metrics, series]);

  return (
    <section className="space-y-4">
      {summaryEntries.length > 0 && (
        <div className="space-y-2">
          <h3 className="text-label font-medium text-muted-foreground">{t($ => $.metrics.summary)}</h3>
          <dl className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
            {summaryEntries.map(([key, value]) => (
              <div key={key} className="rounded-md border bg-muted/20 p-2.5">
                <dt className="truncate text-caption text-muted-foreground">{key}</dt>
                <dd className="mt-0.5 font-mono text-title-sm font-semibold tabular-nums">
                  {formatMetricValue(value)}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      )}

      {task === "yolo_seg" && (
        <p className="text-caption text-muted-foreground">{t($ => $.metrics.merged)}</p>
      )}

      <div className="grid gap-3 md:grid-cols-2">
        {series.map(({ key, values, conflictingNames }) => (
          <div key={key} className="min-w-0 space-y-1">
            <MetricCurve
              label={task === "yolo_seg" && key.startsWith("map") ? `box ${key}` : key}
              values={values}
            />
            {conflictingNames.length > 0 && (
              <p className="text-caption text-muted-foreground">
                {t($ => $.metrics.alias, { name: conflictingNames[0] })}
              </p>
            )}
          </div>
        ))}
      </div>
    </section>
  );
}
