"use client";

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
        if (!file) throw new Error("请选择本地 ZIP 压缩包");
        return api.commitAssetZipImport(wsId, detail.asset.id, detail.version.id, {
          file,
          prefixDir: prefixDir.trim(),
          role: "data",
        });
      }
      if (!preview) throw new Error("请先预览附件 ZIP 内容");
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
        ZIP 批量解包导入
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>ZIP 批量解包导入图片</DialogTitle>
          <DialogDescription>
            服务端安全解包 ZIP 中的图片（JPG/PNG/WebP/BMP/TIFF），自动记录分辨率与 SHA-256 并写入受管存储。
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
              上传本地 ZIP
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
              从聊天/任务附件 ID 导入
            </Button>
          </div>

          {mode === "local" ? (
            <label className="block space-y-1 text-label">
              <span>选择本地 ZIP 压缩包（如 135.zip）</span>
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
              <span>附件 UUID</span>
              <Input
                value={attachmentId}
                placeholder="输入聊天或任务中上传的 ZIP 附件 UUID"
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
            <span>目标子目录前缀（可选）</span>
            <Input
              value={prefixDir}
              placeholder="例如 images"
              disabled={busy}
              onChange={(e) => setPrefixDir(e.target.value)}
            />
          </label>

          {preview && (
            <div className="space-y-1.5 rounded-md border p-3 text-caption">
              <p className="font-medium text-foreground">
                检测到 {preview.inspection.images.length} 张有效图片（{(preview.inspection.total_image_bytes / (1024 * 1024)).toFixed(2)} MiB），跳过 {preview.inspection.skipped.length} 项非图片文件
              </p>
              <ul className="max-h-36 space-y-0.5 overflow-y-auto font-mono text-[11px] text-muted-foreground">
                {preview.inspection.images.slice(0, 30).map((img) => (
                  <li key={img.relative_path}>
                    {img.relative_path} · {img.width}×{img.height}
                  </li>
                ))}
                {preview.inspection.images.length > 30 && (
                  <li>… 其余 {preview.inspection.images.length - 30} 张</li>
                )}
              </ul>
            </div>
          )}

          {result && (
            <div role="status" className="rounded-md border border-emerald-500/40 bg-emerald-500/10 p-3 text-caption text-emerald-700 dark:text-emerald-300">
              成功导入并核验 {result.imported_count} 张图片（当前版本核验状态：{result.verification_status}）。发布该版本后即可创建内置标注任务。
            </div>
          )}

          {error && (
            <p role="alert" className="text-caption text-destructive">
              {error instanceof Error ? error.message : "ZIP 导入失败"}
            </p>
          )}
        </div>

        <DialogFooter>
          <DialogClose render={<Button variant="outline" disabled={busy} />}>关闭</DialogClose>
          {mode === "attachment" && !preview && (
            <Button
              type="button"
              variant="outline"
              disabled={!attachmentId.trim() || busy}
              onClick={() => previewMutation.mutate()}
            >
              {previewMutation.isPending ? "检查中…" : "预览 ZIP 内容"}
            </Button>
          )}
          {(mode === "local" || preview) && (
            <Button
              type="button"
              disabled={busy || (mode === "local" ? !file : !preview)}
              onClick={() => commitMutation.mutate()}
            >
              {commitMutation.isPending ? "正在解包并核验…" : "确认解包入库"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
