"use client";

import { displayText } from "../common/display-text";
import { useT } from "../i18n";
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Film, FolderOpen, GitMerge, Loader2, Sparkles, Wand2 } from "lucide-react";
import { api } from "@multica/core/api";
import { safeRandomUUID } from "@multica/core/annotations";
import { assetKeys, assetListOptions, type AssetDetail } from "@multica/core/assets";
import {
  dataProcessingJobOptions,
  dataProcessingJobsOptions,
  dataProcessingKeys,
  localEntriesOptions,
  type AugmentOp,
  type DataProcessingJob,
  type DatasetQualityReport,
  type MergePreviewResult,
  type VideoProbeResponse,
} from "@multica/core/data-processing";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { useNavigation } from "../navigation";

function JobProgressPanel({
  workspaceId,
  jobId,
  onDone,
}: {
  workspaceId: string;
  jobId: string;
  onDone?: () => void;
}) {
  const { t } = useT("assets");
  const client = useQueryClient();
  const paths = useWorkspacePaths();
  const nav = useNavigation();

  const jobQuery = useQuery({
    ...dataProcessingJobOptions(workspaceId, jobId),
    enabled: Boolean(workspaceId && jobId),
    refetchInterval: (q) => {
      const st = q.state.data?.status;
      if (!st || st === "queued" || st === "running") return 2000;
      return false;
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => api.cancelDataProcessingJob(workspaceId, jobId),
    onSuccess: () => void client.invalidateQueries({ queryKey: dataProcessingKeys.job(workspaceId, jobId) }),
  });

  const job = jobQuery.data;
  useEffect(() => {
    if (job?.status === "succeeded") {
      void client.invalidateQueries({ queryKey: assetKeys.all(workspaceId) });
    }
  }, [job?.status, client, workspaceId]);

  if (!job) return null;
  const active = job.status === "queued" || job.status === "running";
  const pct =
    job.progress_total > 0
      ? Math.min(100, Math.round((job.progress_current / job.progress_total) * 100))
      : 0;

  return (
    <div className="space-y-2 rounded-md border bg-muted/30 p-3 text-caption">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="flex items-center gap-1.5 font-medium text-foreground">
          {active && <Loader2 className="size-3.5 animate-spin text-primary" />}
          {t($ => $.processing.status)} {t($ => $.flow[job.status === "failed" ? "job_failed" : job.status])}
          {job.progress_stage ? ` · ${displayText(job.progress_stage)}` : ""}
        </span>
        {job.progress_total > 0 && (
          <span className="tabular-nums text-muted-foreground">
            {job.progress_current} / {job.progress_total} ({pct}%)
          </span>
        )}
      </div>
      {active && (
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
          <div
            className="h-full bg-primary transition-all"
            style={{ width: `${job.progress_total > 0 ? pct : 15}%` }}
          />
        </div>
      )}
      {job.status === "succeeded" && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-emerald-600 dark:text-emerald-400">
            {t($ => $.processing.output)} {String(job.report.output_images ?? job.report.extracted_frames ?? "-")} {t($ => $.processing.images)}
          </span>
          {job.result_asset_id && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => {
                onDone?.();
                nav.push(paths.assetDetail(job.result_asset_id!, job.result_version_id));
              }}
            >
              {t($ => $.processing.open_version)}
            </Button>
          )}
        </div>
      )}
      {job.status === "failed" && (
        <p role="alert" className="text-destructive">
          {t($ => $.processing.failed)} {displayText(job.error_message) || t($ => $.labeling.unknown_error)}
        </p>
      )}
      {active && (
        <div className="flex justify-end">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={cancelMutation.isPending}
            onClick={() => cancelMutation.mutate()}
          >
            {t($ => $.processing.cancel_task)}
          </Button>
        </div>
      )}
    </div>
  );
}

/**
 * Compact live status bar for active / recent dataset processing jobs on AssetsPage.
 */
export function DataProcessingJobsBanner() {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();

  const jobsQuery = useQuery({
    ...dataProcessingJobsOptions(wsId),
    refetchInterval: (q) => {
      const items = q.state.data ?? [];
      return items.some((j) => j.status === "queued" || j.status === "running") ? 2500 : false;
    },
  });

  const cancelMutation = useMutation({
    mutationFn: (jobId: string) => api.cancelDataProcessingJob(wsId, jobId),
    onSuccess: () => void client.invalidateQueries({ queryKey: dataProcessingKeys.all(wsId) }),
  });

  const activeJobs = (jobsQuery.data ?? []).filter(
    (j) => j.status === "queued" || j.status === "running",
  );
  if (activeJobs.length === 0) return null;

  return (
    <div className="mb-4 space-y-2 rounded-lg border bg-muted/30 p-3">
      <p className="text-caption font-medium text-foreground">{t($ => $.processing.background)}{activeJobs.length})</p>
      {activeJobs.map((job: DataProcessingJob) => {
        const pct =
          job.progress_total > 0
            ? Math.min(100, Math.round((job.progress_current / job.progress_total) * 100))
            : 0;
        return (
          <div key={job.id} className="space-y-1 rounded-md border bg-background p-2.5 text-caption">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="flex items-center gap-1.5 font-medium">
                <Loader2 className="size-3.5 animate-spin text-primary" />
                {displayText(job.title || job.suggested_name)}
                {job.progress_stage ? ` · ${displayText(job.progress_stage)}` : ""}
              </span>
              <div className="flex items-center gap-2">
                {job.progress_total > 0 && (
                  <span className="tabular-nums text-muted-foreground">
                    {job.progress_current}/{job.progress_total} ({pct}%)
                  </span>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={cancelMutation.isPending}
                  onClick={() => cancelMutation.mutate(job.id)}
                >
                  {t($ => $.processing.cancel)}
                </Button>
                {job.result_asset_id && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => nav.push(paths.assetDetail(job.result_asset_id!, job.result_version_id))}
                  >
                    {t($ => $.processing.view)}
                  </Button>
                )}
              </div>
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div
                className="h-full bg-primary transition-all"
                style={{ width: `${job.progress_total > 0 ? pct : 15}%` }}
              />
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function VideoExtractDialog() {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);

  const [sourceKind, setSourceKind] = useState<"upload" | "local">("upload");
  const [videoFile, setVideoFile] = useState<File | null>(null);
  const [uploadedAttachmentId, setUploadedAttachmentId] = useState("");
  const [uploadedFilename, setUploadedFilename] = useState("");

  const [rootIndex, setRootIndex] = useState(0);
  const [localPath, setLocalPath] = useState("");
  const [selectedLocalRelPath, setSelectedLocalRelPath] = useState("");

  const [mode, setMode] = useState<"interval_sec" | "fps" | "every_n_frames" | "uniform_count" | "scene_change">(
    "interval_sec",
  );
  const [modeValue, setModeValue] = useState("1");
  const [maxFrames, setMaxFrames] = useState("1000");
  const [maxSide, setMaxSide] = useState("1920");
  const [format, setFormat] = useState<"jpg" | "png">("jpg");
  const [suggestedName, setSuggestedName] = useState("");
  const [versionLabel, setVersionLabel] = useState("v1");
  const [probeResult, setProbeResult] = useState<VideoProbeResponse | null>(null);
  const [activeJobId, setActiveJobId] = useState("");

  const localQuery = useQuery({
    ...localEntriesOptions(wsId, rootIndex, localPath),
    enabled: open && sourceKind === "local",
  });

  const uploadMutation = useMutation({
    mutationFn: async (file: File) => api.uploadFile(file),
    onSuccess: (att) => {
      setUploadedAttachmentId(att.id);
      setUploadedFilename(att.filename);
      setProbeResult(null);
      if (!suggestedName) {
        setSuggestedName(`${att.filename.replace(/\.[^.]+$/, "")}-frames`);
      }
    },
  });

  const buildSourceRef = (): Record<string, unknown> | null => {
    if (sourceKind === "upload" && uploadedAttachmentId) {
      return { kind: "attachment", attachment_id: uploadedAttachmentId };
    }
    if (sourceKind === "local" && selectedLocalRelPath) {
      return { kind: "local_path", root_index: rootIndex, relative_path: selectedLocalRelPath };
    }
    return null;
  };

  const buildParams = (): Record<string, unknown> => ({
    mode,
    value: Number(modeValue) || 1,
    max_frames: Number(maxFrames) || 1000,
    max_side: Number(maxSide) || 0,
    format,
  });

  const probeMutation = useMutation({
    mutationFn: async () => {
      const source = buildSourceRef();
      if (!source) throw new Error("请先上传视频或选择服务器本地视频文件");
      return api.probeDataVideo(wsId, { source, params: buildParams() });
    },
    onSuccess: (res) => setProbeResult(res),
  });

  const createMutation = useMutation({
    mutationFn: async () => {
      const source = buildSourceRef();
      if (!source) throw new Error("请先上传视频或选择服务器本地视频文件");
      return api.createDataProcessingJob(wsId, {
        job_type: "extract_frames",
        title: `视频抽帧 · ${suggestedName || uploadedFilename || selectedLocalRelPath}`,
        source_refs: { video: source },
        params: buildParams(),
        suggested_name: suggestedName.trim() || "video-frames",
        suggested_version_label: versionLabel.trim() || "v1",
        operation_id: `extract_${safeRandomUUID().slice(0, 8)}`,
        auto_queue: true,
      });
    },
    onSuccess: (job) => {
      setActiveJobId(job.id);
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(wsId) });
    },
  });

  const parentLocalPath = useMemo(() => {
    if (!localPath) return "";
    const parts = localPath.split("/").filter(Boolean);
    parts.pop();
    return parts.join("/");
  }, [localPath]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Film className="mr-1.5 size-3.5" />
        {t($ => $.processing.frames)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t($ => $.processing.video)}</DialogTitle>
          <DialogDescription>
            {t($ => $.processing.video_hint)}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 text-body">
          <div className="flex gap-2">
            <Button
              type="button"
              size="sm"
              variant={sourceKind === "upload" ? "default" : "outline"}
              onClick={() => setSourceKind("upload")}
            >
              {t($ => $.processing.upload)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant={sourceKind === "local" ? "default" : "outline"}
              onClick={() => setSourceKind("local")}
            >
              <FolderOpen className="mr-1 size-3.5" />
              {t($ => $.processing.local)}
            </Button>
          </div>

          {sourceKind === "upload" ? (
            <div className="space-y-2 rounded-md border p-3 text-caption">
              <input
                type="file"
                accept="video/*,.mp4,.mov,.avi,.mkv,.webm"
                onChange={(e) => {
                  const f = e.target.files?.[0] ?? null;
                  setVideoFile(f);
                  if (f) uploadMutation.mutate(f);
                }}
              />
              {uploadMutation.isPending && (
                <p className="flex items-center gap-1.5 text-muted-foreground">
                  <Loader2 className="size-3.5 animate-spin" />
                  {t($ => $.processing.uploading)} {displayText(videoFile?.name)}…
                </p>
              )}
              {uploadedAttachmentId && (
                <p className="text-emerald-600 dark:text-emerald-400">
                  {t($ => $.processing.uploaded)} {displayText(uploadedFilename)}
                </p>
              )}
              {uploadMutation.isError && (
                <p role="alert" className="text-destructive">
                  {t($ => $.processing.upload_error)} {displayText(uploadMutation.error.message)}
                </p>
              )}
            </div>
          ) : (
            <div className="space-y-2 rounded-md border p-3 text-caption">
              {localQuery.isPending ? (
                <p className="text-muted-foreground">{t($ => $.processing.reading)}</p>
              ) : !localQuery.data?.enabled ? (
                <p className="text-muted-foreground">
                  {t($ => $.processing.disabled)}
                </p>
              ) : (
                <>
                  <div className="flex flex-wrap items-center gap-2">
                    <select
                      value={rootIndex}
                      onChange={(e) => {
                        setRootIndex(Number(e.target.value));
                        setLocalPath("");
                        setSelectedLocalRelPath("");
                      }}
                      className="rounded-md border bg-background px-2 py-1 text-caption"
                    >
                      {localQuery.data.roots.map((r) => (
                        <option key={r.index} value={r.index}>
                          {t($ => $.processing.root)} {r.index}: {displayText(r.label)}
                        </option>
                      ))}
                    </select>
                    {localPath && (
                      <Button type="button" size="sm" variant="ghost" onClick={() => setLocalPath(parentLocalPath)}>
                        {t($ => $.processing.up)}
                      </Button>
                    )}
                    <span className="truncate text-muted-foreground">/{localPath}</span>
                  </div>
                  <div className="max-h-40 divide-y overflow-y-auto rounded border">
                    {localQuery.data.entries.map((entry) => (
                      <button
                        key={entry.relative_path}
                        type="button"
                        className={`flex w-full items-center justify-between px-2.5 py-1.5 text-left hover:bg-accent/50 ${
                          selectedLocalRelPath === entry.relative_path ? "bg-accent font-medium" : ""
                        }`}
                        onClick={() => {
                          if (entry.is_dir) {
                            setLocalPath(entry.relative_path);
                          } else {
                            setSelectedLocalRelPath(entry.relative_path);
                            setProbeResult(null);
                            if (!suggestedName) {
                              setSuggestedName(`${entry.name.replace(/\.[^.]+$/, "")}-frames`);
                            }
                          }
                        }}
                      >
                        <span className="truncate">
                          {entry.is_dir ? "📁 " : "🎬 "}
                          {displayText(entry.name)}
                        </span>
                        <span className="shrink-0 text-muted-foreground">
                          {entry.is_dir ? "目录" : `${(entry.size_bytes / (1024 * 1024)).toFixed(1)} MB`}
                        </span>
                      </button>
                    ))}
                    {localQuery.data.entries.length === 0 && (
                      <p className="p-2 text-muted-foreground">{t($ => $.processing.empty_dir)}</p>
                    )}
                  </div>
                </>
              )}
            </div>
          )}

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.mode)}</span>
              <select
                value={mode}
                onChange={(e) => setMode(e.target.value as typeof mode)}
                className="w-full rounded-md border bg-background px-2 py-1.5 text-caption"
              >
                <option value="interval_sec">{t($ => $.processing.interval)}</option>
                <option value="fps">{t($ => $.processing.rate)}</option>
                <option value="every_n_frames">{t($ => $.processing.every)}</option>
                <option value="uniform_count">{t($ => $.processing.uniform)}</option>
                <option value="scene_change">{t($ => $.processing.scene)}</option>
              </select>
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.parameter)}</span>
              <Input value={modeValue} onChange={(e) => setModeValue(e.target.value)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.limit)}</span>
              <Input value={maxFrames} onChange={(e) => setMaxFrames(e.target.value)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.scale)}</span>
              <Input value={maxSide} onChange={(e) => setMaxSide(e.target.value)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.output_name)}</span>
              <Input
                value={suggestedName}
                onChange={(e) => setSuggestedName(e.target.value)}
                placeholder={t($ => $.processing.example)}
              />
            </label>
            <div className="grid grid-cols-2 gap-2">
              <label className="space-y-1 text-caption">
                <span>{t($ => $.processing.version_label)}</span>
                <Input value={versionLabel} onChange={(e) => setVersionLabel(e.target.value)} />
              </label>
              <label className="space-y-1 text-caption">
                <span>{t($ => $.processing.format)}</span>
                <select
                  value={format}
                  onChange={(e) => setFormat(e.target.value as "jpg" | "png")}
                  className="w-full rounded-md border bg-background px-2 py-1.5 text-caption"
                >
                  <option value="jpg">JPG</option>
                  <option value="png">PNG</option>
                </select>
              </label>
            </div>
          </div>

          {probeResult && (
            <div className="rounded-md border bg-muted/30 p-3 text-caption">
              <p className="font-medium text-foreground">{t($ => $.processing.probe)} {displayText(probeResult.filename)}</p>
              <p className="mt-1 text-muted-foreground">
                {t($ => $.processing.duration)} {probeResult.probe.duration_sec.toFixed(1)}{t($ => $.processing.resolution)} {probeResult.probe.width}×
                {probeResult.probe.height} · {probeResult.probe.fps.toFixed(1)} {t($ => $.processing.codec)}{" "}
                {probeResult.probe.codec} {t($ => $.processing.expected)} {probeResult.probe.estimated_output_frames} {t($ => $.processing.frame_unit)}
              </p>
            </div>
          )}

          {activeJobId && <JobProgressPanel workspaceId={wsId} jobId={activeJobId} onDone={() => setOpen(false)} />}

          {(probeMutation.isError || createMutation.isError) && (
            <p role="alert" className="text-caption text-destructive">
              {displayText((probeMutation.error ?? createMutation.error)?.message)}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={!buildSourceRef() || probeMutation.isPending}
            onClick={() => probeMutation.mutate()}
          >
            {probeMutation.isPending ? "探测中…" : "探测视频"}
          </Button>
          <Button
            type="button"
            disabled={!buildSourceRef() || createMutation.isPending}
            onClick={() => createMutation.mutate()}
          >
            {createMutation.isPending ? "正在提交…" : "开始抽帧"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DatasetMergeDialog() {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);

  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const [dedupByHash, setDedupByHash] = useState(true);
  const [pathConflict, setPathConflict] = useState<"prefix_source" | "suffix_index">("prefix_source");
  const [labelMode, setLabelMode] = useState<"by_name" | "keep_separate">("by_name");
  const [dupAnnPolicy, setDupAnnPolicy] = useState<"keep_first" | "union">("keep_first");
  const [suggestedName, setSuggestedName] = useState("merged-dataset");
  const [versionLabel, setVersionLabel] = useState("v1");
  const [preview, setPreview] = useState<MergePreviewResult | null>(null);
  const [activeJobId, setActiveJobId] = useState("");

  const datasetsQuery = useQuery({
    ...assetListOptions(wsId, { kind: "dataset", publication: "published" }, ""),
    enabled: open && Boolean(wsId),
  });

  const sourcesPayload = useMemo(
    () =>
      selectedKeys.map((k) => {
        const [asset_id = "", version_id = ""] = k.split(":");
        return { asset_id, version_id };
      }),
    [selectedKeys],
  );

  const toggleKey = (key: string) => {
    setPreview(null);
    setSelectedKeys((prev) => (prev.includes(key) ? prev.filter((x) => x !== key) : [...prev, key]));
  };

  const buildParams = () => ({
    dedup_by_hash: dedupByHash,
    path_conflict: pathConflict,
    label_merge: { mode: labelMode },
    duplicate_annotation_policy: dupAnnPolicy,
  });

  const previewMutation = useMutation({
    mutationFn: () => api.previewDatasetMerge(wsId, { sources: sourcesPayload, options: buildParams() }),
    onSuccess: (res) => setPreview(res),
  });

  const createMutation = useMutation({
    mutationFn: () =>
      api.createDataProcessingJob(wsId, {
        job_type: "merge",
        title: `合并 ${sourcesPayload.length} 个数据集 -> ${suggestedName}`,
        source_refs: { sources: sourcesPayload },
        params: buildParams(),
        suggested_name: suggestedName.trim() || "merged-dataset",
        suggested_version_label: versionLabel.trim() || "v1",
        operation_id: `merge_${safeRandomUUID().slice(0, 8)}`,
        auto_queue: true,
      }),
    onSuccess: (job) => {
      setActiveJobId(job.id);
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(wsId) });
    },
  });

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <GitMerge className="mr-1.5 size-3.5" />
        {t($ => $.processing.merge)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t($ => $.processing.merge_title)}</DialogTitle>
          <DialogDescription>
            {t($ => $.flow.merge)}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 text-body">
          <div className="max-h-44 space-y-1 overflow-y-auto rounded-md border p-2 text-caption">
            {datasetsQuery.isPending ? (
              <p className="p-2 text-muted-foreground">{t($ => $.processing.loading)}</p>
            ) : (datasetsQuery.data?.items ?? []).length === 0 ? (
              <p className="p-2 text-muted-foreground">{t($ => $.processing.no_data)}</p>
            ) : (
              (datasetsQuery.data?.items ?? []).map(({ asset, version }) => {
                const key = `${asset.id}:${version.id}`;
                const checked = selectedKeys.includes(key);
                return (
                  <label
                    key={key}
                    className={`flex cursor-pointer items-center justify-between gap-2 rounded px-2 py-1.5 hover:bg-accent/50 ${
                      checked ? "bg-accent/40 font-medium" : ""
                    }`}
                  >
                    <span className="flex items-center gap-2 truncate">
                      <input type="checkbox" checked={checked} onChange={() => toggleKey(key)} />
                      <span className="truncate">
                        {displayText(asset.name)} ({displayText(version.label)})
                      </span>
                    </span>
                    <span className="shrink-0 text-muted-foreground">
                      {version.metadata.sampleCount ?? "?"} {t($ => $.processing.image_unit)}
                    </span>
                  </label>
                );
              })
            )}
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.new_name)}</span>
              <Input value={suggestedName} onChange={(e) => setSuggestedName(e.target.value)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.version_label)}</span>
              <Input value={versionLabel} onChange={(e) => setVersionLabel(e.target.value)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.labels_strategy)}</span>
              <select
                value={labelMode}
                onChange={(e) => setLabelMode(e.target.value as typeof labelMode)}
                className="w-full rounded-md border bg-background px-2 py-1.5 text-caption"
              >
                <option value="by_name">{t($ => $.processing.by_name)}</option>
                <option value="keep_separate">{t($ => $.processing.prefix)}</option>
              </select>
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.paths)}</span>
              <select
                value={pathConflict}
                onChange={(e) => setPathConflict(e.target.value as typeof pathConflict)}
                className="w-full rounded-md border bg-background px-2 py-1.5 text-caption"
              >
                <option value="prefix_source">{t($ => $.processing.subdir)}</option>
                <option value="suffix_index">{t($ => $.processing.suffix)}</option>
              </select>
            </label>
            <label className="flex items-center gap-2 text-caption">
              <input
                type="checkbox"
                checked={dedupByHash}
                onChange={(e) => setDedupByHash(e.target.checked)}
              />
              {t($ => $.flow.duplicates)}
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.duplicate_labels)}</span>
              <select
                value={dupAnnPolicy}
                onChange={(e) => setDupAnnPolicy(e.target.value as typeof dupAnnPolicy)}
                className="w-full rounded-md border bg-background px-2 py-1.5 text-caption"
              >
                <option value="keep_first">{t($ => $.processing.first)}</option>
                <option value="union">{t($ => $.processing.union)}</option>
              </select>
            </label>
          </div>

          {preview && (
            <div className="rounded-md border bg-muted/30 p-3 text-caption">
              <p className="font-medium text-foreground">
                {t($ => $.processing.preview)} {preview.total_source_images} {t($ => $.processing.to_output)} {preview.output_images} {t($ => $.processing.removed)}{" "}
                {preview.deduped_images} {t($ => $.processing.renamed)} {preview.path_conflicts} {t($ => $.processing.image_unit)}
              </p>
              <p className="mt-1 text-muted-foreground">
                {t($ => $.processing.merged)}{preview.merged_categories.length}{t($ => $.processing.close)} {displayText(preview.merged_categories.join(", ")) || t($ => $.labeling.no_coco)}
                {preview.total_annotations > 0 ? ` · 共 ${preview.total_annotations} 条注解` : ""}
              </p>
            </div>
          )}

          {activeJobId && <JobProgressPanel workspaceId={wsId} jobId={activeJobId} onDone={() => setOpen(false)} />}

          {(previewMutation.isError || createMutation.isError) && (
            <p role="alert" className="text-caption text-destructive">
              {displayText((previewMutation.error ?? createMutation.error)?.message)}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={sourcesPayload.length < 2 || previewMutation.isPending}
            onClick={() => previewMutation.mutate()}
          >
            {previewMutation.isPending ? "预览中…" : "预览合并结果"}
          </Button>
          <Button
            type="button"
            disabled={sourcesPayload.length < 2 || createMutation.isPending}
            onClick={() => createMutation.mutate()}
          >
            {createMutation.isPending ? "正在提交…" : "开始合并"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

const ALL_AUG_OPS: { key: AugmentOp; label: string; group: "geom" | "photo" }[] = [
  { key: "horizontal_flip", label: "水平翻转", group: "geom" },
  { key: "vertical_flip", label: "垂直翻转", group: "geom" },
  { key: "rotate_90", label: "顺时针 90°", group: "geom" },
  { key: "rotate_180", label: "旋转 180°", group: "geom" },
  { key: "rotate_270", label: "顺时针 270°", group: "geom" },
  { key: "brightness", label: "亮度调整", group: "photo" },
  { key: "contrast", label: "对比度调整", group: "photo" },
  { key: "gamma", label: "伽马调整", group: "photo" },
];

export function DatasetAugmentDialog({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);

  const [multiplier, setMultiplier] = useState(2);
  const [ops, setOps] = useState<AugmentOp[]>(["horizontal_flip", "rotate_90", "brightness", "contrast"]);
  const [includeOriginal, setIncludeOriginal] = useState(true);
  const [preserveApproved, setPreserveApproved] = useState(detail.version.reviewStatus === "approved");
  const [versionLabel, setVersionLabel] = useState(`${detail.version.label}-aug-2x`);
  const [activeJobId, setActiveJobId] = useState("");

  const sourceCount = detail.version.metadata.sampleCount ?? 0;
  const estOutput = sourceCount > 0 ? Math.ceil(sourceCount * multiplier) : 0;

  const toggleOp = (op: AugmentOp) => {
    setOps((prev) => (prev.includes(op) ? prev.filter((x) => x !== op) : [...prev, op]));
  };

  const createMutation = useMutation({
    mutationFn: () =>
      api.createDataProcessingJob(wsId, {
        job_type: "augment",
        title: `数据增强 (${multiplier}x) · ${detail.asset.name}`,
        source_refs: { asset_id: detail.asset.id, version_id: detail.version.id },
        target_asset_id: detail.asset.id,
        params: {
          multiplier,
          include_original: includeOriginal,
          operations: ops,
          brightness_range: [0.8, 1.2],
          contrast_range: [0.8, 1.2],
          gamma_range: [0.8, 1.25],
          preserve_approved_review: preserveApproved,
        },
        suggested_name: detail.asset.name,
        suggested_version_label: versionLabel.trim() || `${detail.version.label}-aug`,
        operation_id: `augment_${detail.version.id}_${safeRandomUUID().slice(0, 8)}`,
        auto_queue: true,
      }),
    onSuccess: (job) => {
      setActiveJobId(job.id);
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(wsId) });
    },
  });

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Wand2 className="mr-1.5 size-3.5" />
        {t($ => $.processing.augment)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t($ => $.processing.augment_title)}</DialogTitle>
          <DialogDescription>
            {t($ => $.processing.augment_hint)}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 text-body">
          <div className="space-y-2">
            <span className="text-caption font-medium">{t($ => $.processing.factor)}</span>
            <div className="flex flex-wrap items-center gap-2">
              {[1.5, 2, 3, 4, 5].map((m) => (
                <Button
                  key={m}
                  type="button"
                  size="sm"
                  variant={multiplier === m ? "default" : "outline"}
                  onClick={() => {
                    setMultiplier(m);
                    setVersionLabel(`${detail.version.label}-aug-${m}x`);
                  }}
                >
                  {m}×
                </Button>
              ))}
              <Input
                type="number"
                min={1.1}
                max={10}
                step={0.1}
                value={multiplier}
                onChange={(e) => setMultiplier(Number(e.target.value) || 2)}
                className="w-24"
              />
            </div>
            {sourceCount > 0 && (
              <p className={`text-caption ${estOutput > 20000 ? "text-destructive" : "text-muted-foreground"}`}>
                {t($ => $.processing.estimate)} {estOutput.toLocaleString()} {t($ => $.processing.source)} {sourceCount.toLocaleString()} {t($ => $.processing.images_end)}
                {estOutput > 20000 ? " · 已超过 20,000 张上限，请降低倍数" : ""}
              </p>
            )}
          </div>

          <div className="space-y-2">
            <span className="text-caption font-medium">{t($ => $.processing.transforms)}</span>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {ALL_AUG_OPS.map((op) => (
                <label
                  key={op.key}
                  className={`flex cursor-pointer items-center gap-1.5 rounded border px-2 py-1.5 text-caption ${
                    ops.includes(op.key) ? "border-primary bg-accent/40 font-medium" : ""
                  }`}
                >
                  <input
                    type="checkbox"
                    checked={ops.includes(op.key)}
                    onChange={() => toggleOp(op.key)}
                  />
                  {op.label}
                </label>
              ))}
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.new_version)}</span>
              <Input value={versionLabel} onChange={(e) => setVersionLabel(e.target.value)} />
            </label>
            <div className="flex flex-col justify-end gap-1.5 text-caption">
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={includeOriginal}
                  onChange={(e) => setIncludeOriginal(e.target.checked)}
                />
                {t($ => $.processing.originals)}
              </label>
              {detail.version.reviewStatus === "approved" && (
                <label className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={preserveApproved}
                    onChange={(e) => setPreserveApproved(e.target.checked)}
                  />
                  {t($ => $.processing.inherit)}
                </label>
              )}
            </div>
          </div>

          {activeJobId && <JobProgressPanel workspaceId={wsId} jobId={activeJobId} onDone={() => setOpen(false)} />}

          {createMutation.isError && (
            <p role="alert" className="text-caption text-destructive">
              {displayText(createMutation.error.message)}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            disabled={ops.length === 0 || multiplier < 1.1 || multiplier > 10 || estOutput > 20000 || createMutation.isPending}
            onClick={() => createMutation.mutate()}
          >
            {createMutation.isPending ? "正在提交…" : "开始增强"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DatasetCleanDialog({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const [open, setOpen] = useState(false);

  const [minWidth, setMinWidth] = useState(64);
  const [minHeight, setMinHeight] = useState(64);
  const [blurThreshold, setBlurThreshold] = useState(35);
  const [hammingThreshold, setHammingThreshold] = useState(4);

  const [removeCorrupt, setRemoveCorrupt] = useState(true);
  const [removeSmall, setRemoveSmall] = useState(true);
  const [removeBlur, setRemoveBlur] = useState(false);
  const [removeExposure, setRemoveExposure] = useState(false);
  const [removeExactDup, setRemoveExactDup] = useState(true);
  const [removeNearDup, setRemoveNearDup] = useState(true);
  const [removeUnannotated, setRemoveUnannotated] = useState(false);
  const [clipOob, setClipOob] = useState(true);
  const [versionLabel, setVersionLabel] = useState(`${detail.version.label}-clean`);

  const [report, setReport] = useState<DatasetQualityReport | null>(null);
  const [activeJobId, setActiveJobId] = useState("");

  const analyzeParams = () => ({
    min_width: minWidth,
    min_height: minHeight,
    blur_threshold: blurThreshold,
    hamming_threshold: hammingThreshold,
  });

  const analyzeMutation = useMutation({
    mutationFn: () =>
      api.analyzeDatasetQuality(wsId, {
        asset_id: detail.asset.id,
        version_id: detail.version.id,
        params: analyzeParams(),
      }),
    onSuccess: (res) => setReport(res),
  });

  const cleanMutation = useMutation({
    mutationFn: () =>
      api.createDataProcessingJob(wsId, {
        job_type: "clean",
        title: `数据清洗去重 · ${detail.asset.name}`,
        source_refs: { asset_id: detail.asset.id, version_id: detail.version.id },
        target_asset_id: detail.asset.id,
        params: {
          ...analyzeParams(),
          remove_corrupt: removeCorrupt,
          remove_small: removeSmall,
          remove_blur: removeBlur,
          remove_exposure_outliers: removeExposure,
          remove_exact_duplicates: removeExactDup,
          remove_near_duplicates: removeNearDup,
          remove_unannotated: removeUnannotated,
          clip_out_of_bounds_annotations: clipOob,
        },
        suggested_name: detail.asset.name,
        suggested_version_label: versionLabel.trim() || `${detail.version.label}-clean`,
        operation_id: `clean_${detail.version.id}_${safeRandomUUID().slice(0, 8)}`,
        auto_queue: true,
      }),
    onSuccess: (job) => {
      setActiveJobId(job.id);
      void client.invalidateQueries({ queryKey: dataProcessingKeys.all(wsId) });
    },
  });

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Sparkles className="mr-1.5 size-3.5" />
        {t($ => $.processing.clean)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t($ => $.processing.clean_title)}</DialogTitle>
          <DialogDescription>
            {t($ => $.flow.clean)}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 text-body">
          <div className="grid gap-3 sm:grid-cols-4">
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.width)}</span>
              <Input type="number" value={minWidth} onChange={(e) => setMinWidth(Number(e.target.value) || 0)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.height)}</span>
              <Input type="number" value={minHeight} onChange={(e) => setMinHeight(Number(e.target.value) || 0)} />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.blur)}</span>
              <Input
                type="number"
                value={blurThreshold}
                onChange={(e) => setBlurThreshold(Number(e.target.value) || 0)}
              />
            </label>
            <label className="space-y-1 text-caption">
              <span>{t($ => $.processing.distance)}</span>
              <Input
                type="number"
                min={0}
                max={16}
                value={hammingThreshold}
                onChange={(e) => setHammingThreshold(Number(e.target.value) || 0)}
              />
            </label>
          </div>

          {report && (
            <div className="space-y-2 rounded-md border bg-muted/30 p-3 text-caption">
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                <div>{t($ => $.processing.total)}<strong>{report.total_images}</strong></div>
                <div>{t($ => $.processing.corrupt)}<strong>{report.corrupt_count}</strong></div>
                <div>{t($ => $.processing.small)}<strong>{report.small_count}</strong></div>
                <div>{t($ => $.processing.blurry)}<strong>{report.blur_count}</strong></div>
                <div>{t($ => $.processing.exposure)}<strong>{report.exposure_outlier_count}</strong></div>
                <div>{t($ => $.processing.identical)}<strong>{report.exact_dup_count}</strong></div>
                <div>{t($ => $.processing.similar)}<strong>{report.near_dup_count}</strong> ({report.near_dup_group_count} {t($ => $.processing.groups)}</div>
                <div>{t($ => $.processing.bounds)}<strong>{report.out_of_bounds_ann_count}</strong></div>
              </div>
              {report.sample_issues.length > 0 && (
                <div className="max-h-28 overflow-y-auto rounded border bg-background p-2">
                  {report.sample_issues.slice(0, 12).map((item) => (
                    <div key={item.file_id + item.relative_path} className="flex justify-between gap-2 py-0.5">
                      <span className="truncate">{item.relative_path}</span>
                      <span className="shrink-0 text-muted-foreground">{item.reasons.join(", ")}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          <div className="grid grid-cols-2 gap-2 text-caption sm:grid-cols-4">
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeCorrupt} onChange={(e) => setRemoveCorrupt(e.target.checked)} />
              {t($ => $.processing.drop_corrupt)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeSmall} onChange={(e) => setRemoveSmall(e.target.checked)} />
              {t($ => $.processing.drop_small)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeExactDup} onChange={(e) => setRemoveExactDup(e.target.checked)} />
              {t($ => $.processing.exact)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeNearDup} onChange={(e) => setRemoveNearDup(e.target.checked)} />
              {t($ => $.processing.near)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeBlur} onChange={(e) => setRemoveBlur(e.target.checked)} />
              {t($ => $.processing.drop_blurry)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={removeExposure} onChange={(e) => setRemoveExposure(e.target.checked)} />
              {t($ => $.processing.drop_exposure)}
            </label>
            <label className="flex items-center gap-1.5">
              <input
                type="checkbox"
                checked={removeUnannotated}
                onChange={(e) => setRemoveUnannotated(e.target.checked)}
              />
              {t($ => $.processing.drop_unmarked)}
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={clipOob} onChange={(e) => setClipOob(e.target.checked)} />
              {t($ => $.processing.clip)}
            </label>
          </div>

          <label className="block max-w-xs space-y-1 text-caption">
            <span>{t($ => $.processing.output_version)}</span>
            <Input value={versionLabel} onChange={(e) => setVersionLabel(e.target.value)} />
          </label>

          {activeJobId && <JobProgressPanel workspaceId={wsId} jobId={activeJobId} onDone={() => setOpen(false)} />}

          {(analyzeMutation.isError || cleanMutation.isError) && (
            <p role="alert" className="text-caption text-destructive">
              {displayText((analyzeMutation.error ?? cleanMutation.error)?.message)}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={analyzeMutation.isPending}
            onClick={() => analyzeMutation.mutate()}
          >
            {analyzeMutation.isPending ? "正在扫描质检…" : "执行质检扫描"}
          </Button>
          <Button
            type="button"
            disabled={cleanMutation.isPending}
            onClick={() => cleanMutation.mutate()}
          >
            {cleanMutation.isPending ? "正在提交…" : "执行清洗并产出新版本"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
