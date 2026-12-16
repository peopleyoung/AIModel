"use client";

import { useRef, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Upload } from "lucide-react";
import { api } from "@multica/core/api";
import { safeRandomUUID } from "@multica/core/annotations";
import {
  assetKeys,
  emptyAssetMetadata,
  prepareAssetUpload,
  runAssetUpload,
  type AssetDetail,
} from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { memberListOptions } from "@multica/core/workspace/queries";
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
import { useNavigation } from "../navigation";

function stripExtension(filename: string): string {
  return filename.replace(/\.[^.]+$/, "");
}

export function AssetQuickImportDialog() {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!busy) setOpen(next);
      }}
    >
      <DialogTrigger render={<Button size="sm" />}>
        <Upload className="mr-1.5 size-3.5" />
        导入资产
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>导入数据集或模型</DialogTitle>
          <DialogDescription>
            选择 ZIP 压缩包、多张图片或模型权重文件，一步完成受管存储写入与 SHA-256 核验。
          </DialogDescription>
        </DialogHeader>
        {open && <QuickImportForm onBusy={setBusy} onDone={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function QuickImportForm({ onBusy, onDone }: { onBusy: (busy: boolean) => void; onDone: () => void }) {
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id) ?? "";

  const members = useQuery(memberListOptions(wsId));
  const projects = useQuery(projectListOptions(wsId));
  const storage = useQuery({
    queryKey: [...assetKeys.all(wsId), "storage"],
    queryFn: () => api.getAssetStorage(wsId),
  });

  const role = members.data?.find((m) => m.user_id === userId)?.role;
  const isAdmin = role === "owner" || role === "admin";

  const [kind, setKind] = useState<"dataset" | "model">("dataset");
  const [name, setName] = useState("");
  const [versionLabel, setVersionLabel] = useState("v1");
  const [projectId, setProjectId] = useState("");
  const [framework, setFramework] = useState("");
  const [autoPublish, setAutoPublish] = useState(true);
  const [files, setFiles] = useState<File[]>([]);
  const [statusText, setStatusText] = useState("");
  const abortRef = useRef<AbortController | null>(null);

  const isSingleZip =
    kind === "dataset" &&
    files.length === 1 &&
    (files[0]!.name.toLowerCase().endsWith(".zip") || files[0]!.type.includes("zip"));

  const importMutation = useMutation({
    onMutate: () => onBusy(true),
    onSettled: () => {
      abortRef.current = null;
      onBusy(false);
    },
    mutationFn: async () => {
      if (!storage.data?.enabled) {
        throw new Error("资产受管存储未启用，无法上传文件");
      }
      if (files.length === 0) {
        throw new Error(kind === "dataset" ? "请选择 ZIP 压缩包或图片文件" : "请选择模型权重文件");
      }
      const trimmedName = name.trim();
      const trimmedVersion = versionLabel.trim() || "v1";
      if (!trimmedName) throw new Error("请填写资产名称");

      const controller = new AbortController();
      abortRef.current = controller;

      setStatusText("正在创建资产记录…");
      const sourceSummary = isSingleZip
        ? `从本地 ZIP 导入：${files[0]!.name}`
        : `从本地上传 ${files.length} 个文件`;

      const created = await api.createAsset(wsId, {
        kind,
        name: trimmedName,
        description: sourceSummary,
        ownerId: userId,
        projectId,
        tags: [],
        version: {
          label: trimmedVersion,
          sourceSummary,
          metadata: {
            ...emptyAssetMetadata,
            format: kind === "dataset" ? "images" : "",
            framework: kind === "model" ? framework.trim() : "",
          },
          files: [],
          locations: [],
          relations: [],
        },
      });
      if (!created) throw new Error("创建资产记录失败");

      const assetId = created.asset.id;
      const versionId = created.version.id;

      if (isSingleZip) {
        setStatusText(`正在上传并安全解包 ${files[0]!.name}…`);
        await api.commitAssetZipImport(
          wsId,
          assetId,
          versionId,
          { file: files[0]!, role: "data" },
          controller.signal,
        );
      } else {
        let currentDetail: AssetDetail | null = await api.getAsset(wsId, assetId, versionId);
        if (!currentDetail) throw new Error("无法读取新创建的资产版本");
        const roleName = kind === "model" ? "weights" : "data";
        for (let i = 0; i < files.length; i++) {
          const f = files[i]!;
          setStatusText(`正在上传并核验文件 (${i + 1}/${files.length})：${f.name}`);
          const relPath = f.webkitRelativePath || f.name;
          const intent = await prepareAssetUpload({
            client: api,
            wsId,
            detail: currentDetail,
            file: f,
            relativePath: relPath,
            role: roleName,
            clientToken: safeRandomUUID(),
            maxFileBytes: storage.data.maxFileBytes,
            signal: controller.signal,
          });
          await runAssetUpload({
            client: api,
            wsId,
            upload: intent,
            file: f,
            signal: controller.signal,
          });
          if (i + 1 < files.length) {
            const refreshed = await api.getAsset(wsId, assetId, versionId);
            if (refreshed) currentDetail = refreshed;
          }
        }
      }

      if (isAdmin && autoPublish) {
        setStatusText("正在发布已核验版本…");
        const latest = await api.getAsset(wsId, assetId, versionId);
        if (latest) {
          await api.publishAssetVersion(wsId, assetId, versionId, latest.version.revision);
        }
      }

      return { assetId, versionId };
    },
    onSuccess: async ({ assetId, versionId }) => {
      await client.invalidateQueries({ queryKey: assetKeys.all(wsId) });
      onDone();
      nav.push(paths.assetDetail(assetId, versionId));
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    importMutation.mutate();
  };

  const disabled = importMutation.isPending;

  return (
    <form onSubmit={handleSubmit} className="space-y-4">
      <div className="flex gap-2">
        <Button
          type="button"
          size="sm"
          variant={kind === "dataset" ? "default" : "outline"}
          disabled={disabled}
          onClick={() => {
            setKind("dataset");
            setFiles([]);
          }}
        >
          数据集（ZIP / 图片）
        </Button>
        <Button
          type="button"
          size="sm"
          variant={kind === "model" ? "default" : "outline"}
          disabled={disabled}
          onClick={() => {
            setKind("model");
            setFiles([]);
          }}
        >
          模型权重
        </Button>
      </div>

      <label className="block space-y-1 text-label">
        <span>{kind === "dataset" ? "选择 ZIP 压缩包或多张图片" : "选择模型权重文件（如 .pt / .onnx / .safetensors）"}</span>
        <Input
          type="file"
          multiple
          accept={kind === "dataset" ? ".zip,image/*" : undefined}
          disabled={disabled}
          onChange={(e) => {
            const list = Array.from(e.target.files ?? []);
            setFiles(list);
            if (!name.trim() && list.length > 0) {
              setName(stripExtension(list[0]!.name));
            }
          }}
        />
        {files.length > 0 && (
          <p className="text-caption text-muted-foreground">
            {isSingleZip
              ? `已选 ZIP：${files[0]!.name}（将自动解包并核验全部图片）`
              : `已选 ${files.length} 个文件（共 ${(files.reduce((acc, f) => acc + f.size, 0) / (1024 * 1024)).toFixed(2)} MiB）`}
          </p>
        )}
      </label>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block space-y-1 text-label">
          <span>资产名称</span>
          <Input
            value={name}
            required
            maxLength={200}
            disabled={disabled}
            placeholder={kind === "dataset" ? "例如：工业件露铜数据集" : "例如：yolo11m-base"}
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        <label className="block space-y-1 text-label">
          <span>版本标签</span>
          <Input
            value={versionLabel}
            required
            maxLength={100}
            disabled={disabled}
            placeholder="v1"
            onChange={(e) => setVersionLabel(e.target.value)}
          />
        </label>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block space-y-1 text-label">
          <span>关联项目（可选）</span>
          <select
            className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
            disabled={disabled}
            value={projectId}
            onChange={(e) => setProjectId(e.target.value)}
          >
            <option value="">不关联特定项目</option>
            {(projects.data ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.title}
              </option>
            ))}
          </select>
        </label>

        {kind === "model" && (
          <label className="block space-y-1 text-label">
            <span>框架（可选）</span>
            <Input
              value={framework}
              disabled={disabled}
              placeholder="例如：PyTorch / Ultralytics / ONNX"
              onChange={(e) => setFramework(e.target.value)}
            />
          </label>
        )}
      </div>

      {isAdmin && (
        <label className="flex items-center gap-2 text-body">
          <input
            type="checkbox"
            checked={autoPublish}
            disabled={disabled}
            onChange={(e) => setAutoPublish(e.target.checked)}
          />
          <span>核验完成后立即发布（可直接用于标注或训练）</span>
        </label>
      )}

      {storage.isSuccess && !storage.data.enabled && (
        <p role="alert" className="text-caption text-destructive">
          资产受管存储未启用，请先配置服务端存储后再导入文件。
        </p>
      )}

      {disabled && statusText && (
        <p role="status" className="text-caption text-muted-foreground">
          {statusText}
        </p>
      )}

      {importMutation.isError && (
        <p role="alert" className="text-caption text-destructive">
          {importMutation.error instanceof Error ? importMutation.error.message : "导入失败"}
        </p>
      )}

      <DialogFooter>
        <DialogClose render={<Button type="button" variant="outline" disabled={disabled} />}>
          取消
        </DialogClose>
        <Button
          type="submit"
          disabled={disabled || files.length === 0 || !name.trim() || !storage.data?.enabled}
        >
          {disabled ? "正在导入…" : "开始导入"}
        </Button>
      </DialogFooter>
    </form>
  );
}
