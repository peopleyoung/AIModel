"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  Brush,
  Check,
  ChevronLeft,
  ChevronRight,
  Eraser,
  Eye,
  EyeOff,
  MousePointer2,
  PackageCheck,
  Pentagon,
  Redo2,
  Save,
  Sparkles,
  Square,
  Trash2,
  Undo2,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  annotationTaskItemsOptions,
  annotationTaskOptions,
  bboxFromPolygons,
  binaryMaskToCocoRLE,
  binaryMaskToPolygon,
  cocoRLEToBinaryMask,
  INLINE_RLE_MAX_BYTES,
  polygonArea,
  polygonsToBinaryMask,
  safeRandomUUID,
  type AnnotationMark,
  type AnnotationTaskItem,
} from "@multica/core/annotations";
import { assetKeys } from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { memberListOptions } from "@multica/core/workspace/queries";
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
import { AppLink, useNavigation } from "../navigation";

type ToolMode = "select" | "bbox" | "polygon" | "brush" | "eraser";

const ITEM_STATUS_COLOR: Record<AnnotationTaskItem["status"], string> = {
  unannotated: "bg-muted-foreground/40",
  draft: "bg-blue-500",
  submitted: "bg-amber-500",
  approved: "bg-emerald-500",
  returned: "bg-destructive",
};

function hexToRGBA(hex: string, alpha: number): [number, number, number, number] {
  const clean = hex.replace("#", "");
  const r = parseInt(clean.slice(0, 2), 16) || 239;
  const g = parseInt(clean.slice(2, 4), 16) || 68;
  const b = parseInt(clean.slice(4, 6), 16) || 68;
  return [r, g, b, Math.round(alpha * 255)];
}

export function AnnotationWorkbench({ taskId }: { taskId: string }) {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id) ?? "";
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();

  const members = useQuery(memberListOptions(wsId));
  const taskQuery = useQuery(annotationTaskOptions(wsId, taskId));
  const itemsQuery = useQuery(annotationTaskItemsOptions(wsId, taskId));

  const task = taskQuery.data?.task;
  const items = itemsQuery.data ?? [];
  const role = members.data?.find((m) => m.user_id === userId)?.role;
  const isAdmin = role === "owner" || role === "admin";
  const isAnnotator = Boolean(task && userId === task.annotator_id && ["draft", "in_progress", "returned"].includes(task.status));
  const isReviewer = Boolean(task && userId === task.reviewer_id && task.status === "awaiting_review");

  const [selectedIndex, setSelectedIndex] = useState(0);
  const [statusFilter, setStatusFilter] = useState<string>("");
  const [tool, setTool] = useState<ToolMode>("bbox");
  const [activeLabelId, setActiveLabelId] = useState("");
  const [brushRadius, setBrushRadius] = useState(14);
  const [maskOpacity, setMaskOpacity] = useState(0.42);
  const [showAIDraft, setShowAIDraft] = useState(true);

  // Per-image editable draft state + undo/redo stacks
  const [marks, setMarks] = useState<AnnotationMark[]>([]);
  const [isNegative, setIsNegative] = useState(false);
  const [selectedMarkId, setSelectedMarkId] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [undoStack, setUndoStack] = useState<AnnotationMark[][]>([]);
  const [redoStack, setRedoStack] = useState<AnnotationMark[][]>([]);

  // Canvas interaction state
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState<{ x: number; y: number }>({ x: 0, y: 0 });
  const [imageUrl, setImageUrl] = useState<string | null>(null);
  const [loadedImage, setLoadedImage] = useState<HTMLImageElement | null>(null);
  const [draftBox, setDraftBox] = useState<[number, number, number, number] | null>(null);
  const [draftPoly, setDraftPoly] = useState<[number, number][]>([]);
  const [reviewNote, setReviewNote] = useState("");
  const [publishOpen, setPublishOpen] = useState(false);
  const [publishLabel, setPublishLabel] = useState("");

  const containerRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const draftBoxRef = useRef<[number, number, number, number] | null>(null);
  const latestRevisionRef = useRef<number>(1);
  const editVersionRef = useRef<number>(0);
  const autoSaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const saveQueueRef = useRef<Promise<unknown>>(Promise.resolve());
  const dragStateRef = useRef<{
    kind: "none" | "pan" | "bbox" | "brush" | "move_vertex";
    startX: number;
    startY: number;
    origPanX?: number;
    origPanY?: number;
    markId?: string;
    ringIdx?: number;
    ptIdx?: number;
    maskBuf?: Uint8Array;
  }>({ kind: "none", startX: 0, startY: 0 });

  const visibleItems = useMemo(
    () => (statusFilter ? items.filter((it) => it.status === statusFilter) : items),
    [items, statusFilter],
  );
  const currentItem = visibleItems[selectedIndex] ?? visibleItems[0] ?? null;

  useEffect(() => {
    if (task && !activeLabelId && task.spec.labels.length > 0) {
      setActiveLabelId(task.spec.labels[0]!.id);
    }
    if (task && !publishLabel) {
      setPublishLabel(`${task.version_label || "v1"}-labeled`);
    }
  }, [task, activeLabelId, publishLabel]);

  // Sync local editor state ONLY when switching to a different image item so
  // background auto-save responses never clobber in-progress edits.
  const loadedItemIdRef = useRef<string | null>(null);
  useEffect(() => {
    if (!currentItem) return;
    if (loadedItemIdRef.current === currentItem.id) {
      if (currentItem.revision > latestRevisionRef.current) {
        latestRevisionRef.current = currentItem.revision;
      }
      return;
    }
    loadedItemIdRef.current = currentItem.id;
    latestRevisionRef.current = currentItem.revision;
    editVersionRef.current = 0;
    setMarks(currentItem.marks);
    setIsNegative(currentItem.is_negative);
    setSelectedMarkId(null);
    setDraftBox(null);
    draftBoxRef.current = null;
    setDraftPoly([]);
    setUndoStack([]);
    setRedoStack([]);
    setDirty(false);
    setReviewNote(currentItem.review_note || "");
  }, [currentItem?.id, currentItem?.revision]);

  // Mint signed-content URL for the active dataset image
  useEffect(() => {
    if (!task || !currentItem) {
      setImageUrl(null);
      setLoadedImage(null);
      return;
    }
    let cancelled = false;
    setLoadedImage(null);
    void api
      .mintAssetDownload(wsId, task.asset_id, task.version_id, currentItem.asset_file_id)
      .then((grant) => {
        if (cancelled) return;
        const resolved = resolvePublicFileUrl(grant.downloadPath);
        if (!resolved) return;
        setImageUrl(resolved);
        const img = new Image();
        img.crossOrigin = "anonymous";
        img.onload = () => {
          if (cancelled) return;
          setLoadedImage(img);
          // Auto fit to canvas viewport
          const box = containerRef.current?.getBoundingClientRect();
          if (box && img.naturalWidth > 0 && img.naturalHeight > 0) {
            const fit = Math.min((box.width - 48) / img.naturalWidth, (box.height - 48) / img.naturalHeight, 1);
            setZoom(Math.max(0.1, Number(fit.toFixed(3))));
            setPan({
              x: (box.width - img.naturalWidth * fit) / 2,
              y: (box.height - img.naturalHeight * fit) / 2,
            });
          }
        };
        img.src = resolved;
      })
      .catch(() => {
        if (!cancelled) setImageUrl(null);
      });
    return () => {
      cancelled = true;
    };
  }, [wsId, task?.asset_id, task?.version_id, currentItem?.asset_file_id]);

  const labelById = useMemo(() => {
    const map = new Map<string, { id: string; name: string; color: string; hotkey?: string }>();
    for (const l of task?.spec.labels ?? []) map.set(l.id, l);
    return map;
  }, [task?.spec.labels]);

  const commitMarks = useCallback(
    (next: AnnotationMark[]) => {
      setUndoStack((prev) => [...prev.slice(-29), marks]);
      setRedoStack([]);
      setMarks(next);
      setIsNegative(false);
      editVersionRef.current += 1;
      setDirty(true);
    },
    [marks],
  );

  const undo = useCallback(() => {
    if (undoStack.length === 0) return;
    const prev = undoStack[undoStack.length - 1]!;
    setRedoStack((r) => [...r, marks]);
    setUndoStack((u) => u.slice(0, -1));
    setMarks(prev);
    editVersionRef.current += 1;
    setDirty(true);
  }, [undoStack, marks]);

  const redo = useCallback(() => {
    if (redoStack.length === 0) return;
    const next = redoStack[redoStack.length - 1]!;
    setUndoStack((u) => [...u, marks]);
    setRedoStack((r) => r.slice(0, -1));
    setMarks(next);
    editVersionRef.current += 1;
    setDirty(true);
  }, [redoStack, marks]);

  type SaveSnapshotInput = {
    item: AnnotationTaskItem;
    isNegative: boolean;
    marks: AnnotationMark[];
    editVersion: number;
  };

  const saveItemMutation = useMutation({
    mutationFn: async (input?: SaveSnapshotInput) => {
      const targetItem = input?.item ?? currentItem;
      if (!targetItem) throw new Error("未选择图片");
      const targetMarks = input?.marks ?? marks;
      const targetNegative = input?.isNegative ?? isNegative;
      const targetVersion = input?.editVersion ?? editVersionRef.current;

      // Serialize saves per workbench so sequential auto-saves always use the
      // latest server revision without 409 conflicts.
      const run = async () => {
        const prepared: AnnotationMark[] = [];
        for (const m of targetMarks) {
          if (m.type === "mask" && m.mask?.encoding === "coco_rle" && (m.mask.counts?.length ?? 0) > INLINE_RLE_MAX_BYTES) {
            const binary = cocoRLEToBinaryMask(m.mask.counts!, targetItem.width, targetItem.height);
            const off = document.createElement("canvas");
            off.width = targetItem.width;
            off.height = targetItem.height;
            const ctx = off.getContext("2d")!;
            const imgData = ctx.createImageData(targetItem.width, targetItem.height);
            for (let i = 0; i < binary.length; i++) {
              const v = binary[i] ? 255 : 0;
              imgData.data[i * 4] = v;
              imgData.data[i * 4 + 1] = v;
              imgData.data[i * 4 + 2] = v;
              imgData.data[i * 4 + 3] = 255;
            }
            ctx.putImageData(imgData, 0, 0);
            const blob = await new Promise<Blob>((resolve, reject) =>
              off.toBlob((b) => (b ? resolve(b) : reject(new Error("PNG encode failed"))), "image/png"),
            );
            const uploaded = await api.uploadAnnotationMask(taskId, targetItem.id, blob);
            prepared.push({
              ...m,
              mask: {
                encoding: "png_ref",
                size: [targetItem.height, targetItem.width],
                object_key: uploaded.object_key,
                sha256: uploaded.sha256,
              },
            });
          } else {
            prepared.push(m);
          }
        }
        const revision =
          loadedItemIdRef.current === targetItem.id
            ? latestRevisionRef.current
            : targetItem.revision;
        const res = await api.saveAnnotationTaskItem(taskId, targetItem.id, {
          revision,
          is_negative: targetNegative,
          marks: prepared,
        });
        if (loadedItemIdRef.current === targetItem.id) {
          latestRevisionRef.current = res.item.revision;
        }
        return { ...res, savedEditVersion: targetVersion, savedItemId: targetItem.id };
      };

      const chained = saveQueueRef.current.then(run, run);
      saveQueueRef.current = chained.catch(() => undefined);
      return chained;
    },
    onSuccess: (res) => {
      if (loadedItemIdRef.current === res.savedItemId && editVersionRef.current === res.savedEditVersion) {
        setDirty(false);
      }
      // Patch TanStack Query cache immediately so switching back shows saved boxes instantaneously.
      client.setQueryData<AnnotationTaskItem[]>(annotationKeys.items(wsId, taskId, ""), (prev) =>
        prev ? prev.map((it) => (it.id === res.item.id ? res.item : it)) : prev,
      );
      client.setQueryData<{ task: typeof res.task; events: unknown[] }>(annotationKeys.task(wsId, taskId), (prev) =>
        prev ? { ...prev, task: res.task } : { task: res.task, events: [] },
      );
    },
  });

  const flushCurrentSave = useCallback(async () => {
    if (autoSaveTimerRef.current) {
      clearTimeout(autoSaveTimerRef.current);
      autoSaveTimerRef.current = null;
    }
    if (!isAnnotator || !dirty || !currentItem) return;
    await saveItemMutation.mutateAsync({
      item: currentItem,
      isNegative,
      marks,
      editVersion: editVersionRef.current,
    });
  }, [isAnnotator, dirty, currentItem, isNegative, marks, saveItemMutation]);

  // Debounced auto-save (500ms after the latest edit)
  useEffect(() => {
    if (!isAnnotator || !dirty || !currentItem) return;
    if (autoSaveTimerRef.current) clearTimeout(autoSaveTimerRef.current);
    const snapshot: SaveSnapshotInput = {
      item: currentItem,
      isNegative,
      marks,
      editVersion: editVersionRef.current,
    };
    autoSaveTimerRef.current = setTimeout(() => {
      autoSaveTimerRef.current = null;
      saveItemMutation.mutate(snapshot);
    }, 500);
    return () => {
      if (autoSaveTimerRef.current) {
        clearTimeout(autoSaveTimerRef.current);
        autoSaveTimerRef.current = null;
      }
    };
  }, [isAnnotator, dirty, currentItem, isNegative, marks]);

  // Navigate to another image, auto-saving any pending edits on the current image first.
  const navigateToIndex = useCallback(
    (nextIndex: number) => {
      const clamped = Math.max(0, Math.min(visibleItems.length - 1, nextIndex));
      if (clamped === selectedIndex) return;
      if (isAnnotator && dirty && currentItem) {
        if (autoSaveTimerRef.current) {
          clearTimeout(autoSaveTimerRef.current);
          autoSaveTimerRef.current = null;
        }
        saveItemMutation.mutate({
          item: currentItem,
          isNegative,
          marks,
          editVersion: editVersionRef.current,
        });
      }
      setSelectedIndex(clamped);
    },
    [visibleItems.length, selectedIndex, isAnnotator, dirty, currentItem, isNegative, marks, saveItemMutation],
  );

  const submitTaskMutation = useMutation({
    mutationFn: async () => {
      await flushCurrentSave();
      await saveQueueRef.current;
      return api.submitAnnotationTask(taskId);
    },
    onSuccess: () => client.invalidateQueries({ queryKey: annotationKeys.all(wsId) }),
  });

  const reviewItemMutation = useMutation({
    mutationFn: ({ approve }: { approve: boolean }) => {
      if (!currentItem) throw new Error("未选择图片");
      return api.reviewAnnotationTaskItem(taskId, currentItem.id, { approve, note: reviewNote.trim() });
    },
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: annotationKeys.task(wsId, taskId) }),
        client.invalidateQueries({ queryKey: annotationKeys.items(wsId, taskId, "") }),
      ]);
    },
  });

  const reviewTaskMutation = useMutation({
    mutationFn: ({ approve, approveAll }: { approve: boolean; approveAll?: boolean }) =>
      api.reviewAnnotationTask(taskId, {
        approve,
        approve_all_items: approveAll,
        note: reviewNote.trim(),
      }),
    onSuccess: () => client.invalidateQueries({ queryKey: annotationKeys.all(wsId) }),
  });

  const publishVersionMutation = useMutation({
    mutationFn: () => api.publishAnnotatedVersion(taskId, { version_label: publishLabel.trim() }),
    onSuccess: async (res) => {
      setPublishOpen(false);
      await Promise.all([
        client.invalidateQueries({ queryKey: annotationKeys.all(wsId) }),
        client.invalidateQueries({ queryKey: assetKeys.all(wsId) }),
      ]);
      nav.push(paths.assetDetail(res.task.asset_id, res.version_id));
    },
  });

  // Coordinate conversion helpers
  const screenToImage = useCallback(
    (clientX: number, clientY: number): [number, number] => {
      const rect = canvasRef.current?.getBoundingClientRect();
      if (!rect) return [0, 0];
      return [(clientX - rect.left - pan.x) / zoom, (clientY - rect.top - pan.y) / zoom];
    },
    [pan, zoom],
  );

  // Keyboard shortcuts
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLSelectElement) {
        return;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z") {
        e.preventDefault();
        if (e.shiftKey) redo();
        else undo();
        return;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s" && isAnnotator) {
        e.preventDefault();
        void flushCurrentSave();
        return;
      }
      switch (e.key.toLowerCase()) {
        case "v":
          setTool("select");
          break;
        case "r":
          if (task?.spec.geometry_types.includes("bbox")) setTool("bbox");
          break;
        case "p":
          if (task?.spec.geometry_types.includes("polygon")) setTool("polygon");
          break;
        case "b":
          if (task?.spec.geometry_types.includes("mask")) setTool("brush");
          break;
        case "e":
          if (task?.spec.geometry_types.includes("mask")) setTool("eraser");
          break;
        case "n":
          if (isAnnotator && task?.spec.allow_empty) {
            setMarks([]);
            setIsNegative((v) => !v);
            editVersionRef.current += 1;
            setDirty(true);
          }
          break;
        case "escape":
          setDraftPoly([]);
          setDraftBox(null);
          break;
        case "enter":
          if (draftPoly.length >= 3 && activeLabelId) {
            const poly: [number, number][][] = [draftPoly];
            commitMarks([
              ...marks,
              {
                id: `m_${safeRandomUUID().slice(0, 8)}`,
                label_id: activeLabelId,
                type: "polygon",
                polygons: poly,
                bbox: bboxFromPolygons(poly),
                area: polygonArea(draftPoly),
                origin: "human",
              },
            ]);
            setDraftPoly([]);
          }
          break;
        case "delete":
        case "backspace":
          if (isAnnotator && selectedMarkId) {
            commitMarks(marks.filter((m) => m.id !== selectedMarkId));
            setSelectedMarkId(null);
          }
          break;
        case "arrowleft":
        case "a":
          navigateToIndex(selectedIndex - 1);
          break;
        case "arrowright":
        case "d":
          navigateToIndex(selectedIndex + 1);
          break;
        default: {
          const hit = task?.spec.labels.find((l) => l.hotkey === e.key);
          if (hit) setActiveLabelId(hit.id);
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [task, isAnnotator, draftPoly, activeLabelId, marks, selectedMarkId, selectedIndex, navigateToIndex, undo, redo, commitMarks, flushCurrentSave]);

  // Paint Canvas 2D multi-layer scene (Original Image + Mask Layer + Vector BBox/Polygon + AI Drafts)
  useEffect(() => {
    const canvas = canvasRef.current;
    const container = containerRef.current;
    if (!canvas || !container) return;
    const rect = container.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    canvas.width = Math.max(1, Math.floor(rect.width * dpr));
    canvas.height = Math.max(1, Math.floor(rect.height * dpr));
    canvas.style.width = `${rect.width}px`;
    canvas.style.height = `${rect.height}px`;

    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, rect.width, rect.height);

    ctx.save();
    ctx.translate(pan.x, pan.y);
    ctx.scale(zoom, zoom);

    if (loadedImage) {
      ctx.drawImage(loadedImage, 0, 0);
    } else if (currentItem) {
      ctx.fillStyle = "#18181b";
      ctx.fillRect(0, 0, currentItem.width, currentItem.height);
    }

    const drawMark = (m: AnnotationMark, isAI: boolean) => {
      const label = labelById.get(m.label_id);
      const color = label?.color ?? "#ef4444";
      const isSelected = !isAI && m.id === selectedMarkId;

      if (m.type === "mask" && m.mask?.encoding === "coco_rle" && m.mask.counts && currentItem) {
        const binary = cocoRLEToBinaryMask(m.mask.counts, currentItem.width, currentItem.height);
        const off = document.createElement("canvas");
        off.width = currentItem.width;
        off.height = currentItem.height;
        const octx = off.getContext("2d");
        if (octx) {
          const imgData = octx.createImageData(currentItem.width, currentItem.height);
          const [r, g, b, a] = hexToRGBA(color, isAI ? maskOpacity * 0.6 : maskOpacity);
          for (let i = 0; i < binary.length; i++) {
            if (binary[i]) {
              imgData.data[i * 4] = r;
              imgData.data[i * 4 + 1] = g;
              imgData.data[i * 4 + 2] = b;
              imgData.data[i * 4 + 3] = a;
            }
          }
          octx.putImageData(imgData, 0, 0);
          ctx.drawImage(off, 0, 0);
        }
      }

      if (m.type === "bbox" && m.bbox) {
        const [x, y, w, h] = m.bbox;
        ctx.save();
        ctx.strokeStyle = color;
        ctx.lineWidth = (isSelected ? 3 : 2) / zoom;
        if (isAI) ctx.setLineDash([6 / zoom, 4 / zoom]);
        ctx.strokeRect(x, y, w, h);
        ctx.fillStyle = `${color}22`;
        ctx.fillRect(x, y, w, h);
        ctx.fillStyle = color;
        ctx.font = `${Math.max(11, 13 / zoom)}px sans-serif`;
        ctx.fillText(`${isAI ? "[AI] " : ""}${label?.name ?? m.label_id}`, x + 3 / zoom, Math.max(14 / zoom, y - 4 / zoom));
        ctx.restore();
      }

      if (m.type === "polygon" && m.polygons) {
        ctx.save();
        ctx.strokeStyle = color;
        ctx.fillStyle = `${color}33`;
        ctx.lineWidth = (isSelected ? 3 : 2) / zoom;
        if (isAI) ctx.setLineDash([6 / zoom, 4 / zoom]);
        for (const ring of m.polygons) {
          if (ring.length < 2) continue;
          ctx.beginPath();
          ctx.moveTo(ring[0]![0], ring[0]![1]);
          for (let i = 1; i < ring.length; i++) ctx.lineTo(ring[i]![0], ring[i]![1]);
          ctx.closePath();
          ctx.fill();
          ctx.stroke();
          if (isSelected) {
            for (const [vx, vy] of ring) {
              ctx.fillStyle = "#ffffff";
              ctx.beginPath();
              ctx.arc(vx, vy, 4 / zoom, 0, Math.PI * 2);
              ctx.fill();
              ctx.stroke();
            }
          }
        }
        ctx.restore();
      }
    };

    if (showAIDraft && currentItem?.ai_draft?.length) {
      for (const m of currentItem.ai_draft) drawMark(m, true);
    }
    for (const m of marks) drawMark(m, false);

    // Active drawing preview
    const activeColor = labelById.get(activeLabelId)?.color ?? "#ef4444";
    if (draftBox) {
      const [x, y, w, h] = draftBox;
      ctx.strokeStyle = activeColor;
      ctx.lineWidth = 2 / zoom;
      ctx.strokeRect(x, y, w, h);
    }
    if (draftPoly.length > 0) {
      ctx.strokeStyle = activeColor;
      ctx.lineWidth = 2 / zoom;
      ctx.beginPath();
      ctx.moveTo(draftPoly[0]![0], draftPoly[0]![1]);
      for (let i = 1; i < draftPoly.length; i++) ctx.lineTo(draftPoly[i]![0], draftPoly[i]![1]);
      ctx.stroke();
      for (const [vx, vy] of draftPoly) {
        ctx.fillStyle = activeColor;
        ctx.beginPath();
        ctx.arc(vx, vy, 3.5 / zoom, 0, Math.PI * 2);
        ctx.fill();
      }
    }

    ctx.restore();
  }, [loadedImage, currentItem, marks, selectedMarkId, showAIDraft, draftBox, draftPoly, pan, zoom, activeLabelId, labelById, maskOpacity]);

  const paintBrushCircle = (buf: Uint8Array, w: number, h: number, cx: number, cy: number, r: number, value: 0 | 1) => {
    const r2 = r * r;
    const minX = Math.max(0, Math.floor(cx - r));
    const maxX = Math.min(w - 1, Math.ceil(cx + r));
    const minY = Math.max(0, Math.floor(cy - r));
    const maxY = Math.min(h - 1, Math.ceil(cy + r));
    for (let y = minY; y <= maxY; y++) {
      for (let x = minX; x <= maxX; x++) {
        const dx = x - cx;
        const dy = y - cy;
        if (dx * dx + dy * dy <= r2) {
          buf[y * w + x] = value;
        }
      }
    }
  };

  const handlePointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (!currentItem) return;
    if (e.button === 1 || e.altKey) {
      dragStateRef.current = { kind: "pan", startX: e.clientX, startY: e.clientY, origPanX: pan.x, origPanY: pan.y };
      return;
    }
    const [ix, iy] = screenToImage(e.clientX, e.clientY);

    if (!isAnnotator || tool === "select") {
      // Hit-test vertices of selected polygon first
      if (isAnnotator && selectedMarkId) {
        const sel = marks.find((m) => m.id === selectedMarkId);
        if (sel?.type === "polygon" && sel.polygons) {
          for (let ri = 0; ri < sel.polygons.length; ri++) {
            const ring = sel.polygons[ri]!;
            for (let pi = 0; pi < ring.length; pi++) {
              if (Math.hypot(ring[pi]![0] - ix, ring[pi]![1] - iy) <= 8 / zoom) {
                dragStateRef.current = { kind: "move_vertex", startX: ix, startY: iy, markId: sel.id, ringIdx: ri, ptIdx: pi };
                return;
              }
            }
          }
        }
      }
      // Hit-test mark bounding boxes
      const hit = [...marks].reverse().find((m) => {
        if (!m.bbox) return false;
        const [bx, by, bw, bh] = m.bbox;
        return ix >= bx && ix <= bx + bw && iy >= by && iy <= by + bh;
      });
      setSelectedMarkId(hit?.id ?? null);
      if (!hit) {
        dragStateRef.current = { kind: "pan", startX: e.clientX, startY: e.clientY, origPanX: pan.x, origPanY: pan.y };
      }
      return;
    }

    if (tool === "bbox") {
      try {
        e.currentTarget.setPointerCapture(e.pointerId);
      } catch {
        // Ignore in synthetic test environments
      }
      const sx = Math.max(0, Math.min(currentItem.width, ix));
      const sy = Math.max(0, Math.min(currentItem.height, iy));
      dragStateRef.current = { kind: "bbox", startX: sx, startY: sy };
      const initial: [number, number, number, number] = [sx, sy, 0, 0];
      draftBoxRef.current = initial;
      setDraftBox(initial);
      return;
    }

    if (tool === "polygon") {
      const clamped: [number, number] = [
        Math.max(0, Math.min(currentItem.width, Math.round(ix * 10) / 10)),
        Math.max(0, Math.min(currentItem.height, Math.round(iy * 10) / 10)),
      ];
      if (draftPoly.length >= 3 && Math.hypot(draftPoly[0]![0] - clamped[0], draftPoly[0]![1] - clamped[1]) <= 10 / zoom) {
        const poly: [number, number][][] = [draftPoly];
        commitMarks([
          ...marks,
          {
            id: `m_${safeRandomUUID().slice(0, 8)}`,
            label_id: activeLabelId,
            type: "polygon",
            polygons: poly,
            bbox: bboxFromPolygons(poly),
            area: polygonArea(draftPoly),
            origin: "human",
          },
        ]);
        setDraftPoly([]);
      } else {
        setDraftPoly((prev) => [...prev, clamped]);
      }
      return;
    }

    if (tool === "brush" || tool === "eraser") {
      const w = currentItem.width;
      const h = currentItem.height;
      // Edit currently selected mask (or existing mask for activeLabelId), else create new mask buffer
      const existing =
        marks.find((m) => m.id === selectedMarkId && m.type === "mask") ??
        marks.find((m) => m.type === "mask" && m.label_id === activeLabelId);
      const buf =
        existing?.mask?.encoding === "coco_rle" && existing.mask.counts
          ? cocoRLEToBinaryMask(existing.mask.counts, w, h)
          : new Uint8Array(w * h);
      paintBrushCircle(buf, w, h, ix, iy, brushRadius, tool === "brush" ? 1 : 0);
      dragStateRef.current = {
        kind: "brush",
        startX: ix,
        startY: iy,
        markId: existing?.id ?? `m_${safeRandomUUID().slice(0, 8)}`,
        maskBuf: buf,
      };
    }
  };

  const handlePointerMove = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const state = dragStateRef.current;
    if (state.kind === "none" || !currentItem) return;
    if (state.kind === "pan") {
      setPan({
        x: (state.origPanX ?? 0) + (e.clientX - state.startX),
        y: (state.origPanY ?? 0) + (e.clientY - state.startY),
      });
      return;
    }
    const [ix, iy] = screenToImage(e.clientX, e.clientY);
    if (state.kind === "bbox") {
      const cx = Math.max(0, Math.min(currentItem.width, ix));
      const cy = Math.max(0, Math.min(currentItem.height, iy));
      const x = Math.min(state.startX, cx);
      const y = Math.min(state.startY, cy);
      const x2 = Math.max(state.startX, cx);
      const y2 = Math.max(state.startY, cy);
      const nextBox: [number, number, number, number] = [x, y, x2 - x, y2 - y];
      draftBoxRef.current = nextBox;
      setDraftBox(nextBox);
      return;
    }
    if (state.kind === "move_vertex" && state.markId != null && state.ringIdx != null && state.ptIdx != null) {
      const nx = Math.max(0, Math.min(currentItem.width, Math.round(ix * 10) / 10));
      const ny = Math.max(0, Math.min(currentItem.height, Math.round(iy * 10) / 10));
      setMarks((prev) =>
        prev.map((m) => {
          if (m.id !== state.markId || !m.polygons) return m;
          const nextPolys = m.polygons.map((r, ri) =>
            ri === state.ringIdx ? r.map((pt, pi) => (pi === state.ptIdx ? ([nx, ny] as [number, number]) : pt)) : r,
          );
          return {
            ...m,
            polygons: nextPolys,
            bbox: bboxFromPolygons(nextPolys),
            area: nextPolys.reduce((acc, r) => acc + polygonArea(r), 0),
            origin: m.origin === "ai_accepted" ? "ai_modified" : m.origin,
          };
        }),
      );
      editVersionRef.current += 1;
      editVersionRef.current += 1;
      setDirty(true);
      return;
    }
    if (state.kind === "brush" && state.maskBuf) {
      paintBrushCircle(state.maskBuf, currentItem.width, currentItem.height, ix, iy, brushRadius, tool === "brush" ? 1 : 0);
    }
  };

  const handlePointerUp = (e: React.PointerEvent<HTMLCanvasElement>) => {
    try {
      if (e.currentTarget.hasPointerCapture(e.pointerId)) {
        e.currentTarget.releasePointerCapture(e.pointerId);
      }
    } catch {
      // Ignore
    }
    const state = dragStateRef.current;
    dragStateRef.current = { kind: "none", startX: 0, startY: 0 };
    const finalBox = draftBoxRef.current;
    draftBoxRef.current = null;
    setDraftBox(null);
    if (!currentItem) return;

    const labelId = activeLabelId || task?.spec.labels[0]?.id || "";
    if (state.kind === "bbox" && finalBox && finalBox[2] >= 2 && finalBox[3] >= 2 && labelId) {
      const next: AnnotationMark = {
        id: `m_${safeRandomUUID().slice(0, 8)}`,
        label_id: labelId,
        type: "bbox",
        bbox: [
          Math.round(finalBox[0] * 10) / 10,
          Math.round(finalBox[1] * 10) / 10,
          Math.round(finalBox[2] * 10) / 10,
          Math.round(finalBox[3] * 10) / 10,
        ],
        area: Math.round(finalBox[2] * finalBox[3] * 10) / 10,
        origin: "human",
      };
      commitMarks([...marks, next]);
      setSelectedMarkId(next.id);
    }

    if (state.kind === "brush" && state.maskBuf && state.markId) {
      const { counts, area, bbox } = binaryMaskToCocoRLE(state.maskBuf, currentItem.width, currentItem.height);
      const others = marks.filter((m) => m.id !== state.markId);
      if (area === 0) {
        commitMarks(others);
        if (selectedMarkId === state.markId) setSelectedMarkId(null);
      } else {
        const nextMark: AnnotationMark = {
          id: state.markId,
          label_id: activeLabelId,
          type: "mask",
          mask: { encoding: "coco_rle", size: [currentItem.height, currentItem.width], counts },
          bbox,
          area,
          origin: "human",
        };
        commitMarks([...others, nextMark]);
        setSelectedMarkId(nextMark.id);
      }
    }
  };

  const convertSelectedPolygonToMask = () => {
    if (!currentItem || !selectedMarkId) return;
    const target = marks.find((m) => m.id === selectedMarkId && m.type === "polygon" && m.polygons?.length);
    if (!target || !target.polygons) return;
    const binary = polygonsToBinaryMask(target.polygons, currentItem.width, currentItem.height);
    const { counts, area, bbox } = binaryMaskToCocoRLE(binary, currentItem.width, currentItem.height);
    if (area === 0) return;
    commitMarks(
      marks.map((m) =>
        m.id === target.id
          ? {
              id: m.id,
              label_id: m.label_id,
              type: "mask",
              mask: { encoding: "coco_rle", size: [currentItem.height, currentItem.width], counts },
              bbox,
              area,
              origin: "human",
            }
          : m,
      ),
    );
  };

  const convertSelectedMaskToPolygon = () => {
    if (!currentItem || !selectedMarkId) return;
    const target = marks.find((m) => m.id === selectedMarkId && m.type === "mask" && m.mask?.counts);
    if (!target?.mask?.counts) return;
    const binary = cocoRLEToBinaryMask(target.mask.counts, currentItem.width, currentItem.height);
    const contour = binaryMaskToPolygon(binary, currentItem.width, currentItem.height, 1.5);
    if (contour.length < 3) return;
    commitMarks(
      marks.map((m) =>
        m.id === target.id
          ? {
              id: m.id,
              label_id: m.label_id,
              type: "polygon",
              polygons: [contour],
              bbox: bboxFromPolygons([contour]),
              area: polygonArea(contour),
              origin: "human",
            }
          : m,
      ),
    );
  };

  const acceptAllAIDrafts = () => {
    if (!currentItem?.ai_draft?.length) return;
    const accepted: AnnotationMark[] = currentItem.ai_draft.map((m) => ({
      ...m,
      id: `m_${safeRandomUUID().slice(0, 8)}`,
      origin: "ai_accepted",
    }));
    commitMarks([...marks, ...accepted]);
  };

  if (taskQuery.isPending || itemsQuery.isPending) {
    return <p role="status" className="p-6 text-body text-muted-foreground">正在加载内置标注工作台…</p>;
  }
  if (!task) {
    return <p role="alert" className="p-6 text-body text-destructive">未找到该标注任务。</p>;
  }

  const selectedMark = marks.find((m) => m.id === selectedMarkId) ?? null;

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-background">
      {/* Top Toolbar */}
      <header className="flex flex-wrap items-center justify-between gap-2 border-b px-3 py-2">
        <div className="flex items-center gap-2">
          <AppLink href={paths.annotations()} className="inline-flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground">
            <ArrowLeft className="size-3.5" />
            返回列表
          </AppLink>
          <span className="text-muted-foreground">/</span>
          <h1 className="max-w-xs truncate text-body font-medium">{task.title}</h1>
          <span className="rounded-full border px-2 py-0.5 text-caption">{task.status}</span>
          <span className="text-caption text-muted-foreground tabular-nums">
            已标 {task.completed_items}/{task.total_items} · 通过 {task.approved_items}/{task.total_items}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {isAnnotator && (
            <>
              <Button size="sm" variant={tool === "select" ? "default" : "outline"} onClick={() => setTool("select")} title="选择/编辑 (V)">
                <MousePointer2 className="size-3.5" />
              </Button>
              {task.spec.geometry_types.includes("bbox") && (
                <Button size="sm" variant={tool === "bbox" ? "default" : "outline"} onClick={() => setTool("bbox")} title="2D 矩形框 (R)">
                  <Square className="mr-1 size-3.5" />框
                </Button>
              )}
              {task.spec.geometry_types.includes("polygon") && (
                <Button size="sm" variant={tool === "polygon" ? "default" : "outline"} onClick={() => setTool("polygon")} title="多边形 (P)">
                  <Pentagon className="mr-1 size-3.5" />多边形
                </Button>
              )}
              {task.spec.geometry_types.includes("mask") && (
                <>
                  <Button size="sm" variant={tool === "brush" ? "default" : "outline"} onClick={() => setTool("brush")} title="分割掩码画笔 (B)">
                    <Brush className="mr-1 size-3.5" />掩码
                  </Button>
                  <Button size="sm" variant={tool === "eraser" ? "default" : "outline"} onClick={() => setTool("eraser")} title="掩码橡皮擦 (E)">
                    <Eraser className="size-3.5" />
                  </Button>
                </>
              )}
              <Button size="sm" variant="outline" disabled={undoStack.length === 0} onClick={undo} title="撤销 (Ctrl+Z)">
                <Undo2 className="size-3.5" />
              </Button>
              <Button size="sm" variant="outline" disabled={redoStack.length === 0} onClick={redo} title="重做 (Ctrl+Shift+Z)">
                <Redo2 className="size-3.5" />
              </Button>
              <Button size="sm" variant={dirty ? "default" : "outline"} disabled={!dirty || saveItemMutation.isPending} onClick={() => void flushCurrentSave()}>
                <Save className="mr-1 size-3.5" />
                {saveItemMutation.isPending ? "自动保存中…" : dirty ? "立即保存" : "已自动保存"}
              </Button>
              <Button size="sm" variant="outline" disabled={submitTaskMutation.isPending} onClick={() => submitTaskMutation.mutate()}>
                提交审核
              </Button>
            </>
          )}

          {isAdmin && task.status === "approved" && (
            <Dialog open={publishOpen} onOpenChange={setPublishOpen}>
              <DialogTrigger render={<Button size="sm" />}>
                <PackageCheck className="mr-1.5 size-3.5" />
                封版产出可训练数据集
              </DialogTrigger>
              <DialogContent className="sm:max-w-md">
                <DialogHeader>
                  <DialogTitle>封版产出已审核数据集版本</DialogTitle>
                  <DialogDescription>
                    将零拷贝复用原图对象收据，生成标准 COCO JSON、索引掩码 PNG 与审核收据，产出 published + verified + review=approved 版本，可直接进入 M3 训练。
                  </DialogDescription>
                </DialogHeader>
                <label className="block space-y-1 text-label">
                  <span>新版本标签</span>
                  <Input value={publishLabel} onChange={(e) => setPublishLabel(e.target.value)} placeholder="如 v2-labeled" />
                </label>
                {publishVersionMutation.error && (
                  <p role="alert" className="text-caption text-destructive">{publishVersionMutation.error.message}</p>
                )}
                <DialogFooter>
                  <Button
                    type="button"
                    disabled={!publishLabel.trim() || publishVersionMutation.isPending}
                    onClick={() => publishVersionMutation.mutate()}
                  >
                    {publishVersionMutation.isPending ? "正在打包封版…" : "确认封版发布"}
                  </Button>
                </DialogFooter>
              </DialogContent>
            </Dialog>
          )}
        </div>
      </header>

      {/* Main 3-Column Workbench */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* Left: Image List */}
        <aside className="flex w-60 shrink-0 flex-col border-r">
          <div className="border-b p-2">
            <select
              aria-label="按图片状态筛选"
              className="w-full rounded-md border bg-background px-2 py-1 text-caption"
              value={statusFilter}
              onChange={(e) => {
                if (isAnnotator && dirty && currentItem) {
                  void flushCurrentSave();
                }
                setStatusFilter(e.target.value);
                setSelectedIndex(0);
              }}
            >
              <option value="">全部图片 ({items.length})</option>
              <option value="unannotated">未标注</option>
              <option value="draft">草稿</option>
              <option value="submitted">已提交</option>
              <option value="returned">已退回</option>
              <option value="approved">已通过</option>
            </select>
          </div>
          <ul className="flex-1 divide-y overflow-y-auto text-caption">
            {visibleItems.map((it, idx) => (
              <li key={it.id}>
                <button
                  type="button"
                  className={`flex w-full items-center gap-2 px-2.5 py-2 text-left hover:bg-accent/50 ${
                    currentItem?.id === it.id ? "bg-accent font-medium" : ""
                  }`}
                  onClick={() => navigateToIndex(idx)}
                >
                  <span className={`size-2 shrink-0 rounded-full ${ITEM_STATUS_COLOR[it.status]}`} />
                  <span className="min-w-0 flex-1 truncate">{it.relative_path}</span>
                  {it.ai_draft.length > 0 && <Sparkles className="size-3 shrink-0 text-amber-500" />}
                  <span className="shrink-0 tabular-nums text-muted-foreground">
                    {it.is_negative ? "无缺陷" : it.marks.length}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <div className="flex items-center justify-between border-t p-2">
            <Button size="sm" variant="outline" disabled={selectedIndex <= 0} onClick={() => navigateToIndex(selectedIndex - 1)} title="上一张 (← / A)">
              <ChevronLeft className="size-3.5" />
            </Button>
            <span className="text-caption tabular-nums">
              {visibleItems.length ? `${selectedIndex + 1} / ${visibleItems.length}` : "0 / 0"}
            </span>
            <Button
              size="sm"
              variant="outline"
              disabled={selectedIndex >= visibleItems.length - 1}
              onClick={() => navigateToIndex(selectedIndex + 1)}
              title="下一张 (→ / D)"
            >
              <ChevronRight className="size-3.5" />
            </Button>
          </div>
        </aside>

        {/* Center: Interactive 2D Canvas */}
        <div
          ref={containerRef}
          className="relative flex-1 overflow-hidden bg-zinc-950 select-none"
          onWheel={(e) => {
            e.preventDefault();
            const factor = e.deltaY < 0 ? 1.12 : 0.89;
            setZoom((z) => Math.max(0.1, Math.min(12, Number((z * factor).toFixed(3)))));
          }}
        >
          <canvas
            ref={canvasRef}
            className="h-full w-full cursor-crosshair"
            onPointerDown={handlePointerDown}
            onPointerMove={handlePointerMove}
            onPointerUp={handlePointerUp}
            onPointerCancel={handlePointerUp}
          />
          {!imageUrl && currentItem && (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-caption text-zinc-400">
              正在加载受管原图 {currentItem.relative_path}…
            </div>
          )}

          {/* Floating Zoom & Brush Bar */}
          <div className="absolute bottom-3 left-3 flex flex-wrap items-center gap-2 rounded-md border bg-background/90 px-2.5 py-1.5 text-caption shadow-sm backdrop-blur">
            <Button size="icon" variant="ghost" className="size-6" onClick={() => setZoom((z) => Math.max(0.1, z * 0.8))}>
              <ZoomOut className="size-3.5" />
            </Button>
            <span className="w-12 text-center tabular-nums">{Math.round(zoom * 100)}%</span>
            <Button size="icon" variant="ghost" className="size-6" onClick={() => setZoom((z) => Math.min(12, z * 1.25))}>
              <ZoomIn className="size-3.5" />
            </Button>
            {(tool === "brush" || tool === "eraser") && (
              <label className="flex items-center gap-1.5 border-l pl-2">
                <span>笔刷 {brushRadius}px</span>
                <input
                  type="range"
                  min={2}
                  max={64}
                  value={brushRadius}
                  onChange={(e) => setBrushRadius(Number(e.target.value))}
                />
              </label>
            )}
            <label className="flex items-center gap-1.5 border-l pl-2">
              <span>掩码透明度</span>
              <input
                type="range"
                min={0.1}
                max={0.9}
                step={0.05}
                value={maskOpacity}
                onChange={(e) => setMaskOpacity(Number(e.target.value))}
              />
            </label>
          </div>
        </div>

        {/* Right: Labels, AI Drafts, Instances & Review */}
        <aside className="flex w-76 shrink-0 flex-col gap-3 overflow-y-auto border-l p-3 text-caption">
          {task.spec.instructions && (
            <div className="rounded-md bg-muted/40 p-2">
              <p className="font-medium">标注规范</p>
              <p className="mt-0.5 whitespace-pre-wrap text-muted-foreground">{task.spec.instructions}</p>
            </div>
          )}

          {/* Label Palette */}
          <section className="space-y-1.5">
            <h2 className="font-medium text-foreground">标签列表</h2>
            <div className="grid gap-1">
              {task.spec.labels.map((l) => (
                <button
                  key={l.id}
                  type="button"
                  className={`flex items-center justify-between rounded-md border px-2 py-1.5 text-left ${
                    activeLabelId === l.id ? "border-primary bg-primary/10 font-medium" : "hover:bg-accent/50"
                  }`}
                  onClick={() => setActiveLabelId(l.id)}
                >
                  <span className="flex items-center gap-1.5">
                    <span className="size-3 rounded-full" style={{ backgroundColor: l.color }} />
                    <span>{l.name}</span>
                    <code className="text-[10px] text-muted-foreground">{l.id}</code>
                  </span>
                  {l.hotkey && <kbd className="rounded border px-1 font-mono text-[10px]">{l.hotkey}</kbd>}
                </button>
              ))}
            </div>
            {isAnnotator && task.spec.allow_empty && (
              <Button
                type="button"
                size="sm"
                variant={isNegative ? "default" : "outline"}
                className="mt-1 w-full"
                onClick={() => {
                  setMarks([]);
                  setIsNegative((v) => !v);
                  editVersionRef.current += 1;
                  setDirty(true);
                }}
              >
                {isNegative ? "✓ 已标记为无缺陷负样本 (N)" : "标记为无缺陷负样本 (N)"}
              </Button>
            )}
          </section>

          {/* AI Preannotation Drafts */}
          {currentItem && currentItem.ai_draft.length > 0 && (
            <section className="space-y-1.5 rounded-md border border-amber-500/40 bg-amber-500/5 p-2.5">
              <div className="flex items-center justify-between">
                <span className="flex items-center gap-1 font-medium text-amber-700 dark:text-amber-400">
                  <Sparkles className="size-3.5" />
                  AI 预标注建议 ({currentItem.ai_draft.length})
                </span>
                <Button size="icon" variant="ghost" className="size-6" onClick={() => setShowAIDraft((v) => !v)}>
                  {showAIDraft ? <Eye className="size-3.5" /> : <EyeOff className="size-3.5" />}
                </Button>
              </div>
              {currentItem.ai_draft_meta?.note && (
                <p className="text-muted-foreground">{currentItem.ai_draft_meta.note}</p>
              )}
              {isAnnotator && (
                <Button size="sm" variant="outline" className="w-full" onClick={acceptAllAIDrafts}>
                  一键采纳全部 AI 草稿
                </Button>
              )}
            </section>
          )}

          {/* Current Image Instances */}
          <section className="space-y-1.5">
            <div className="flex items-center justify-between">
              <h2 className="font-medium text-foreground">当前图标注实例 ({marks.length})</h2>
              {isAnnotator && selectedMark?.type === "polygon" && task.spec.geometry_types.includes("mask") && (
                <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" onClick={convertSelectedPolygonToMask}>
                  转为掩码
                </Button>
              )}
              {isAnnotator && selectedMark?.type === "mask" && task.spec.geometry_types.includes("polygon") && (
                <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" onClick={convertSelectedMaskToPolygon}>
                  提取多边形
                </Button>
              )}
            </div>
            <ul className="max-h-48 space-y-1 overflow-y-auto">
              {marks.map((m) => {
                const l = labelById.get(m.label_id);
                return (
                  <li
                    key={m.id}
                    className={`flex items-center justify-between rounded border px-2 py-1 ${
                      selectedMarkId === m.id ? "border-primary bg-primary/10" : ""
                    }`}
                  >
                    <button type="button" className="flex min-w-0 flex-1 items-center gap-1.5 text-left" onClick={() => setSelectedMarkId(m.id)}>
                      <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: l?.color ?? "#ef4444" }} />
                      <span className="truncate">{l?.name ?? m.label_id}</span>
                      <span className="rounded bg-muted px-1 text-[10px] uppercase">{m.type}</span>
                    </button>
                    {isAnnotator && (
                      <Button
                        size="icon"
                        variant="ghost"
                        className="size-5"
                        onClick={() => {
                          commitMarks(marks.filter((item) => item.id !== m.id));
                          if (selectedMarkId === m.id) setSelectedMarkId(null);
                        }}
                      >
                        <Trash2 className="size-3" />
                      </Button>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>

          {/* Reviewer Controls */}
          {currentItem?.review_note && (
            <div className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-destructive">
              审核意见：{currentItem.review_note}
            </div>
          )}

          {isReviewer && currentItem && (
            <section className="space-y-2 border-t pt-3">
              <h2 className="font-medium text-foreground">人工审核</h2>
              <Input
                value={reviewNote}
                onChange={(e) => setReviewNote(e.target.value)}
                placeholder="退回时必填问题说明…"
              />
              <div className="grid grid-cols-2 gap-1.5">
                <Button
                  size="sm"
                  disabled={reviewItemMutation.isPending}
                  onClick={() => reviewItemMutation.mutate({ approve: true })}
                >
                  <Check className="mr-1 size-3.5" />通过本图
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!reviewNote.trim() || reviewItemMutation.isPending}
                  onClick={() => reviewItemMutation.mutate({ approve: false })}
                >
                  <X className="mr-1 size-3.5" />退回本图
                </Button>
              </div>
              <div className="grid grid-cols-2 gap-1.5 pt-1">
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={reviewTaskMutation.isPending}
                  onClick={() => reviewTaskMutation.mutate({ approve: true, approveAll: true })}
                >
                  整批审核通过
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  disabled={!reviewNote.trim() || reviewTaskMutation.isPending}
                  onClick={() => reviewTaskMutation.mutate({ approve: false })}
                >
                  退回返修
                </Button>
              </div>
            </section>
          )}

          {(saveItemMutation.error || submitTaskMutation.error || reviewItemMutation.error || reviewTaskMutation.error) && (
            <p role="alert" className="text-destructive">
              {(saveItemMutation.error ?? submitTaskMutation.error ?? reviewItemMutation.error ?? reviewTaskMutation.error)?.message}
            </p>
          )}
        </aside>
      </div>
    </div>
  );
}
