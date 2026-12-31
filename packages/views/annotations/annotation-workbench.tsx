"use client";

import { AskAgent, SourceLink, withSource } from "../navigation/source-link";
import { currentPath } from "../navigation";
import { displayText } from "../common/display-text";
import { TrainingActions } from "./dataset-actions";
import { useT } from "../i18n";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Brush,
  Check,
  ChevronLeft,
  ChevronRight,
  Eraser,
  Eye,
  EyeOff,
  MousePointer2,
  PackageCheck,
  Pencil,
  Pentagon,
  Redo2,
  RotateCcw,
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
  bboxesEqual,
  bboxFromPolygons,
  binaryMaskToCocoRLE,
  binaryMaskToPolygon,
  cocoRLEToBinaryMask,
  cursorForHandle,
  getBBoxHandles,
  hitTestBBoxHandle,
  hitTestMarks,
  INLINE_RLE_MAX_BYTES,
  markOriginAfterEdit,
  moveBBox,
  partitionAIDrafts,
  polygonArea,
  polygonsToBinaryMask,
  promoteAIDraftToMark,
  resizeBBox,
  round1,
  safeRandomUUID,
  updateMarkLabel,
  type AnnotationMark,
  type AnnotationTaskItem,
  type BBox,
  type BBoxHandle,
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
import { useNavigation } from "../navigation";
import { ModelPreannotateDialog } from "./model-preannotate-dialog";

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
  const { t } = useT("assets");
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
  const [dismissedDraftIdsByItem, setDismissedDraftIdsByItem] = useState<Record<string, string[]>>({});
  const [canvasCursor, setCanvasCursor] = useState<string>("crosshair");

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
  const marksRef = useRef<AnnotationMark[]>([]);
  const spacePressedRef = useRef(false);
  const latestRevisionRef = useRef<number>(1);
  const editVersionRef = useRef<number>(0);
  const autoSaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const saveQueueRef = useRef<Promise<unknown>>(Promise.resolve());
  const dragStateRef = useRef<{
    kind: "none" | "pan" | "bbox" | "brush" | "move_vertex" | "move_bbox" | "resize_bbox";
    startX: number;
    startY: number;
    origPanX?: number;
    origPanY?: number;
    markId?: string;
    ringIdx?: number;
    ptIdx?: number;
    handle?: BBoxHandle;
    origBBox?: BBox;
    beforeMarks?: AnnotationMark[];
    hasMoved?: boolean;
    promotedDraft?: boolean;
    maskBuf?: Uint8Array;
  }>({ kind: "none", startX: 0, startY: 0 });

  useEffect(() => {
    marksRef.current = marks;
  }, [marks]);

  const visibleItems = useMemo(
    () => (statusFilter ? items.filter((it) => it.status === statusFilter) : items),
    [items, statusFilter],
  );
  const currentItem = visibleItems[selectedIndex] ?? visibleItems[0] ?? null;

  const currentDismissedSet = useMemo(
    () => new Set(currentItem ? (dismissedDraftIdsByItem[currentItem.id] ?? []) : []),
    [currentItem, dismissedDraftIdsByItem],
  );

  const partitionedDrafts = useMemo(
    () => partitionAIDrafts(currentItem?.ai_draft ?? [], marks, currentDismissedSet),
    [currentItem?.ai_draft, marks, currentDismissedSet],
  );

  useEffect(() => {
    if (task && !activeLabelId && task.spec.labels.length > 0) {
      setActiveLabelId(task.spec.labels[0]!.id);
    }
    if (task && !publishLabel) {
      setPublishLabel(`${task.version_label || "v1"}-labeled`);
    }
  }, [task, activeLabelId, publishLabel]);

  // Keep resting cursor synced with active tool / annotator permissions
  useEffect(() => {
    if (dragStateRef.current.kind !== "none") return;
    if (spacePressedRef.current || !isAnnotator || tool === "select") {
      setCanvasCursor("grab");
    } else {
      setCanvasCursor("crosshair");
    }
  }, [tool, isAnnotator]);

  // Sync local editor state ONLY when switching to a different image item so
  // background auto-save responses never clobber in-progress edits.
  const loadedItemIdRef = useRef<string | null>(null);
  useEffect(() => {
    if (!currentItem || !task) return;
    if (loadedItemIdRef.current === currentItem.id) {
      if (currentItem.revision > latestRevisionRef.current) {
        latestRevisionRef.current = currentItem.revision;
      }
      return;
    }
    loadedItemIdRef.current = currentItem.id;
    latestRevisionRef.current = currentItem.revision;
    editVersionRef.current = 0;
    marksRef.current = currentItem.marks;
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

    // Default to select mode on images with pending AI drafts so boxes are immediately editable;
    // otherwise default to the first supported drawing geometry.
    const dismissed = new Set(dismissedDraftIdsByItem[currentItem.id] ?? []);
    const { pending } = partitionAIDrafts(currentItem.ai_draft, currentItem.marks, dismissed);
    if (pending.length > 0) {
      setTool("select");
    } else if (task.spec.geometry_types.includes("bbox")) {
      setTool("bbox");
    } else if (task.spec.geometry_types.includes("polygon")) {
      setTool("polygon");
    } else if (task.spec.geometry_types.includes("mask")) {
      setTool("brush");
    } else {
      setTool("select");
    }
  }, [currentItem?.id, currentItem?.revision, task, dismissedDraftIdsByItem]);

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
      marksRef.current = next;
      setMarks(next);
      setIsNegative(false);
      editVersionRef.current += 1;
      setDirty(true);
    },
    [marks],
  );

  const dismissDraftId = useCallback((itemId: string, draftId: string) => {
    setDismissedDraftIdsByItem((prev) => {
      const existing = prev[itemId] ?? [];
      if (existing.includes(draftId)) return prev;
      return { ...prev, [itemId]: [...existing, draftId] };
    });
  }, []);

  const restoreDraftId = useCallback((itemId: string, draftId: string) => {
    setDismissedDraftIdsByItem((prev) => {
      const existing = prev[itemId] ?? [];
      if (!existing.includes(draftId)) return prev;
      return { ...prev, [itemId]: existing.filter((id) => id !== draftId) };
    });
  }, []);

  const restoreAllDismissedDrafts = useCallback((itemId: string) => {
    setDismissedDraftIdsByItem((prev) => {
      if (!(itemId in prev)) return prev;
      const next = { ...prev };
      delete next[itemId];
      return next;
    });
  }, []);

  const deleteMarkById = useCallback(
    (markId: string) => {
      commitMarks(marks.filter((item) => item.id !== markId));
      setSelectedMarkId((prev) => (prev === markId ? null : prev));
      if (currentItem && currentItem.ai_draft.some((d) => d.id === markId)) {
        dismissDraftId(currentItem.id, markId);
      }
    },
    [commitMarks, marks, currentItem, dismissDraftId],
  );

  const handleChangeMarkLabel = useCallback(
    (markId: string, nextLabelId: string) => {
      const { marks: next, changed } = updateMarkLabel(marks, markId, nextLabelId);
      if (changed) commitMarks(next);
    },
    [marks, commitMarks],
  );

  const selectOrApplyLabel = useCallback(
    (labelId: string) => {
      setActiveLabelId(labelId);
      if (isAnnotator && tool === "select" && selectedMarkId) {
        const { marks: next, changed } = updateMarkLabel(marks, selectedMarkId, labelId);
        if (changed) commitMarks(next);
      }
    },
    [isAnnotator, tool, selectedMarkId, marks, commitMarks],
  );

  const undo = useCallback(() => {
    if (undoStack.length === 0) return;
    const prev = undoStack[undoStack.length - 1]!;
    setRedoStack((r) => [...r, marks]);
    setUndoStack((u) => u.slice(0, -1));
    marksRef.current = prev;
    setMarks(prev);
    editVersionRef.current += 1;
    setDirty(true);
  }, [undoStack, marks]);

  const redo = useCallback(() => {
    if (redoStack.length === 0) return;
    const next = redoStack[redoStack.length - 1]!;
    setUndoStack((u) => [...u, marks]);
    setRedoStack((r) => r.slice(0, -1));
    marksRef.current = next;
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
      nav.push(withSource(paths.assetDetail(res.task.asset_id, res.version_id), currentPath(nav)));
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

  // Keyboard shortcuts (including Space-hold to pan)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLSelectElement) {
        return;
      }
      if (e.code === "Space") {
        e.preventDefault();
        if (!spacePressedRef.current) {
          spacePressedRef.current = true;
          if (dragStateRef.current.kind === "none") setCanvasCursor("grab");
        }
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
            marksRef.current = [];
            setMarks([]);
            setIsNegative((v) => !v);
            editVersionRef.current += 1;
            setDirty(true);
          }
          break;
        case "escape":
          setDraftPoly([]);
          setDraftBox(null);
          draftBoxRef.current = null;
          setSelectedMarkId(null);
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
            deleteMarkById(selectedMarkId);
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
          if (hit) selectOrApplyLabel(hit.id);
        }
      }
    };
    const onKeyUp = (e: KeyboardEvent) => {
      if (e.code === "Space") {
        spacePressedRef.current = false;
        if (dragStateRef.current.kind === "none") {
          setCanvasCursor(!isAnnotator || tool === "select" ? "grab" : "crosshair");
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("keyup", onKeyUp);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("keyup", onKeyUp);
    };
  }, [
    task,
    isAnnotator,
    tool,
    draftPoly,
    activeLabelId,
    marks,
    selectedMarkId,
    selectedIndex,
    navigateToIndex,
    undo,
    redo,
    commitMarks,
    deleteMarkById,
    selectOrApplyLabel,
    flushCurrentSave,
  ]);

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
        const scoreSuffix = isAI && typeof m.score === "number" ? ` ${Math.round(m.score * 100)}%` : "";
        ctx.fillText(
          `${isAI ? "[AI] " : ""}${displayText(label?.name ?? m.label_id)}${scoreSuffix}`,
          x + 3 / zoom,
          Math.max(14 / zoom, y - 4 / zoom),
        );
        if (isSelected && isAnnotator && tool === "select") {
          ctx.setLineDash([]);
          const hs = 7 / zoom;
          ctx.fillStyle = "#ffffff";
          ctx.strokeStyle = color;
          ctx.lineWidth = 1.5 / zoom;
          for (const handle of getBBoxHandles(m.bbox)) {
            ctx.fillRect(handle.x - hs / 2, handle.y - hs / 2, hs, hs);
            ctx.strokeRect(handle.x - hs / 2, handle.y - hs / 2, hs, hs);
          }
        }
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

    if (showAIDraft && partitionedDrafts.pending.length > 0) {
      for (const m of partitionedDrafts.pending) drawMark(m, true);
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
  }, [
    loadedImage,
    currentItem,
    marks,
    partitionedDrafts.pending,
    selectedMarkId,
    showAIDraft,
    draftBox,
    draftPoly,
    pan,
    zoom,
    activeLabelId,
    labelById,
    maskOpacity,
    isAnnotator,
    tool,
  ]);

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

  const capturePointerSafely = (target: HTMLCanvasElement, pointerId: number) => {
    try {
      target.setPointerCapture(pointerId);
    } catch {
      // Ignore in synthetic test environments
    }
  };

  const handlePointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (!currentItem) return;
    if (e.button === 1 || e.altKey || spacePressedRef.current) {
      capturePointerSafely(e.currentTarget, e.pointerId);
      dragStateRef.current = { kind: "pan", startX: e.clientX, startY: e.clientY, origPanX: pan.x, origPanY: pan.y };
      setCanvasCursor("grabbing");
      return;
    }
    const [ix, iy] = screenToImage(e.clientX, e.clientY);

    if (!isAnnotator || tool === "select") {
      // 1. Hit-test resize handles / vertices of currently selected mark first
      if (isAnnotator && selectedMarkId) {
        const sel = marks.find((m) => m.id === selectedMarkId);
        if (sel?.type === "bbox" && sel.bbox) {
          const handle = hitTestBBoxHandle(sel.bbox, ix, iy, zoom);
          if (handle) {
            capturePointerSafely(e.currentTarget, e.pointerId);
            dragStateRef.current = {
              kind: "resize_bbox",
              startX: ix,
              startY: iy,
              markId: sel.id,
              handle,
              origBBox: sel.bbox,
              beforeMarks: marks,
              hasMoved: false,
            };
            setCanvasCursor(cursorForHandle(handle));
            return;
          }
        }
        if (sel?.type === "polygon" && sel.polygons) {
          for (let ri = 0; ri < sel.polygons.length; ri++) {
            const ring = sel.polygons[ri]!;
            for (let pi = 0; pi < ring.length; pi++) {
              if (Math.hypot(ring[pi]![0] - ix, ring[pi]![1] - iy) <= 8 / zoom) {
                capturePointerSafely(e.currentTarget, e.pointerId);
                dragStateRef.current = {
                  kind: "move_vertex",
                  startX: ix,
                  startY: iy,
                  markId: sel.id,
                  ringIdx: ri,
                  ptIdx: pi,
                  beforeMarks: marks,
                  hasMoved: false,
                };
                setCanvasCursor("move");
                return;
              }
            }
          }
        }
      }

      // 2. Hit-test formal marks (prefers smaller enclosed boxes on overlap)
      const hit = hitTestMarks(marks, ix, iy, selectedMarkId);
      if (hit) {
        setSelectedMarkId(hit.id);
        if (isAnnotator && hit.type === "bbox" && hit.bbox) {
          capturePointerSafely(e.currentTarget, e.pointerId);
          dragStateRef.current = {
            kind: "move_bbox",
            startX: ix,
            startY: iy,
            markId: hit.id,
            origBBox: hit.bbox,
            beforeMarks: marks,
            hasMoved: false,
          };
          setCanvasCursor("grabbing");
        }
        return;
      }

      // 3. Hit-test pending AI preannotation drafts: click/drag promotes directly into editable mark
      if (isAnnotator && showAIDraft && partitionedDrafts.pending.length > 0) {
        const hitDraft = hitTestMarks(partitionedDrafts.pending, ix, iy);
        if (hitDraft) {
          const promoted = promoteAIDraftToMark(hitDraft, marks, () => `m_${safeRandomUUID().slice(0, 8)}`);
          const nextMarks = [...marks, promoted];
          if (promoted.type === "bbox" && promoted.bbox) {
            capturePointerSafely(e.currentTarget, e.pointerId);
            marksRef.current = nextMarks;
            setMarks(nextMarks);
            setSelectedMarkId(promoted.id);
            dragStateRef.current = {
              kind: "move_bbox",
              startX: ix,
              startY: iy,
              markId: promoted.id,
              origBBox: promoted.bbox,
              beforeMarks: marks,
              hasMoved: false,
              promotedDraft: true,
            };
            setCanvasCursor("grabbing");
          } else {
            commitMarks(nextMarks);
            setSelectedMarkId(promoted.id);
          }
          return;
        }
      }

      // 4. Blank canvas: clear selection and pan
      setSelectedMarkId(null);
      capturePointerSafely(e.currentTarget, e.pointerId);
      dragStateRef.current = { kind: "pan", startX: e.clientX, startY: e.clientY, origPanX: pan.x, origPanY: pan.y };
      setCanvasCursor("grabbing");
      return;
    }

    if (tool === "bbox") {
      capturePointerSafely(e.currentTarget, e.pointerId);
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
        Math.max(0, Math.min(currentItem.width, round1(ix))),
        Math.max(0, Math.min(currentItem.height, round1(iy))),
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
    if (!currentItem) return;

    // Hover cursor feedback when idle
    if (state.kind === "none") {
      if (spacePressedRef.current || !isAnnotator) {
        setCanvasCursor("grab");
        return;
      }
      if (tool !== "select") {
        setCanvasCursor("crosshair");
        return;
      }
      const [ix, iy] = screenToImage(e.clientX, e.clientY);
      if (selectedMarkId) {
        const sel = marks.find((m) => m.id === selectedMarkId);
        if (sel?.type === "bbox" && sel.bbox) {
          const handle = hitTestBBoxHandle(sel.bbox, ix, iy, zoom);
          if (handle) {
            setCanvasCursor(cursorForHandle(handle));
            return;
          }
        }
        if (sel?.type === "polygon" && sel.polygons) {
          for (const ring of sel.polygons) {
            for (const [vx, vy] of ring) {
              if (Math.hypot(vx - ix, vy - iy) <= 8 / zoom) {
                setCanvasCursor("move");
                return;
              }
            }
          }
        }
      }
      if (hitTestMarks(marks, ix, iy, selectedMarkId)) {
        setCanvasCursor("move");
        return;
      }
      if (showAIDraft && hitTestMarks(partitionedDrafts.pending, ix, iy)) {
        setCanvasCursor("pointer");
        return;
      }
      setCanvasCursor("grab");
      return;
    }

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

    if (state.kind === "move_bbox" && state.markId && state.origBBox) {
      const nextBox = moveBBox(
        state.origBBox,
        ix - state.startX,
        iy - state.startY,
        currentItem.width,
        currentItem.height,
      );
      if (!bboxesEqual(nextBox, state.origBBox)) {
        state.hasMoved = true;
      }
      const nextMarks = marksRef.current.map((m) =>
        m.id === state.markId
          ? {
              ...m,
              bbox: nextBox,
              area: round1(nextBox[2] * nextBox[3]),
              origin: state.hasMoved ? markOriginAfterEdit(m.origin) : m.origin,
            }
          : m,
      );
      marksRef.current = nextMarks;
      setMarks(nextMarks);
      return;
    }

    if (state.kind === "resize_bbox" && state.markId && state.origBBox && state.handle) {
      const nextBox = resizeBBox(
        state.origBBox,
        state.handle,
        ix,
        iy,
        currentItem.width,
        currentItem.height,
      );
      if (!bboxesEqual(nextBox, state.origBBox)) {
        state.hasMoved = true;
      }
      const nextMarks = marksRef.current.map((m) =>
        m.id === state.markId
          ? {
              ...m,
              bbox: nextBox,
              area: round1(nextBox[2] * nextBox[3]),
              origin: state.hasMoved ? markOriginAfterEdit(m.origin) : m.origin,
            }
          : m,
      );
      marksRef.current = nextMarks;
      setMarks(nextMarks);
      return;
    }

    if (state.kind === "move_vertex" && state.markId != null && state.ringIdx != null && state.ptIdx != null) {
      const nx = Math.max(0, Math.min(currentItem.width, round1(ix)));
      const ny = Math.max(0, Math.min(currentItem.height, round1(iy)));
      state.hasMoved = true;
      const nextMarks = marksRef.current.map((m) => {
        if (m.id !== state.markId || !m.polygons) return m;
        const nextPolys = m.polygons.map((r, ri) =>
          ri === state.ringIdx ? r.map((pt, pi) => (pi === state.ptIdx ? ([nx, ny] as [number, number]) : pt)) : r,
        );
        return {
          ...m,
          polygons: nextPolys,
          bbox: bboxFromPolygons(nextPolys),
          area: nextPolys.reduce((acc, r) => acc + polygonArea(r), 0),
          origin: markOriginAfterEdit(m.origin),
        };
      });
      marksRef.current = nextMarks;
      setMarks(nextMarks);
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
    setCanvasCursor(spacePressedRef.current || !isAnnotator || tool === "select" ? "grab" : "crosshair");
    const finalBox = draftBoxRef.current;
    draftBoxRef.current = null;
    setDraftBox(null);
    if (!currentItem) return;

    if (
      (state.kind === "move_bbox" || state.kind === "resize_bbox" || state.kind === "move_vertex") &&
      (state.hasMoved || state.promotedDraft) &&
      state.beforeMarks
    ) {
      setUndoStack((prev) => [...prev.slice(-29), state.beforeMarks!]);
      setRedoStack([]);
      setIsNegative(false);
      editVersionRef.current += 1;
      setDirty(true);
      return;
    }

    const labelId = activeLabelId || task?.spec.labels[0]?.id || "";
    if (state.kind === "bbox" && finalBox && finalBox[2] >= 2 && finalBox[3] >= 2 && labelId) {
      const next: AnnotationMark = {
        id: `m_${safeRandomUUID().slice(0, 8)}`,
        label_id: labelId,
        type: "bbox",
        bbox: [round1(finalBox[0]), round1(finalBox[1]), round1(finalBox[2]), round1(finalBox[3])],
        area: round1(finalBox[2] * finalBox[3]),
        origin: "human",
      };
      commitMarks([...marks, next]);
      setSelectedMarkId(next.id);
    }

    if (state.kind === "brush" && state.maskBuf && state.markId) {
      const { counts, area, bbox } = binaryMaskToCocoRLE(state.maskBuf, currentItem.width, currentItem.height);
      const existing = marks.find((m) => m.id === state.markId);
      const others = marks.filter((m) => m.id !== state.markId);
      if (area === 0) {
        commitMarks(others);
        if (selectedMarkId === state.markId) setSelectedMarkId(null);
      } else {
        const nextMark: AnnotationMark = {
          id: state.markId,
          label_id: existing?.label_id ?? activeLabelId,
          type: "mask",
          mask: { encoding: "coco_rle", size: [currentItem.height, currentItem.width], counts },
          bbox,
          area,
          origin: existing ? markOriginAfterEdit(existing.origin) : "human",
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
              origin: markOriginAfterEdit(m.origin),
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
              origin: markOriginAfterEdit(m.origin),
            }
          : m,
      ),
    );
  };

  const acceptSingleAIDraft = (draft: AnnotationMark, switchToSelect = false) => {
    if (!currentItem) return;
    const existing = marks.find((m) => m.id === draft.id);
    if (existing) {
      setSelectedMarkId(existing.id);
      if (switchToSelect) setTool("select");
      return;
    }
    const promoted = promoteAIDraftToMark(draft, marks, () => `m_${safeRandomUUID().slice(0, 8)}`);
    commitMarks([...marks, promoted]);
    setSelectedMarkId(promoted.id);
    restoreDraftId(currentItem.id, draft.id);
    if (switchToSelect) setTool("select");
  };

  const acceptAllPendingAIDrafts = () => {
    if (!currentItem || partitionedDrafts.pending.length === 0) return;
    const nextMarks = [...marks];
    for (const draft of partitionedDrafts.pending) {
      nextMarks.push(promoteAIDraftToMark(draft, nextMarks, () => `m_${safeRandomUUID().slice(0, 8)}`));
    }
    commitMarks(nextMarks);
    setTool("select");
  };

  if (taskQuery.isPending || itemsQuery.isPending) {
    return <p role="status" className="p-6 text-body text-muted-foreground">{t($ => $.labeling.loading_canvas)}</p>;
  }
  if (!task) {
    return <p role="alert" className="p-6 text-body text-destructive">{t($ => $.labeling.missing_task)}</p>;
  }

  const selectedMark = marks.find((m) => m.id === selectedMarkId) ?? null;

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-background">
      {/* Top Toolbar */}
      <header className="flex max-h-[40dvh] shrink-0 flex-wrap items-center justify-between gap-2 overflow-y-auto border-b px-3 py-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <SourceLink fallback={paths.annotations()} label={t($ => $.flow.back)} />
          <AskAgent topic="annotations" name={task.title} />
          {task.status === "published" && task.output_version_id && <TrainingActions assetId={task.asset_id} versionId={task.output_version_id} />}
          <span className="text-muted-foreground">/</span>
          <h1 className="max-w-xs truncate text-body font-medium">{displayText(task.title)}</h1>
          <span className="rounded-full border px-2 py-0.5 text-caption">{t($ => $.flow[task.status])}</span>
          <span className="text-caption text-muted-foreground tabular-nums">
            {t($ => $.labeling.annotated)} {task.completed_items}/{task.total_items} {t($ => $.labeling.passed)} {task.approved_items}/{task.total_items}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {isAnnotator && (
            <>
              <Button size="sm" variant={tool === "select" ? "default" : "outline"} onClick={() => setTool("select")} title={t($ => $.labeling.select)}>
                <MousePointer2 className="size-3.5" />
              </Button>
              {task.spec.geometry_types.includes("bbox") && (
                <Button size="sm" variant={tool === "bbox" ? "default" : "outline"} onClick={() => setTool("bbox")} title={t($ => $.labeling.rectangle)}>
                  <Square className="mr-1 size-3.5" />{t($ => $.labeling.box)}
                </Button>
              )}
              {task.spec.geometry_types.includes("polygon") && (
                <Button size="sm" variant={tool === "polygon" ? "default" : "outline"} onClick={() => setTool("polygon")} title={t($ => $.labeling.polygon_tool)}>
                  <Pentagon className="mr-1 size-3.5" />{t($ => $.labeling.polygon)}
                </Button>
              )}
              {task.spec.geometry_types.includes("mask") && (
                <>
                  <Button size="sm" variant={tool === "brush" ? "default" : "outline"} onClick={() => setTool("brush")} title={t($ => $.labeling.brush_tool)}>
                    <Brush className="mr-1 size-3.5" />{t($ => $.labeling.mask)}
                  </Button>
                  <Button size="sm" variant={tool === "eraser" ? "default" : "outline"} onClick={() => setTool("eraser")} title={t($ => $.labeling.eraser)}>
                    <Eraser className="size-3.5" />
                  </Button>
                </>
              )}
              <Button size="sm" variant="outline" disabled={undoStack.length === 0} onClick={undo} title={t($ => $.labeling.undo)}>
                <Undo2 className="size-3.5" />
              </Button>
              <Button size="sm" variant="outline" disabled={redoStack.length === 0} onClick={redo} title={t($ => $.labeling.redo)}>
                <Redo2 className="size-3.5" />
              </Button>
              <Button size="sm" variant={dirty ? "default" : "outline"} disabled={!dirty || saveItemMutation.isPending} onClick={() => void flushCurrentSave()}>
                <Save className="mr-1 size-3.5" />
                {saveItemMutation.isPending ? t($ => $.labeling.save_busy) : dirty ? t($ => $.labeling.save_now) : t($ => $.labeling.saved)}
              </Button>
              <ModelPreannotateDialog workspaceId={wsId} taskId={task.id} taskTitle={task.title} />
              <Button size="sm" variant="outline" disabled={submitTaskMutation.isPending} onClick={() => submitTaskMutation.mutate()}>
                {t($ => $.labeling.submit)}
              </Button>
            </>
          )}

          {isAdmin && task.status === "approved" && (
            <Dialog open={publishOpen} onOpenChange={setPublishOpen}>
              <DialogTrigger render={<Button size="sm" />}>
                <PackageCheck className="mr-1.5 size-3.5" />
                {t($ => $.labeling.finalize)}
              </DialogTrigger>
              <DialogContent className="sm:max-w-md">
                <DialogHeader>
                  <DialogTitle>{t($ => $.labeling.publish)}</DialogTitle>
                  <DialogDescription>
                    {t($ => $.labeling.publish_hint)}
                  </DialogDescription>
                </DialogHeader>
                <label className="block space-y-1 text-label">
                  <span>{t($ => $.labeling.new_version)}</span>
                  <Input value={publishLabel} onChange={(e) => setPublishLabel(e.target.value)} placeholder={t($ => $.labeling.version_example)} />
                </label>
                {publishVersionMutation.error && (
                  <p role="alert" className="text-caption text-destructive">{displayText(publishVersionMutation.error.message)}</p>
                )}
                <DialogFooter>
                  <Button
                    type="button"
                    disabled={!publishLabel.trim() || publishVersionMutation.isPending}
                    onClick={() => publishVersionMutation.mutate()}
                  >
                    {publishVersionMutation.isPending ? t($ => $.labeling.publishing) : t($ => $.labeling.finalize)}
                  </Button>
                </DialogFooter>
              </DialogContent>
            </Dialog>
          )}
        </div>
      </header>

      {/* Main 3-Column Workbench */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto lg:flex-row lg:overflow-hidden">
        {/* Left: Image List */}
        <aside className="flex h-56 w-full shrink-0 flex-col border-b lg:h-auto lg:w-60 lg:border-r lg:border-b-0">
          <div className="border-b p-2">
            <select
              aria-label={t($ => $.labeling.image_filter)}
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
              <option value="">{t($ => $.labeling.all_images)}{items.length})</option>
              <option value="unannotated">{t($ => $.labeling.unmarked)}</option>
              <option value="draft">{t($ => $.labeling.draft_label)}</option>
              <option value="submitted">{t($ => $.labeling.submitted)}</option>
              <option value="returned">{t($ => $.labeling.returned_label)}</option>
              <option value="approved">{t($ => $.labeling.approved_label)}</option>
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
                  <span className="min-w-0 flex-1 truncate">{displayText(it.relative_path)}</span>
                  {it.ai_draft.length > 0 && <Sparkles className="size-3 shrink-0 text-amber-500" />}
                  <span className="shrink-0 tabular-nums text-muted-foreground">
                    {it.is_negative ? t($ => $.labeling.no_defects) : it.marks.length}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <div className="flex items-center justify-between border-t p-2">
            <Button size="sm" variant="outline" disabled={selectedIndex <= 0} onClick={() => navigateToIndex(selectedIndex - 1)} title={t($ => $.labeling.previous)}>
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
              title={t($ => $.labeling.next)}
            >
              <ChevronRight className="size-3.5" />
            </Button>
          </div>
        </aside>

        {/* Center: Interactive 2D Canvas */}
        <div
          ref={containerRef}
          className="relative order-first h-[50dvh] min-w-0 shrink-0 overflow-hidden bg-zinc-950 select-none lg:order-none lg:h-auto lg:flex-1"
          onWheel={(e) => {
            e.preventDefault();
            const factor = e.deltaY < 0 ? 1.12 : 0.89;
            setZoom((z) => Math.max(0.1, Math.min(12, Number((z * factor).toFixed(3)))));
          }}
        >
          <canvas
            ref={canvasRef}
            className="h-full w-full"
            style={{ cursor: canvasCursor }}
            onPointerDown={handlePointerDown}
            onPointerMove={handlePointerMove}
            onPointerUp={handlePointerUp}
            onPointerCancel={handlePointerUp}
          />
          {!imageUrl && currentItem && (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-caption text-zinc-400">
              {t($ => $.labeling.loading_image)} {displayText(currentItem.relative_path)}…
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
                <span>{t($ => $.labeling.brush)} {brushRadius}{t($ => $.labeling.pixels)}</span>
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
              <span>{t($ => $.labeling.opacity)}</span>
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
        <aside className="flex min-w-0 shrink-0 flex-col gap-3 p-3 text-caption wrap-anywhere lg:w-76 lg:overflow-y-auto lg:border-l">
          {task.spec.instructions && (
            <div className="rounded-md bg-muted/40 p-2">
              <p className="font-medium">{t($ => $.labeling.spec)}</p>
              <p className="mt-0.5 whitespace-pre-wrap text-muted-foreground">{displayText(task.spec.instructions)}</p>
            </div>
          )}

          {/* Label Palette */}
          <section className="space-y-1.5">
            <div className="flex items-center justify-between">
              <h2 className="font-medium text-foreground">{t($ => $.labeling.labels)}</h2>
              {isAnnotator && tool === "select" && selectedMark && (
                <span className="text-[11px] text-muted-foreground">{t($ => $.labeling.change_label)}</span>
              )}
            </div>
            <div className="grid gap-1">
              {task.spec.labels.map((l) => (
                <button
                  key={l.id}
                  type="button"
                  className={`flex items-center justify-between rounded-md border px-2 py-1.5 text-left ${
                    activeLabelId === l.id ? "border-primary bg-primary/10 font-medium" : "hover:bg-accent/50"
                  }`}
                  onClick={() => selectOrApplyLabel(l.id)}
                >
                  <span className="flex items-center gap-1.5">
                    <span className="size-3 rounded-full" style={{ backgroundColor: l.color }} />
                    <span>{l.name}</span>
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
                  marksRef.current = [];
                  setMarks([]);
                  setIsNegative((v) => !v);
                  editVersionRef.current += 1;
                  setDirty(true);
                }}
              >
                {isNegative ? t($ => $.labeling.negative_done) : t($ => $.labeling.negative_mark)}
              </Button>
            )}
          </section>

          {/* AI Preannotation Drafts */}
          {currentItem && currentItem.ai_draft.length > 0 && (
            <section className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/5 p-2.5">
              <div className="flex items-center justify-between">
                <span className="flex items-center gap-1 font-medium text-amber-700 dark:text-amber-400">
                  <Sparkles className="size-3.5" />
                  {t($ => $.labeling.suggestions)}{partitionedDrafts.pending.length}/{currentItem.ai_draft.length})
                </span>
                <Button
                  size="icon"
                  variant="ghost"
                  className="size-6"
                  title={showAIDraft ? t($ => $.labeling.hide_pending) : t($ => $.labeling.show_pending)}
                  onClick={() => setShowAIDraft((v) => !v)}
                >
                  {showAIDraft ? <Eye className="size-3.5" /> : <EyeOff className="size-3.5" />}
                </Button>
              </div>
              {currentItem.ai_draft_meta?.note && (
                <p className="text-muted-foreground">{displayText(currentItem.ai_draft_meta.note)}</p>
              )}
              {isAnnotator && partitionedDrafts.pending.length > 0 && (
                <p className="text-[11px] text-muted-foreground">
                  {t($ => $.labeling.edit_hint)}
                </p>
              )}
              <ul className="max-h-44 space-y-1 overflow-y-auto">
                {currentItem.ai_draft.map((draft, idx) => {
                  const l = labelById.get(draft.label_id);
                  const isAccepted = partitionedDrafts.acceptedIds.has(draft.id);
                  const isDismissed = !isAccepted && currentDismissedSet.has(draft.id);
                  const statusLabel = isAccepted ? t($ => $.labeling.accepted_state) : isDismissed ? t($ => $.labeling.ignored_state) : t($ => $.labeling.pending_state);
                  return (
                    <li
                      key={draft.id || `ai-${idx}`}
                      className={`flex items-center justify-between gap-1 rounded border bg-background/80 px-2 py-1 ${
                        isAccepted && selectedMarkId === draft.id ? "border-primary bg-primary/5" : ""
                      }`}
                    >
                      <button
                        type="button"
                        className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                        onClick={() => {
                          if (isAccepted) {
                            setSelectedMarkId(draft.id);
                            if (isAnnotator) setTool("select");
                          } else if (isAnnotator && !isDismissed) {
                            acceptSingleAIDraft(draft, true);
                          }
                        }}
                      >
                        <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: l?.color ?? "#ef4444" }} />
                        <span className="truncate">{displayText(l?.name ?? draft.label_id)}</span>
                        {typeof draft.score === "number" && (
                          <span className="shrink-0 tabular-nums text-[10px] text-muted-foreground">
                            {Math.round(draft.score * 100)}%
                          </span>
                        )}
                        <span
                          className={`shrink-0 rounded px-1 text-[10px] ${
                            isAccepted
                              ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400"
                              : isDismissed
                                ? "bg-muted text-muted-foreground"
                                : "bg-amber-500/15 text-amber-700 dark:text-amber-400"
                          }`}
                        >
                          {statusLabel}
                        </span>
                      </button>
                      {isAnnotator && !isAccepted && !isDismissed && (
                        <div className="flex shrink-0 items-center gap-0.5">
                          <Button
                            size="icon"
                            variant="ghost"
                            className="size-5"
                            title={t($ => $.labeling.promote)}
                            aria-label={t($ => $.labeling.edit_suggestion, { label: displayText(l?.name ?? draft.label_id) })}
                            onClick={() => acceptSingleAIDraft(draft, true)}
                          >
                            <Pencil className="size-3" />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            className="size-5"
                            title={t($ => $.labeling.take_current)}
                            aria-label={t($ => $.labeling.take_suggestion, { label: displayText(l?.name ?? draft.label_id) })}
                            onClick={() => acceptSingleAIDraft(draft, false)}
                          >
                            <Check className="size-3" />
                          </Button>
                          <Button
                            size="icon"
                            variant="ghost"
                            className="size-5"
                            title={t($ => $.labeling.skip_current)}
                            aria-label={t($ => $.labeling.skip_suggestion, { label: displayText(l?.name ?? draft.label_id) })}
                            onClick={() => dismissDraftId(currentItem.id, draft.id)}
                          >
                            <X className="size-3" />
                          </Button>
                        </div>
                      )}
                      {isAnnotator && isDismissed && (
                        <Button
                          size="icon"
                          variant="ghost"
                          className="size-5 shrink-0"
                          title={t($ => $.labeling.restore_current)}
                          aria-label={t($ => $.labeling.restore_suggestion, { label: displayText(l?.name ?? draft.label_id) })}
                          onClick={() => restoreDraftId(currentItem.id, draft.id)}
                        >
                          <RotateCcw className="size-3" />
                        </Button>
                      )}
                    </li>
                  );
                })}
              </ul>
              {isAnnotator && (
                <div className="flex flex-col gap-1">
                  <Button
                    size="sm"
                    variant="outline"
                    className="w-full"
                    disabled={partitionedDrafts.pending.length === 0}
                    onClick={acceptAllPendingAIDrafts}
                  >
                    {partitionedDrafts.pending.length > 0
                      ? t($ => $.labeling.take_all, { total: partitionedDrafts.pending.length })
                      : t($ => $.labeling.handled)}
                  </Button>
                  {partitionedDrafts.dismissed.length > 0 && (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 w-full text-[11px]"
                      onClick={() => restoreAllDismissedDrafts(currentItem.id)}
                    >
                      {t($ => $.labeling.restore)}{partitionedDrafts.dismissed.length})
                    </Button>
                  )}
                </div>
              )}
            </section>
          )}

          {/* Current Image Instances */}
          <section className="space-y-1.5">
            <div className="flex items-center justify-between">
              <h2 className="font-medium text-foreground">{t($ => $.labeling.instances)}{marks.length})</h2>
              {isAnnotator && selectedMark?.type === "polygon" && task.spec.geometry_types.includes("mask") && (
                <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" onClick={convertSelectedPolygonToMask}>
                  {t($ => $.labeling.to_mask)}
                </Button>
              )}
              {isAnnotator && selectedMark?.type === "mask" && task.spec.geometry_types.includes("polygon") && (
                <Button size="sm" variant="ghost" className="h-6 px-1.5 text-[11px]" onClick={convertSelectedMaskToPolygon}>
                  {t($ => $.labeling.to_polygon)}
                </Button>
              )}
            </div>
            <ul className="max-h-56 space-y-1 overflow-y-auto">
              {marks.map((m) => {
                const l = labelById.get(m.label_id);
                const originBadge =
                  m.origin === "ai_modified" ? t($ => $.labeling.ai_changed) : m.origin === "ai_accepted" ? "AI" : null;
                return (
                  <li
                    key={m.id}
                    className={`flex items-center justify-between gap-1 rounded border px-2 py-1 ${
                      selectedMarkId === m.id ? "border-primary bg-primary/10" : ""
                    }`}
                  >
                    <button
                      type="button"
                      className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                      onClick={() => {
                        setSelectedMarkId(m.id);
                        if (isAnnotator) setTool("select");
                      }}
                    >
                      <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: l?.color ?? "#ef4444" }} />
                      <span className="truncate">{displayText(l?.name ?? m.label_id)}</span>
                      <span className="shrink-0 rounded bg-muted px-1 text-[10px] uppercase">{m.type}</span>
                      {originBadge && (
                        <span className="shrink-0 rounded bg-amber-500/15 px-1 text-[10px] text-amber-700 dark:text-amber-400">
                          {originBadge}
                        </span>
                      )}
                    </button>
                    {isAnnotator && (
                      <div className="flex shrink-0 items-center gap-1">
                        {task.spec.labels.length > 1 && (
                          <select
                            aria-label={t($ => $.labeling.relabel, { label: displayText(l?.name ?? m.label_id) })}
                            className="h-6 max-w-20 rounded border bg-background px-1 text-[11px]"
                            value={m.label_id}
                            onChange={(e) => handleChangeMarkLabel(m.id, e.target.value)}
                          >
                            {task.spec.labels.map((opt) => (
                              <option key={opt.id} value={opt.id}>
                                {opt.name}
                              </option>
                            ))}
                          </select>
                        )}
                        <Button
                          size="icon"
                          variant="ghost"
                          className="size-5"
                          aria-label={t($ => $.labeling.remove_mark, { label: displayText(l?.name ?? m.label_id) })}
                          onClick={() => deleteMarkById(m.id)}
                        >
                          <Trash2 className="size-3" />
                        </Button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>

          {/* Reviewer Controls */}
          {currentItem?.review_note && (
            <div className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-destructive">
              {t($ => $.labeling.notes)} {currentItem.review_note}
            </div>
          )}

          {isReviewer && currentItem && (
            <section className="space-y-2 border-t pt-3">
              <h2 className="font-medium text-foreground">{t($ => $.labeling.review)}</h2>
              <Input
                value={reviewNote}
                onChange={(e) => setReviewNote(e.target.value)}
                placeholder={t($ => $.labeling.return_reason)}
              />
              <div className="grid grid-cols-2 gap-1.5">
                <Button
                  size="sm"
                  disabled={reviewItemMutation.isPending}
                  onClick={() => reviewItemMutation.mutate({ approve: true })}
                >
                  <Check className="mr-1 size-3.5" />{t($ => $.labeling.approve_image)}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!reviewNote.trim() || reviewItemMutation.isPending}
                  onClick={() => reviewItemMutation.mutate({ approve: false })}
                >
                  <X className="mr-1 size-3.5" />{t($ => $.labeling.return_image)}
                </Button>
              </div>
              <div className="grid grid-cols-2 gap-1.5 pt-1">
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={reviewTaskMutation.isPending}
                  onClick={() => reviewTaskMutation.mutate({ approve: true, approveAll: true })}
                >
                  {t($ => $.labeling.approve_batch)}
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  disabled={!reviewNote.trim() || reviewTaskMutation.isPending}
                  onClick={() => reviewTaskMutation.mutate({ approve: false })}
                >
                  {t($ => $.labeling.request_changes)}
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
