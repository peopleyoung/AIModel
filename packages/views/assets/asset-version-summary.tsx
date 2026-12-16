"use client";

import { useQuery } from "@tanstack/react-query";
import { assetFilesSummaryOptions, type AssetDetail } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { useAssetLabels } from "./asset-controls";

export function formatAssetBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return idx === 0 ? `${Math.round(value)} ${units[idx]}` : `${value.toFixed(1)} ${units[idx]}`;
}

export function AssetVersionSummary({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const summary = useQuery(assetFilesSummaryOptions(wsId, detail.asset.id, detail.version.id));

  if (summary.isPending) {
    return (
      <section className="rounded-lg border p-4">
        <p role="status" className="text-caption text-muted-foreground">{t($ => $.loading)}</p>
      </section>
    );
  }

  if (summary.isError) {
    return (
      <section className="flex items-center gap-3 rounded-lg border p-4" role="alert">
        <span className="text-body">{t($ => $.error)}</span>
        <Button size="sm" variant="outline" onClick={() => summary.refetch()}>{t($ => $.retry)}</Button>
      </section>
    );
  }

  const data = summary.data;
  if (!data) return null;

  const stats: [string, string][] = [
    [t($ => $.file_summary.total_files), data.totalFiles.toLocaleString()],
    [t($ => $.file_summary.image_files), data.imageFiles.toLocaleString()],
    [t($ => $.file_summary.annotation_files), data.annotationFiles.toLocaleString()],
    [t($ => $.file_summary.total_size), formatAssetBytes(data.totalBytes)],
  ];

  return (
    <section className="space-y-3 rounded-lg border p-4" aria-label={t($ => $.file_summary.title)}>
      <h2 className="text-title-sm font-medium">{t($ => $.file_summary.title)}</h2>
      <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {stats.map(([title, value]) => (
          <div key={title} className="rounded-md bg-muted/40 px-3 py-2">
            <dt className="text-caption text-muted-foreground">{title}</dt>
            <dd className="mt-0.5 text-title-sm font-semibold tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
      {data.byVerification.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-caption">
          <span className="text-muted-foreground">{t($ => $.file_summary.by_verification)}:</span>
          {data.byVerification.map((bucket) => (
            <Badge key={bucket.key || "unknown"} variant="secondary" className="tabular-nums">
              {label(bucket.key || "unknown")} · {bucket.count.toLocaleString()}
            </Badge>
          ))}
        </div>
      )}
    </section>
  );
}
