"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, ScanSearch, Trash2 } from "lucide-react";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  annotationSpecOptions,
  annotationTasksOptions,
  type AnnotationGeometryType,
  type AnnotationLabel,
} from "@multica/core/annotations";
import type { AssetDetail } from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { AppLink, useNavigation } from "../navigation";

const DEFAULT_COLORS = ["#ef4444", "#3b82f6", "#22c55e", "#f59e0b", "#a855f7", "#06b6d4", "#ec4899"];
const ALL_GEOMS: { key: AnnotationGeometryType; label: string }[] = [
  { key: "bbox", label: "2D 矩形框" },
  { key: "polygon", label: "多边形" },
  { key: "mask", label: "分割掩码" },
];

export function AssetAnnotationDialog({ detail, workspaceId }: { detail: AssetDetail; workspaceId: string }) {
  const client = useQueryClient();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const userId = useAuthStore((s) => s.user?.id) ?? "";
  const members = useQuery(memberListOptions(workspaceId));

  const specSummary = useQuery(annotationSpecOptions(workspaceId, detail.asset.id, detail.version.id));
  const versionTasks = useQuery(annotationTasksOptions(workspaceId, { version_id: detail.version.id }));

  const [specOpen, setSpecOpen] = useState(false);
  const [taskOpen, setTaskOpen] = useState(false);

  const [instructions, setInstructions] = useState("");
  const [allowEmpty, setAllowEmpty] = useState(true);
  const [geoms, setGeoms] = useState<AnnotationGeometryType[]>(["bbox", "polygon", "mask"]);
  const [labels, setLabels] = useState<AnnotationLabel[]>([
    { id: "defect", name: "缺陷", color: "#ef4444", hotkey: "1" },
  ]);

  const [taskTitle, setTaskTitle] = useState(`${detail.asset.name} (${detail.version.label}) 标注任务`);
  const [annotatorId, setAnnotatorId] = useState(userId);
  const [reviewerId, setReviewerId] = useState(userId);

  useEffect(() => {
    const existing = specSummary.data?.spec;
    if (!existing) return;
    setInstructions(existing.instructions);
    setAllowEmpty(existing.allow_empty);
    setGeoms(existing.geometry_types.length ? existing.geometry_types : ["bbox", "polygon", "mask"]);
    if (existing.labels.length) setLabels(existing.labels);
  }, [specSummary.data?.spec]);

  useEffect(() => {
    if (!annotatorId && userId) setAnnotatorId(userId);
    if (!reviewerId && userId) setReviewerId(userId);
  }, [userId, annotatorId, reviewerId]);

  const saveSpec = useMutation({
    mutationFn: () =>
      api.saveAnnotationSpec(workspaceId, detail.asset.id, detail.version.id, {
        spec_version: "v1",
        instructions,
        geometry_types: geoms,
        labels,
        allow_empty: allowEmpty,
      }),
    onSuccess: async () => {
      await client.invalidateQueries({
        queryKey: annotationKeys.spec(workspaceId, detail.asset.id, detail.version.id),
      });
      setSpecOpen(false);
    },
  });

  const createTask = useMutation({
    mutationFn: () =>
      api.createAnnotationTask({
        asset_id: detail.asset.id,
        version_id: detail.version.id,
        title: taskTitle.trim(),
        annotator_id: annotatorId,
        reviewer_id: reviewerId,
        spec: specSummary.data?.spec
          ? undefined
          : {
              spec_version: "v1",
              instructions,
              geometry_types: geoms,
              labels,
              allow_empty: allowEmpty,
            },
      }),
    onSuccess: async ({ task }) => {
      await client.invalidateQueries({ queryKey: annotationKeys.all(workspaceId) });
      setTaskOpen(false);
      nav.push(paths.annotationDetail(task.id));
    },
  });

  const totalImages = specSummary.data?.total_images ?? 0;
  const availableImages = specSummary.data?.available_count ?? 0;
  const hasSpec = Boolean(specSummary.data?.spec);

  const toggleGeom = (key: AnnotationGeometryType) => {
    setGeoms((prev) =>
      prev.includes(key) ? (prev.length > 1 ? prev.filter((g) => g !== key) : prev) : [...prev, key],
    );
  };

  return (
    <section className="space-y-3 rounded-lg border p-4" aria-label="内置标注">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <ScanSearch className="size-4 text-primary" />
          <h2 className="text-title-sm font-medium">内置图像标注（2D 框 / 多边形 / 分割掩码）</h2>
        </div>
        <div className="flex flex-wrap gap-2">
          <Dialog open={specOpen} onOpenChange={setSpecOpen}>
            <DialogTrigger render={<Button variant="outline" size="sm" />}>
              {hasSpec ? "编辑标签规范" : "配置标签规范"}
            </DialogTrigger>
            <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl">
              <DialogHeader>
                <DialogTitle>配置数据集标注规范</DialogTitle>
                <DialogDescription>
                  自动扫描当前版本的 {totalImages} 张已核验图片，无需手写 JSON 清单。
                </DialogDescription>
              </DialogHeader>
              <div className="space-y-4">
                <div className="space-y-1.5">
                  <span className="text-label">允许的标注形态</span>
                  <div className="flex flex-wrap gap-3">
                    {ALL_GEOMS.map((g) => (
                      <label key={g.key} className="flex items-center gap-1.5 text-body">
                        <input
                          type="checkbox"
                          checked={geoms.includes(g.key)}
                          onChange={() => toggleGeom(g.key)}
                        />
                        <span>{g.label}</span>
                      </label>
                    ))}
                  </div>
                </div>

                <label className="flex items-center gap-2 text-body">
                  <input
                    type="checkbox"
                    checked={allowEmpty}
                    onChange={(e) => setAllowEmpty(e.target.checked)}
                  />
                  <span>允许标记无缺陷负样本</span>
                </label>

                <label className="block space-y-1 text-label">
                  <span>标注与框选规则说明</span>
                  <Textarea
                    value={instructions}
                    onChange={(e) => setInstructions(e.target.value)}
                    placeholder="描述缺陷判定标准、边界贴合规则、模糊区域处理口径…"
                  />
                </label>

                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="text-label">标签定义（ID / 名称 / 颜色 / 快捷键）</span>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() =>
                        setLabels((prev) => [
                          ...prev,
                          {
                            id: `label_${prev.length + 1}`,
                            name: `类别 ${prev.length + 1}`,
                            color: DEFAULT_COLORS[prev.length % DEFAULT_COLORS.length]!,
                            hotkey: prev.length < 9 ? String(prev.length + 1) : "",
                          },
                        ])
                      }
                    >
                      <Plus className="mr-1 size-3.5" />
                      添加标签
                    </Button>
                  </div>
                  {labels.map((label, idx) => (
                    <div key={idx} className="grid grid-cols-[auto_1fr_1fr_72px_auto] items-center gap-2">
                      <input
                        type="color"
                        aria-label={`标签颜色 ${idx + 1}`}
                        className="h-8 w-8 cursor-pointer rounded border"
                        value={label.color}
                        onChange={(e) =>
                          setLabels((prev) =>
                            prev.map((l, i) => (i === idx ? { ...l, color: e.target.value } : l)),
                          )
                        }
                      />
                      <Input
                        placeholder="标签 ID (如 scratch)"
                        value={label.id}
                        onChange={(e) =>
                          setLabels((prev) =>
                            prev.map((l, i) => (i === idx ? { ...l, id: e.target.value } : l)),
                          )
                        }
                      />
                      <Input
                        placeholder="显示名称 (如 表面划痕)"
                        value={label.name}
                        onChange={(e) =>
                          setLabels((prev) =>
                            prev.map((l, i) => (i === idx ? { ...l, name: e.target.value } : l)),
                          )
                        }
                      />
                      <Input
                        placeholder="快捷键"
                        maxLength={4}
                        value={label.hotkey ?? ""}
                        onChange={(e) =>
                          setLabels((prev) =>
                            prev.map((l, i) => (i === idx ? { ...l, hotkey: e.target.value } : l)),
                          )
                        }
                      />
                      <Button
                        type="button"
                        size="icon"
                        variant="ghost"
                        disabled={labels.length <= 1}
                        onClick={() => setLabels((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  ))}
                </div>

                {saveSpec.error && (
                  <p role="alert" className="text-caption text-destructive">
                    {saveSpec.error.message}
                  </p>
                )}
              </div>
              <DialogFooter>
                <Button type="button" disabled={saveSpec.isPending} onClick={() => saveSpec.mutate()}>
                  {saveSpec.isPending ? "保存中…" : "保存标签规范"}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>

          <Dialog open={taskOpen} onOpenChange={setTaskOpen}>
            <DialogTrigger render={<Button size="sm" disabled={availableImages === 0 || !hasSpec} />}>
              创建标注任务（可用 {availableImages}/{totalImages} 张）
            </DialogTrigger>
            <DialogContent className="sm:max-w-lg">
              <DialogHeader>
                <DialogTitle>创建内置标注任务</DialogTitle>
                <DialogDescription>
                  将锁定当前版本中全部 {availableImages} 张未占用图片进入标注工作台。
                </DialogDescription>
              </DialogHeader>
              <div className="space-y-3">
                <label className="block space-y-1 text-label">
                  <span>任务名称</span>
                  <Input value={taskTitle} onChange={(e) => setTaskTitle(e.target.value)} />
                </label>
                <label className="block space-y-1 text-label">
                  <span>标注员</span>
                  <select
                    className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
                    value={annotatorId}
                    onChange={(e) => setAnnotatorId(e.target.value)}
                  >
                    {(members.data ?? []).map((m) => (
                      <option key={m.user_id} value={m.user_id}>
                        {m.name || m.user_id} ({m.role})
                      </option>
                    ))}
                  </select>
                </label>
                <label className="block space-y-1 text-label">
                  <span>审核员</span>
                  <select
                    className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
                    value={reviewerId}
                    onChange={(e) => setReviewerId(e.target.value)}
                  >
                    {(members.data ?? []).map((m) => (
                      <option key={m.user_id} value={m.user_id}>
                        {m.name || m.user_id} ({m.role})
                      </option>
                    ))}
                  </select>
                </label>
                {createTask.error && (
                  <p role="alert" className="text-caption text-destructive">
                    {createTask.error.message}
                  </p>
                )}
              </div>
              <DialogFooter>
                <Button
                  type="button"
                  disabled={!taskTitle.trim() || !annotatorId || !reviewerId || createTask.isPending}
                  onClick={() => createTask.mutate()}
                >
                  {createTask.isPending ? "创建中…" : "创建并打开工作台"}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </div>
      </div>

      <div className="text-caption text-muted-foreground">
        {specSummary.data?.spec ? (
          <div className="flex flex-wrap items-center gap-2">
            <span>形态：{specSummary.data.spec.geometry_types.join(" / ")}</span>
            <span>·</span>
            <span>标签：</span>
            {specSummary.data.spec.labels.map((l) => (
              <span key={l.id} className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-foreground">
                <span className="size-2.5 rounded-full" style={{ backgroundColor: l.color }} />
                {l.name} ({l.id})
              </span>
            ))}
          </div>
        ) : (
          <p>请先点击「配置标签规范」设置缺陷标签（名称、ID、颜色）与允许形态，再发起内置标注任务。</p>
        )}
      </div>

      {(versionTasks.data ?? []).length > 0 && (
        <div className="space-y-1.5 pt-1">
          <h3 className="text-caption font-medium text-muted-foreground">关联标注任务</h3>
          <ul className="space-y-1.5">
            {(versionTasks.data ?? []).map((t) => (
              <li key={t.id} className="flex items-center justify-between rounded-md border px-3 py-2 text-body">
                <div className="min-w-0">
                  <AppLink href={paths.annotationDetail(t.id)} className="font-medium underline underline-offset-4">
                    {t.title}
                  </AppLink>
                  <p className="text-caption text-muted-foreground">
                    状态：{t.status} · 进度 {t.completed_items}/{t.total_items} · 已通过 {t.approved_items}/{t.total_items}
                  </p>
                </div>
                {t.output_version_id && (
                  <AppLink
                    href={paths.assetDetail(t.asset_id, t.output_version_id)}
                    className="text-caption text-primary underline"
                  >
                    查看封版版本
                  </AppLink>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
