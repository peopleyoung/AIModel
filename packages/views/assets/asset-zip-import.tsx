"use client";

import { displayText } from "../common/display-text";
import { useT } from "../i18n";
import { useAssetLabels } from "./asset-controls";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Archive } from "lucide-react";
import { api } from "@multica/core/api";
import { assetKeys, type AssetDetail } from "@multica/core/assets";
import type { AssetZipCommitResult, AssetZipPreview } from "@multica/core/annotations";
import { useWorkspaceId } from "@multica/core/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";

export function AssetZipImportDialog({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<"local" | "attachment">("local");
  const [file, setFile] = useState<File | null>(null);
  const [attachmentId, setAttachmentId] = useState("");
  const [prefixDir, setPrefixDir] = useState("");
  const [preview, setPreview] = useState<AssetZipPreview | null>(null);
  const [result, setResult] = useState<AssetZipCommitResult | null>(null);

  const previewMutation = useMutation({
    mutationFn: () =>
      api.previewAssetZipImport(wsId, detail.asset.id, detail.version.id, attachmentId.trim(), prefixDir.trim(), "data"),
    onSuccess: (data) => {
      setPreview(data);
      setResult(null);
    },
  });

  const commitMutation = useMutation({
    mutationFn: async () => {
      if (mode === "local") {
        if (!file) throw new Error(t($ => $.zipImport.select_local_zip));
        return api.commitAssetZipImport(wsId, detail.asset.id, detail.version.id, {
          file,
          prefixDir: prefixDir.trim(),
          role: "data",
        });
      }
      if (!preview) throw new Error(t($ => $.zipImport.preview_first));
      return api.commitAssetZipImport(wsId, detail.asset.id, detail.version.id, {
        previewToken: preview.preview_token,
      });
    },
    onSuccess: async (res) => {
      setResult(res);
      setPreview(null);
      setFile(null);
      await queryClient.invalidateQueries({ queryKey: assetKeys.all(wsId) });
    },
  });

  const busy = previewMutation.isPending || commitMutation.isPending;
  const error = previewMutation.error ?? commitMutation.error;

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!busy) setOpen(next);
      }}
    >
      <DialogTrigger render={<Button variant="outline" size="sm" />}>
        <Archive className="mr-1.5 size-3.5" />
        {t($ => $.zipImport.ztrigger)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>{t($ => $.zipImport.ztitle)}</DialogTitle>
          <DialogDescription>
            {t($ => $.flow.zip_help)}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="flex gap-2">
            <Button
              type="button"
              size="sm"
              variant={mode === "local" ? "default" : "outline"}
              disabled={busy}
              onClick={() => {
                setMode("local");
                setPreview(null);
                setResult(null);
              }}
            >
              {t($ => $.zipImport.local_tab)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant={mode === "attachment" ? "default" : "outline"}
              disabled={busy}
              onClick={() => {
                setMode("attachment");
                setPreview(null);
                setResult(null);
              }}
            >
              {t($ => $.zipImport.attachment_tab)}
            </Button>
          </div>

          {mode === "local" ? (
            <label className="block space-y-1 text-label">
              <span>{t($ => $.zipImport.zip_hint)}</span>
              <Input
                type="file"
                accept=".zip,application/zip"
                disabled={busy}
                onChange={(e) => {
                  setFile(e.target.files?.[0] ?? null);
                  setResult(null);
                }}
              />
            </label>
          ) : (
            <label className="block space-y-1 text-label">
              <span>{t($ => $.zipImport.attachment)}</span>
              <Input
                value={attachmentId}
                placeholder={t($ => $.zipImport.attachment_hint)}
                disabled={busy}
                onChange={(e) => {
                  setAttachmentId(e.target.value);
                  setPreview(null);
                  setResult(null);
                }}
              />
            </label>
          )}

          <label className="block space-y-1 text-label">
            <span>{t($ => $.zipImport.prefix)}</span>
            <Input
              value={prefixDir}
              placeholder={t($ => $.zipImport.prefix_hint)}
              disabled={busy}
              onChange={(e) => setPrefixDir(e.target.value)}
            />
          </label>

          {preview && (
            <div className="space-y-1.5 rounded-md border p-3 text-caption">
              <p className="font-medium text-foreground">
                {t($ => $.zipImport.summary, { images: preview.inspection.images.length, size: (preview.inspection.total_image_bytes / (1024 * 1024)).toFixed(2), skipped: preview.inspection.skipped.length })}
              </p>
              <ul className="max-h-36 space-y-0.5 overflow-y-auto font-mono text-[11px] text-muted-foreground">
                {preview.inspection.images.slice(0, 30).map((img) => (
                  <li key={img.relative_path}>
                    {displayText(img.relative_path)} · {img.width}×{img.height}
                  </li>
                ))}
                {preview.inspection.images.length > 30 && (
                  <li>{t($ => $.zipImport.remainder, { count: preview.inspection.images.length - 30 })}</li>
                )}
              </ul>
            </div>
          )}

          {result && (
            <div role="status" className="rounded-md border border-emerald-500/40 bg-emerald-500/10 p-3 text-caption text-emerald-700 dark:text-emerald-300">
              {t($ => $.flow.zip_done, { images: result.imported_count, status: label(result.verification_status) })}
            </div>
          )}

          {error && (
            <p role="alert" className="text-caption text-destructive">
              {error instanceof Error ? displayText(error.message) : t($ => $.error)}
            </p>
          )}
        </div>

        <DialogFooter>
          <DialogClose render={<Button variant="outline" disabled={busy} />}>{t($ => $.zipImport.close)}</DialogClose>
          {mode === "attachment" && !preview && (
            <Button
              type="button"
              variant="outline"
              disabled={!attachmentId.trim() || busy}
              onClick={() => previewMutation.mutate()}
            >
              {previewMutation.isPending ? t($ => $.zipImport.checking) : t($ => $.zipImport.preview)}
            </Button>
          )}
          {(mode === "local" || preview) && (
            <Button
              type="button"
              disabled={busy || (mode === "local" ? !file : !preview)}
              onClick={() => commitMutation.mutate()}
            >
              {commitMutation.isPending ? t($ => $.zipImport.extract) : t($ => $.zipImport.commit)}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
