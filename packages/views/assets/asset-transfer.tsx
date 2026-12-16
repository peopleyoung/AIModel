"use client";

import { useEffect, useRef, useState } from "react";
import { useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { safeRandomUUID } from "@multica/core/annotations";
import { assetKeys, prepareAssetUpload, runAssetUpload, AssetTransferError, type AssetDetail, type AssetStorage, type AssetUpload, type AssetTransferProgress } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogTrigger, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogFooter, DialogClose } from "@multica/ui/components/ui/dialog";
import { downloadURL } from "../platform/download-url";
import { useT } from "../i18n";
import { AssetField, useAssetError } from "./asset-controls";

export function AssetDownloadButton({ assetId, versionId, fileId }: { assetId: string; versionId: string; fileId: string }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const mutation = useMutation({ mutationFn: async () => {
    const grant = await api.mintAssetDownload(wsId, assetId, versionId, fileId);
    const url = resolvePublicFileUrl(grant.downloadPath);
    if (!url) throw new Error("Missing download URL");
    await downloadURL(url);
  }, gcTime: 0 });
  return <div className="space-y-1"><Button variant="outline" size="sm" disabled={mutation.isPending} aria-busy={mutation.isPending} onClick={() => mutation.mutate()}>{t($ => $.download)}</Button>
    {mutation.isError && <p role="alert" className="text-caption text-destructive">{t($ => $.download_failed)}</p>}
  </div>;
}
export function AssetUploadDialog({ detail, storage }: { detail: AssetDetail; storage: AssetStorage }) {
  const { t } = useT("assets");
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  return <Dialog open={open} onOpenChange={next => { if (!busy) setOpen(next); }}>
    <DialogTrigger render={<Button variant="outline" size="sm" />}>{t($ => $.upload)}</DialogTrigger>
    <DialogContent className="sm:max-w-xl" showCloseButton={!busy}>
      <DialogHeader><DialogTitle>{t($ => $.upload)}</DialogTitle><DialogDescription>{t($ => $.upload_shared)}</DialogDescription></DialogHeader>
      {open && <AssetUploadForm detail={detail} storage={storage} onBusy={setBusy} />}
    </DialogContent>
  </Dialog>;
}
function AssetUploadForm({ detail, storage, onBusy }: { detail: AssetDetail; storage: AssetStorage; onBusy: (busy: boolean) => void }) {
  const { t } = useT("assets");
  const errorLabel = useAssetError();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const [file, setFile] = useState<File | null>(null);
  const [batchFiles, setBatchFiles] = useState<File[]>([]);
  const [batchIndex, setBatchIndex] = useState(0);
  const [path, setPath] = useState("");
  const [role, setRole] = useState(detail.asset.kind === "model" ? "weights" : "data");
  const [upload, setUpload] = useState<AssetUpload | null>(null);
  const [progress, setProgress] = useState<AssetTransferProgress | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const [paused, setPaused] = useState(false);
  const controller = useRef<AbortController | null>(null);
  const clientToken = useRef<string | null>(null);
  useEffect(() => () => controller.current?.abort(), []);
  const uploads = useInfiniteQuery({ queryKey: [...assetKeys.detail(wsId, detail.asset.id, detail.version.id), "uploads"], initialPageParam: "",
    queryFn: ({ pageParam }) => api.listAssetUploads(wsId, detail.asset.id, detail.version.id, pageParam),
    getNextPageParam: page => page.nextCursor || undefined, refetchOnWindowFocus: true });
  const refresh = () => queryClient.invalidateQueries({ queryKey: assetKeys.all(wsId) });
  const cancel = useMutation({ mutationFn: async (id: string) => {
    await api.cancelAssetUpload(wsId, id);
    if (upload?.id === id) { controller.current?.abort(); setUpload(null); setProgress(null); clientToken.current = null; }
  }, onSuccess: refresh });
  async function start() {
    const queue = batchFiles.length > 1 ? batchFiles : file ? [file] : [];
    if (queue.length === 0 || busy) return;
    const control = new AbortController(); controller.current = control;
    setBusy(true); onBusy(true); setError(null); setPaused(false);
    try {
      let currentDetail = detail;
      for (let i = 0; i < queue.length; i++) {
        const nextFile = queue[i]!;
        setBatchIndex(i + 1);
        const relPath = queue.length === 1 ? path : (nextFile.webkitRelativePath || nextFile.name);
        const token = queue.length === 1 ? (clientToken.current ??= safeRandomUUID()) : safeRandomUUID();
        const intent = (queue.length === 1 ? upload : null) ?? await prepareAssetUpload({
          client: api, wsId, detail: currentDetail, file: nextFile, relativePath: relPath, role,
          clientToken: token, maxFileBytes: storage.maxFileBytes, signal: control.signal, onProgress: setProgress,
        });
        setUpload(intent);
        const result = await runAssetUpload({ client: api, wsId, upload: intent, file: nextFile, signal: control.signal, onProgress: setProgress });
        setUpload(result);
        if (i + 1 < queue.length) {
          const fresh = await api.getAsset(wsId, detail.asset.id, detail.version.id);
          if (fresh) currentDetail = fresh;
        }
      }
    } catch (e) {
      if (control.signal.aborted) setPaused(true); else setError(e);
    } finally {
      controller.current = null; setBusy(false); onBusy(false); await refresh();
    }
  }
  const errors = error instanceof AssetTransferError ? {
    file_mismatch: t($ => $.file_mismatch), stale: t($ => $.conflict), invalid: t($ => $.error), too_large: t($ => $.file_too_large),
  }[error.code] : error ? errorLabel(error) : "";
  const phases = { hashing: t($ => $.hashing), preparing: t($ => $.preparing), uploading: t($ => $.uploading), sealing: t($ => $.sealing), complete: t($ => $.upload_complete) };
  return <div className="space-y-4">
    <p className="text-caption text-muted-foreground">{t($ => $.max_file_bytes, { bytes: storage.maxFileBytes.toLocaleString() })}</p>
    <AssetField label={t($ => $.local_file)}>{id => <Input id={id} type="file" multiple disabled={busy || cancel.isPending} onChange={e => { const list = Array.from(e.target.files ?? []); const next = list[0] ?? null; setBatchFiles(list); setBatchIndex(0); setFile(next); setError(null); if (!upload && next) setPath(next.name); }} />}</AssetField>
    {batchFiles.length > 1 && <p className="text-caption text-muted-foreground">已选择 {batchFiles.length} 个文件{busy ? `（正在上传第 ${batchIndex}/${batchFiles.length} 个）` : ""}</p>}
    {!upload && <div className="grid gap-3 sm:grid-cols-2">
      <AssetField label={t($ => $.relative_path)}>{id => <Input id={id} value={path} disabled={busy} onChange={e => setPath(e.target.value)} />}</AssetField>
      <AssetField label={t($ => $.role)}>{id => <Input id={id} value={role} disabled={busy} onChange={e => setRole(e.target.value)} />}</AssetField>
    </div>}
    {upload && <p className="break-all text-caption">{t($ => $.upload_session)}: {upload.id}</p>}
    {progress && <div role="status" className="space-y-2 text-body" aria-live="polite">
      <p>{paused ? t($ => $.paused) : phases[progress.phase]}</p>
      <progress aria-label={phases[progress.phase]} className="w-full" max={Math.max(1, progress.total)} value={progress.phase === "complete" ? Math.max(1, progress.total) : progress.bytes} />
      <p className="text-caption tabular-nums">{progress.bytes.toLocaleString()} / {progress.total.toLocaleString()} B</p>
    </div>}
    {(errors || cancel.isError) && <p role="alert" className="text-body text-destructive">{errors || errorLabel(cancel.error)}</p>}
    {upload?.state !== "complete" && <p className="text-caption text-muted-foreground">{t($ => $.resume_help)}</p>}
    <DialogFooter>
      <DialogClose render={<Button variant="outline" disabled={busy || cancel.isPending} />}>{t($ => $.close)}</DialogClose>
      {busy ? <Button variant="outline" onClick={() => controller.current?.abort()}>{t($ => $.pause)}</Button> : upload?.state !== "complete" && <Button disabled={!file || (!upload && (!path || !role)) || cancel.isPending} onClick={() => void start()}>{upload ? t($ => $.resume) : t($ => $.start_upload)}</Button>}
    </DialogFooter>
    <section className="space-y-2 border-t pt-3"><h3 className="text-body font-medium">{t($ => $.resumable_uploads)}</h3>
      {uploads.isPending && <p role="status">{t($ => $.loading)}</p>}
      {uploads.isError && <p role="alert">{t($ => $.error)} <Button variant="outline" onClick={() => uploads.refetch()}>{t($ => $.retry)}</Button></p>}
      {uploads.isSuccess && !uploads.data.pages.some(p => p.items.some(item => !item.sourceKind)) && <p className="text-caption text-muted-foreground">{t($ => $.none)}</p>}
      {uploads.data?.pages.flatMap(p => p.items).filter(item => !item.sourceKind).map(item => <div key={item.id} className="space-y-2 rounded-md border p-3">
        <p className="break-all text-caption">{item.id} · {item.sizeBytes.toLocaleString()} B</p>
        <p className="text-caption">{t($ => $.expires_at)}: <time dateTime={item.expiresAt}>{new Date(item.expiresAt).toLocaleString()}</time></p>
        <div className="flex flex-wrap gap-2"><Button size="sm" variant="outline" disabled={busy || cancel.isPending || item.state === "unknown"} onClick={() => { setUpload(item); setFile(null); setProgress(null); setError(null); setPaused(false); }}>{t($ => $.select_resume)}</Button>
          <Button size="sm" variant="outline" disabled={busy || cancel.isPending} onClick={() => cancel.mutate(item.id)}>{t($ => $.cancel_upload)}</Button></div>
      </div>)}
      {uploads.hasNextPage && <Button variant="outline" disabled={uploads.isFetchingNextPage} onClick={() => uploads.fetchNextPage()}>{t($ => $.more)}</Button>}
      {upload && !busy && <Button size="sm" variant="outline" onClick={() => { setUpload(null); setFile(null); setProgress(null); setError(null); clientToken.current = null; }}>{t($ => $.new_upload)}</Button>}
    </section>
  </div>;
}
