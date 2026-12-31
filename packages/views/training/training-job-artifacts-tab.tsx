"use client";

import { displayText } from "../common/display-text";
import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { CheckCircle2, Clock, Download, ExternalLink, GitBranch } from "lucide-react";
import { api } from "@multica/core/api";
import type { TrainingJob } from "@multica/core/api/training-schemas";
import { assetFilesPageOptions, type AssetDetail, type AssetFile } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { trainingDatasetLabel } from "./training-display";
import { downloadURL } from "../platform/download-url";

const SHA256_RE = /^[a-f0-9]{64}$/i;
const BEST_ONNX_RE = /(?:^|\/)best\.onnx$/i;

// Only omit identifiers from the displayed snapshots. Downloads use the original metadata.
function snapshotField(key: string, value: unknown) {
  if (/(^|_)(id|digest|sha256)$/.test(key)) return undefined;
  if (typeof value === "string" && SHA256_RE.test(value)) return undefined;
  return value;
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

// Mirrors server-side ValidateTrainingArtifactReport requirements for best.onnx weights.
export function isBestOnnxValidated(job: TrainingJob): boolean {
  if (job.status !== "succeeded" || !job.result.artifacts_complete) return false;
  return job.result.outputs.some(
    output =>
      output.role === "weights" &&
      BEST_ONNX_RE.test(output.relative_path) &&
      output.size > 0 &&
      SHA256_RE.test(output.sha256),
  );
}

function formatExactBytes(value: number) {
  return `${value} B`;
}

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value < 0) return "—";
  if (value < 1024) return formatExactBytes(value);
  const units = ["KiB", "MiB", "GiB"];
  let current = value / 1024;
  let index = 0;
  while (current >= 1024 && index < units.length - 1) {
    current /= 1024;
    index += 1;
  }
  return `${current.toFixed(1)} ${units[index]}`;
}

function findMatchingAssetFile(
  files: AssetFile[],
  relativePath: string,
  sha256: string,
): AssetFile | undefined {
  return files.find(file => {
    if (file.relativePath !== relativePath) return false;
    if (sha256 && file.sha256 && file.sha256.toLowerCase() !== sha256.toLowerCase()) return false;
    return true;
  });
}

type OutputDownloadTarget = {
  key: string;
  relativePath: string;
  sha256: string;
  fileId?: string;
};

async function resolveAssetFileId(
  wsId: string,
  assetId: string,
  versionId: string,
  relativePath: string,
  sha256: string,
): Promise<string> {
  let cursor = "";
  for (let pageIndex = 0; pageIndex < 20; pageIndex += 1) {
    const page = await api.listAssetFiles(wsId, assetId, versionId, cursor, 100, {
      pathPrefix: relativePath,
    });
    const matched = findMatchingAssetFile(page.items, relativePath, sha256);
    if (matched) return matched.id;
    if (!page.nextCursor) break;
    cursor = page.nextCursor;
  }
  throw new Error("Matching asset file not found");
}

type ArtifactsTabProps = {
  wsId: string;
  job: TrainingJob;
  outputAssetDetail?: AssetDetail | null;
  onStartDownstreamIssue?: () => void;
};

export function TrainingJobArtifactsTab({
  wsId,
  job,
  outputAssetDetail,
  onStartDownstreamIssue,
}: ArtifactsTabProps) {
  const { t } = useT("training");
  const paths = useWorkspacePaths();
  const [downloadingKey, setDownloadingKey] = useState<string | null>(null);
  const [downloadError, setDownloadError] = useState(false);

  const outputAssetId = job.output_asset_id ?? "";
  const outputVersionId = job.output_version_id ?? "";
  const hasOutputAsset = Boolean(outputAssetId && outputVersionId);

  const assetFiles = useQuery({
    ...assetFilesPageOptions(wsId, outputAssetId, outputVersionId, {}, "", 100),
    enabled: Boolean(wsId && hasOutputAsset),
  });

  const downloadMutation = useMutation({
    gcTime: 0,
    mutationFn: async (target: OutputDownloadTarget) => {
      const fileId = target.fileId ?? await resolveAssetFileId(
        wsId,
        outputAssetId,
        outputVersionId,
        target.relativePath,
        target.sha256,
      );
      const grant = await api.mintAssetDownload(wsId, outputAssetId, outputVersionId, fileId);
      const url = resolvePublicFileUrl(grant.downloadPath);
      if (!url) throw new Error("Missing download URL");
      await downloadURL(url);
    },
    onMutate: target => {
      setDownloadingKey(target.key);
      setDownloadError(false);
    },
    onError: () => {
      setDownloadError(true);
    },
    onSettled: () => {
      setDownloadingKey(null);
    },
  });

  const validated = isBestOnnxValidated(job);
  const result = job.result;
  const reportUrl = safeReportUrl(result.report.report_url) || safeReportUrl(result.report.url);
  const reportEntries = useMemo(
    () => Object.entries(result.report).filter(([key, value]) =>
      !["report_url", "url", "status", "outputs", "device", "protocol"].includes(key) &&
      snapshotField(key, value) !== undefined,
    ),
    [result.report],
  );
  const assetFileItems = assetFiles.data?.items ?? [];
  const hasMoreAssetFiles = Boolean(assetFiles.data?.nextCursor);
  const archived = Boolean(outputAssetDetail?.asset.archivedAt);

  return (
    <div className="space-y-6">
      <section className="space-y-3 rounded-lg border bg-card p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-body font-medium">{t($ => $.artifact_view.validation)}</h3>
          <Badge variant={validated ? "secondary" : "outline"} className="gap-1">
            {validated ? <CheckCircle2 aria-hidden className="size-3.5" /> : <Clock aria-hidden className="size-3.5" />}
            {t($ => $.best_model)} · {validated ? t($ => $.validated) : t($ => $.validation_pending)}
          </Badge>
        </div>

        {assetFiles.isError && hasOutputAsset && (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-caption text-destructive">
            <span>{t($ => $.artifact_view.files_load_failed)}</span>
            <Button size="sm" variant="outline" onClick={() => void assetFiles.refetch()}>
              {t($ => $.retry)}
            </Button>
          </div>
        )}

        {downloadError && (
          <p role="alert" className="text-caption text-destructive">
            {t($ => $.artifact_view.download_failed)}
          </p>
        )}

        {result.outputs.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t($ => $.artifact_view.no_outputs)}</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-caption">
              <thead>
                <tr className="border-b text-muted-foreground">
                  <th className="py-2 pr-3 font-medium">{t($ => $.artifact_view.path)}</th>
                  <th className="py-2 pr-3 font-medium">{t($ => $.artifact_view.role)}</th>
                  <th className="py-2 pr-3 font-medium">{t($ => $.artifact_view.size)}</th>
                  <th className="py-2 font-medium text-right">{t($ => $.artifact_view.actions)}</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {result.outputs.map(output => {
                  const rowKey = `${output.relative_path}-${output.sha256}`;
                  const matchedFile = hasOutputAsset
                    ? findMatchingAssetFile(assetFileItems, output.relative_path, output.sha256)
                    : undefined;
                  const canDownload = Boolean(
                    matchedFile || (hasOutputAsset && hasMoreAssetFiles && output.relative_path),
                  );
                  const isDownloading = downloadingKey === rowKey;
                  return (
                    <tr key={rowKey}>
                      <td className="py-2 pr-3 font-mono">{displayText(output.relative_path)}</td>
                      <td className="py-2 pr-3">{output.role || "—"}</td>
                      <td className="py-2 pr-3 tabular-nums" title={formatExactBytes(output.size)}>
                        {formatBytes(output.size)}
                      </td>
                      <td className="py-2 text-right">
                        {canDownload ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={downloadMutation.isPending}
                            aria-busy={isDownloading}
                            aria-label={`${t($ => $.artifact_view.download)} ${displayText(output.relative_path)}`}
                            onClick={() => downloadMutation.mutate({
                              key: rowKey,
                              relativePath: output.relative_path,
                              sha256: output.sha256,
                              fileId: matchedFile?.id,
                            })}
                          >
                            <Download aria-hidden className="size-3.5" />
                            {isDownloading ? t($ => $.artifact_view.downloading) : t($ => $.artifact_view.download)}
                          </Button>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="space-y-3 rounded-lg border bg-card p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="flex items-center gap-1.5 text-body font-medium">
            <GitBranch aria-hidden className="size-4" />
            {t($ => $.artifact_view.lineage_title)}
          </h3>
          {job.output_asset_id && (
            <div className="flex flex-wrap items-center gap-2">
              <AppLink
                href={paths.assetDetail(job.output_asset_id, outputVersionId)}
                className="inline-flex items-center gap-1 text-label underline underline-offset-4"
              >
                {t($ => $.detail.open_model_asset)}
                <ExternalLink aria-hidden className="size-3.5" />
              </AppLink>
              {onStartDownstreamIssue && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!outputAssetDetail || archived}
                  onClick={onStartDownstreamIssue}
                >
                  {t($ => $.detail.create_downstream_issue)}
                </Button>
              )}
            </div>
          )}
        </div>

        {!job.output_asset_id ? (
          <p className="text-caption text-muted-foreground">{t($ => $.artifact_view.no_output_asset)}</p>
        ) : (
          <>
            <dl className="grid gap-3 text-caption sm:grid-cols-2">
              <div>
                <dt className="text-muted-foreground">{t($ => $.artifact_view.asset)}</dt>
                <dd className="truncate">{displayText(outputAssetDetail?.asset.name) || "—"}</dd>
              </div>
              <div>
                <dt className="text-muted-foreground">{t($ => $.artifact_view.version)}</dt>
                <dd className="truncate">{displayText(outputAssetDetail?.version.label) || "—"}</dd>
              </div>
              <div>
                <dt className="text-muted-foreground">{t($ => $.artifact_view.source_dataset)}</dt>
                <dd className="truncate">{displayText(trainingDatasetLabel(job))}</dd>
              </div>
            </dl>
            <p className="text-caption text-muted-foreground">
              {archived ? t($ => $.detail.asset_archived) : t($ => $.detail.downstream_issue_note)}
            </p>
          </>
        )}
      </section>

      <section className="space-y-3 rounded-lg border bg-card p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-body font-medium">{t($ => $.artifact_view.report_title)}</h3>
          {reportUrl && (
            <a
              className="text-label underline underline-offset-4"
              href={reportUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t($ => $.report)}
            </a>
          )}
        </div>

        <dl className="grid gap-3 text-caption sm:grid-cols-2 lg:grid-cols-3">
          <div>
            <dt className="text-muted-foreground">{t($ => $.artifact_view.protocol)}</dt>
            <dd>{displayText(String(result.report.protocol ?? "—"))}</dd>
          </div>
          <div>
            <dt className="text-muted-foreground">{t($ => $.artifact_view.device)}</dt>
            <dd>{displayText(String(result.report.device ?? "—"))}</dd>
          </div>
          {result.evaluation_context && !SHA256_RE.test(result.evaluation_context) && (
            <div>
              <dt className="text-muted-foreground">{t($ => $.artifact_view.evaluation_context)}</dt>
              <dd>{displayText(result.evaluation_context)}</dd>
            </div>
          )}
        </dl>

        {reportEntries.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t($ => $.artifact_view.report_empty)}</p>
        ) : (
          <pre className="max-h-64 overflow-auto rounded-md bg-muted/40 p-3 font-mono text-caption">
            {displayText(JSON.stringify(Object.fromEntries(reportEntries), snapshotField, 2))}
          </pre>
        )}
      </section>

      <section className="space-y-3 rounded-lg border bg-card p-4">
        <h3 className="text-body font-medium">{t($ => $.artifact_view.recipe_title)}</h3>
        <p className="text-caption text-muted-foreground">{t($ => $.artifact_view.recipe_readonly)}</p>
        {job.recipe ? (
          <pre className="max-h-72 overflow-auto rounded-md bg-muted/40 p-3 font-mono text-caption">
            {displayText(JSON.stringify(job.recipe, snapshotField, 2))}
          </pre>
        ) : (
          <p className="text-caption text-muted-foreground">{t($ => $.artifact_view.recipe_unavailable)}</p>
        )}
      </section>
    </div>
  );
}
