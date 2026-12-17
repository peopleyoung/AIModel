import type { AnnotationMark, AnnotationMarkOrigin } from "./types";

export type BBox = [number, number, number, number]; // [x, y, width, height]

export type BBoxHandle = "nw" | "n" | "ne" | "e" | "se" | "s" | "sw" | "w";

export const MIN_BBOX_SIZE = 2;
export const BBOX_HANDLE_HIT_PX = 8;

function clamp(v: number, lo: number, hi: number): number {
  if (hi < lo) return lo;
  return Math.max(lo, Math.min(hi, v));
}

export function round1(v: number): number {
  return Math.round(v * 10) / 10;
}

export function getBBoxHandles(bbox: BBox): { handle: BBoxHandle; x: number; y: number }[] {
  const [x, y, w, h] = bbox;
  const cx = x + w / 2;
  const cy = y + h / 2;
  const x2 = x + w;
  const y2 = y + h;
  return [
    { handle: "nw", x, y },
    { handle: "n", x: cx, y },
    { handle: "ne", x: x2, y },
    { handle: "e", x: x2, y: cy },
    { handle: "se", x: x2, y: y2 },
    { handle: "s", x: cx, y: y2 },
    { handle: "sw", x, y: y2 },
    { handle: "w", x, y: cy },
  ];
}

export function hitTestBBoxHandle(
  bbox: BBox,
  ix: number,
  iy: number,
  zoom: number,
  hitPx: number = BBOX_HANDLE_HIT_PX,
): BBoxHandle | null {
  const threshold = hitPx / Math.max(zoom, 0.05);
  let best: { handle: BBoxHandle; dist: number } | null = null;
  for (const h of getBBoxHandles(bbox)) {
    const dist = Math.hypot(h.x - ix, h.y - iy);
    if (dist <= threshold && (!best || dist < best.dist)) {
      best = { handle: h.handle, dist };
    }
  }
  return best?.handle ?? null;
}

export function cursorForHandle(handle: BBoxHandle): string {
  switch (handle) {
    case "nw":
    case "se":
      return "nwse-resize";
    case "ne":
    case "sw":
      return "nesw-resize";
    case "n":
    case "s":
      return "ns-resize";
    case "e":
    case "w":
      return "ew-resize";
  }
}

function pointInBBox(bbox: BBox, ix: number, iy: number): boolean {
  const [bx, by, bw, bh] = bbox;
  return ix >= bx && ix <= bx + bw && iy >= by && iy <= by + bh;
}

/**
 * Hit-test marks by bounding box.
 * When multiple boxes overlap at (ix, iy), prefers the smallest-area box so an
 * enclosing box cannot swallow smaller boxes inside it, with ties broken in
 * favor of the top-most (last rendered) mark. If `preferredMarkId` hits and is
 * not strictly larger than another hit, keeps it selected.
 */
export function hitTestMarks(
  marks: readonly AnnotationMark[],
  ix: number,
  iy: number,
  preferredMarkId?: string | null,
): AnnotationMark | null {
  const hits: { mark: AnnotationMark; area: number; index: number }[] = [];
  for (let i = 0; i < marks.length; i++) {
    const m = marks[i]!;
    if (!m.bbox) continue;
    if (pointInBBox(m.bbox, ix, iy)) {
      hits.push({ mark: m, area: m.bbox[2] * m.bbox[3], index: i });
    }
  }
  if (hits.length === 0) return null;
  if (hits.length === 1) return hits[0]!.mark;

  hits.sort((a, b) => {
    if (a.area !== b.area) return a.area - b.area;
    if (preferredMarkId) {
      if (a.mark.id === preferredMarkId) return -1;
      if (b.mark.id === preferredMarkId) return 1;
    }
    return b.index - a.index;
  });
  return hits[0]!.mark;
}

/**
 * Translate a bounding box by (dx, dy) while preserving its width/height and
 * clamping strictly within [0, imgWidth] x [0, imgHeight].
 */
export function moveBBox(
  orig: BBox,
  dx: number,
  dy: number,
  imgWidth: number,
  imgHeight: number,
): BBox {
  const w = clamp(orig[2], MIN_BBOX_SIZE, imgWidth);
  const h = clamp(orig[3], MIN_BBOX_SIZE, imgHeight);
  const maxX = Math.max(0, imgWidth - w);
  const maxY = Math.max(0, imgHeight - h);
  const nx = clamp(orig[0] + dx, 0, maxX);
  const ny = clamp(orig[1] + dy, 0, maxY);
  return [round1(nx), round1(ny), round1(w), round1(h)];
}

/**
 * Resize a bounding box by dragging one of its 8 handles to image point (ix, iy).
 * Enforces image bounds and minimum box dimensions without inverting edges.
 */
export function resizeBBox(
  orig: BBox,
  handle: BBoxHandle,
  ix: number,
  iy: number,
  imgWidth: number,
  imgHeight: number,
  minSize: number = MIN_BBOX_SIZE,
): BBox {
  let x1 = orig[0];
  let y1 = orig[1];
  let x2 = orig[0] + orig[2];
  let y2 = orig[1] + orig[3];

  const cx = clamp(ix, 0, imgWidth);
  const cy = clamp(iy, 0, imgHeight);
  const effMinW = Math.min(minSize, imgWidth);
  const effMinH = Math.min(minSize, imgHeight);

  if (handle.includes("w")) {
    x1 = clamp(cx, 0, x2 - effMinW);
  }
  if (handle.includes("e")) {
    x2 = clamp(cx, x1 + effMinW, imgWidth);
  }
  if (handle.includes("n")) {
    y1 = clamp(cy, 0, y2 - effMinH);
  }
  if (handle.includes("s")) {
    y2 = clamp(cy, y1 + effMinH, imgHeight);
  }

  return [round1(x1), round1(y1), round1(x2 - x1), round1(y2 - y1)];
}

export function bboxesEqual(a?: BBox | null, b?: BBox | null): boolean {
  if (!a || !b) return false;
  return a[0] === b[0] && a[1] === b[1] && a[2] === b[2] && a[3] === b[3];
}

export function markOriginAfterEdit(origin?: AnnotationMarkOrigin): AnnotationMarkOrigin {
  if (origin === "ai_accepted" || origin === "ai_modified" || origin === "ai_draft") {
    return "ai_modified";
  }
  return "human";
}

/**
 * Promote an AI preannotation draft into a human-editable formal mark.
 * Preserves `draft.id` when unique so accepted drafts stay deduplicated across
 * reloads without needing extra backend fields.
 */
export function promoteAIDraftToMark(
  draft: AnnotationMark,
  existingMarks: readonly AnnotationMark[],
  generateId: () => string,
): AnnotationMark {
  const existingIds = new Set(existingMarks.map((m) => m.id));
  const trimmed = draft.id.trim();
  const id = trimmed && trimmed.length <= 100 && !existingIds.has(trimmed) ? trimmed : generateId();
  return {
    ...draft,
    id,
    origin: "ai_accepted",
  };
}

export interface PartitionedAIDrafts {
  pending: AnnotationMark[];
  accepted: AnnotationMark[];
  dismissed: AnnotationMark[];
  acceptedIds: Set<string>;
}

/**
 * Partition AI drafts for one image into pending, accepted (already present in
 * `marks` by id), and session-dismissed buckets.
 */
export function partitionAIDrafts(
  aiDrafts: readonly AnnotationMark[],
  marks: readonly AnnotationMark[],
  dismissedIds?: ReadonlySet<string>,
): PartitionedAIDrafts {
  const acceptedIds = new Set(marks.map((m) => m.id));
  const pending: AnnotationMark[] = [];
  const accepted: AnnotationMark[] = [];
  const dismissed: AnnotationMark[] = [];
  for (const draft of aiDrafts) {
    if (acceptedIds.has(draft.id)) {
      accepted.push(draft);
    } else if (dismissedIds?.has(draft.id)) {
      dismissed.push(draft);
    } else {
      pending.push(draft);
    }
  }
  return { pending, accepted, dismissed, acceptedIds };
}

/**
 * Update the label_id of an existing mark and upgrade ai_accepted -> ai_modified.
 */
export function updateMarkLabel(
  marks: readonly AnnotationMark[],
  markId: string,
  nextLabelId: string,
): { marks: AnnotationMark[]; changed: boolean } {
  let changed = false;
  const next = marks.map((m) => {
    if (m.id !== markId || m.label_id === nextLabelId) return m;
    changed = true;
    return {
      ...m,
      label_id: nextLabelId,
      origin: markOriginAfterEdit(m.origin),
    };
  });
  return { marks: next, changed };
}
