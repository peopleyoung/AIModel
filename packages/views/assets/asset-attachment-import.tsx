"use client";

import { useEffect, useRef, useState } from "react";
import { useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { safeRandomUUID } from "@multica/core/annotations";
import { assetKeys, reserveDeclaredAssetUpload, loadAssetFileDeclarations, AssetTransferError, type AssetAttachmentPreview, type AssetDetail, type AssetStorage, type AssetUpload } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogTrigger, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogFooter, DialogClose } from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import { AssetField, useAssetError } from "./asset-controls";

export function AssetAttachmentImportDialog({ detail, storage }: { detail: AssetDetail; storage: AssetStorage }) {
  const { t } = useT("assets");
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  return <Dialog open={open} onOpenChange={next => { if (!busy) setOpen(next); }}>
    <DialogTrigger render={<Button variant="outline" size="sm" />}>{t($ => $.import_attachment)}</DialogTrigger>
    <DialogContent className="sm:max-w-xl" showCloseButton={!busy}>
      <DialogHeader><DialogTitle>{t($ => $.import_attachment)}</DialogTitle><DialogDescription>{t($ => $.import_attachment_help)}</DialogDescription></DialogHeader>
      {open && <AttachmentImportForm detail={detail} storage={storage} onBusy={setBusy} />}
    </DialogContent>
  </Dialog>;
}
function AttachmentImportForm({ detail, storage, onBusy }: { detail: AssetDetail; storage: AssetStorage; onBusy: (busy: boolean) => void }) {
  const { t } = useT("assets");
  const errorLabel = useAssetError();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const [source, setSource] = useState("");
  const [relativePath, setRelativePath] = useState("");
  const [role, setRole] = useState(detail.asset.kind === "model" ? "weights" : "data");
  const [preview, setPreview] = useState<AssetAttachmentPreview | null>(null);
  const [upload, setUpload] = useState<AssetUpload | null>(null);
  const [complete, setComplete] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const control = useRef<AbortController | null>(null);
  const token = useRef<string | null>(null);
  useEffect(() => () => control.current?.abort(), []);
  const uploads = useInfiniteQuery({ queryKey: [...assetKeys.detail(wsId, detail.asset.id, detail.version.id), "uploads"], initialPageParam: "",
    queryFn: ({ pageParam }) => api.listAssetUploads(wsId, detail.asset.id, detail.version.id, pageParam), getNextPageParam: p => p.nextCursor || undefined });
  const refresh = () => queryClient.invalidateQueries({ queryKey: assetKeys.all(wsId) });
  const cancel = useMutation({ mutationFn: async (id: string) => {
    await api.cancelAssetUpload(wsId, id);
    if (upload?.id === id) { setUpload(null); setPreview(null); token.current = null; }
  }, onSuccess: refresh });
  async function action(commit: boolean) {
    const controller = new AbortController();control.current = controller;
    setBusy(true);onBusy(true);setError(null);
    try {
      if (!commit) {
        const result = await api.previewAssetAttachmentImport(wsId, detail.asset.id, detail.version.id, source, relativePath, role, controller.signal);
        setPreview(result);setRelativePath(result.file.relativePath);setRole(result.file.role);
      } else if (preview) {
        token.current ??= safeRandomUUID();
        const intent = upload ?? await reserveDeclaredAssetUpload({ client: api, wsId, detail, declaration: preview.file, clientToken: token.current, maxFileBytes: storage.maxFileBytes, attachmentPreviewToken: preview.previewToken, signal: controller.signal });
        setUpload(intent);
        await api.importAssetAttachment(wsId, intent.id, preview.previewToken, controller.signal);
        setComplete(true);setPreview(null);
      }
    } catch (e) { if (!controller.signal.aborted) setError(e); }
    finally { control.current = null;setBusy(false);onBusy(false);if (commit) await refresh(); }
  }
  async function selectUpload(item: AssetUpload) {
    setBusy(true);onBusy(true);setError(null);
    try {
      const file = (await loadAssetFileDeclarations(api, wsId, detail)).find(f => f.id === item.fileId);
      if (!file) throw new AssetTransferError("stale");
      setUpload(item);setSource(item.sourceReferenceId ?? "");setRelativePath(file.relativePath);setRole(file.role);setPreview(null);setComplete(false);
    } catch (e) { setError(e); } finally { setBusy(false);onBusy(false); }
  }
  const message = error instanceof AssetTransferError && error.code === "stale" ? t($ => $.conflict) : error ? errorLabel(error) : "";
  return <div className="space-y-4">
    <AssetField label={t($ => $.attachment_id)}>{id => <Input id={id} value={source} disabled={busy || !!upload || complete} onChange={e => { setSource(e.target.value);setPreview(null); }} />}</AssetField>
    <div className="grid gap-3 sm:grid-cols-2">
      <AssetField label={t($ => $.relative_path)}>{id => <Input id={id} value={relativePath} disabled={busy || !!upload || complete} onChange={e => { setRelativePath(e.target.value);setPreview(null); }} />}</AssetField>
      <AssetField label={t($ => $.role)}>{id => <Input id={id} value={role} disabled={busy || !!upload || complete} onChange={e => { setRole(e.target.value);setPreview(null); }} />}</AssetField>
    </div>
    {preview && <section className="space-y-2 rounded-md border p-3 text-body"><h3 className="font-medium">{t($ => $.import_preview)}</h3>
      <p className="break-all">{preview.file.relativePath} · {preview.file.sizeBytes.toLocaleString()} B</p>
      <p className="break-all font-mono text-caption">{t($ => $.sha256)}: {preview.file.sha256}</p>
      <p className="text-caption text-muted-foreground">{t($ => $.import_preview_help)}</p>
      <p className="text-caption">{t($ => $.expires_at)}: <time dateTime={preview.expiresAt}>{new Date(preview.expiresAt).toLocaleString()}</time></p>
    </section>}
    {complete && <p role="status">{t($ => $.upload_complete)}</p>}
    {busy && <p role="status">{t($ => $.import_working)}</p>}
    {(message || cancel.isError) && <p role="alert" className="text-body text-destructive">{message || errorLabel(cancel.error)}</p>}
    <DialogFooter><DialogClose render={<Button variant="outline" disabled={busy || cancel.isPending} />}>{t($ => $.close)}</DialogClose>
      {busy ? <Button variant="outline" onClick={() => control.current?.abort()}>{t($ => $.pause)}</Button> : !complete && <>
        <Button variant="outline" disabled={!source || cancel.isPending} onClick={() => void action(false)}>{t($ => $.preview_import)}</Button>
        {preview && <Button disabled={cancel.isPending} onClick={() => void action(true)}>{t($ => $.commit_import)}</Button>}
      </>}
    </DialogFooter>
    <section className="space-y-2 border-t pt-3"><h3 className="text-body font-medium">{t($ => $.resumable_imports)}</h3>
      {uploads.isError && <p role="alert">{t($ => $.error)} <Button variant="outline" onClick={() => uploads.refetch()}>{t($ => $.retry)}</Button></p>}
      {uploads.isPending && <p role="status">{t($ => $.loading)}</p>}
      {uploads.isSuccess && !uploads.data.pages.some(p => p.items.some(item => item.sourceKind === "attachment")) && <p className="text-caption text-muted-foreground">{t($ => $.none)}</p>}
      {uploads.data?.pages.flatMap(p => p.items).filter(item => item.sourceKind === "attachment").map(item => <div key={item.id} className="space-y-2 rounded-md border p-3">
        <p className="break-all text-caption">{item.sourceReferenceId} · {item.sizeBytes.toLocaleString()} B</p>
        <div className="flex flex-wrap gap-2"><Button size="sm" variant="outline" disabled={busy || cancel.isPending || !item.sourceReferenceId} onClick={() => void selectUpload(item)}>{t($ => $.select_resume)}</Button>
          <Button size="sm" variant="outline" disabled={busy || cancel.isPending} onClick={() => cancel.mutate(item.id)}>{t($ => $.cancel_upload)}</Button></div>
      </div>)}
      {uploads.hasNextPage && <Button variant="outline" disabled={uploads.isFetchingNextPage} onClick={() => uploads.fetchNextPage()}>{t($ => $.more)}</Button>}
    </section>
  </div>;
}
