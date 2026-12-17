// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  cursorForHandle,
  getBBoxHandles,
  hitTestBBoxHandle,
  hitTestMarks,
  markOriginAfterEdit,
  moveBBox,
  partitionAIDrafts,
  promoteAIDraftToMark,
  resizeBBox,
  updateMarkLabel,
} from "./geometry";
import type { AnnotationMark } from "./types";

describe("annotation bbox geometry helpers", () => {
  it("computes all 8 handles and hit-tests in zoom-adjusted coordinates", () => {
    const bbox: [number, number, number, number] = [100, 50, 80, 40];
    const handles = getBBoxHandles(bbox);
    expect(handles).toHaveLength(8);
    expect(handles.find((h) => h.handle === "nw")).toEqual({ handle: "nw", x: 100, y: 50 });
    expect(handles.find((h) => h.handle === "se")).toEqual({ handle: "se", x: 180, y: 90 });
    expect(handles.find((h) => h.handle === "n")).toEqual({ handle: "n", x: 140, y: 50 });

    expect(hitTestBBoxHandle(bbox, 102, 51, 1)).toBe("nw");
    expect(hitTestBBoxHandle(bbox, 180, 70, 1)).toBe("e");
    // Zoomed out (0.5x): 12 image px corresponds to 6 screen px <= 8 screen px threshold
    expect(hitTestBBoxHandle(bbox, 112, 50, 0.5)).toBe("nw");
    // Zoomed in (2x): 6 image px corresponds to 12 screen px > 8 screen px threshold
    expect(hitTestBBoxHandle(bbox, 106, 50, 2)).toBeNull();

    expect(cursorForHandle("nw")).toBe("nwse-resize");
    expect(cursorForHandle("ne")).toBe("nesw-resize");
    expect(cursorForHandle("n")).toBe("ns-resize");
    expect(cursorForHandle("e")).toBe("ew-resize");
  });

  it("moves bbox while preserving width/height and clamping within image bounds", () => {
    expect(moveBBox([100, 100, 50, 40], 25.24, -10.16, 512, 512)).toEqual([125.2, 89.8, 50, 40]);
    // Clamps to right/bottom boundary without shrinking box
    expect(moveBBox([400, 450, 80, 60], 200, 200, 512, 512)).toEqual([432, 452, 80, 60]);
    // Clamps to top/left boundary without shrinking box
    expect(moveBBox([20, 15, 80, 60], -100, -100, 512, 512)).toEqual([0, 0, 80, 60]);
  });

  it("resizes bbox from all 8 handles with image bounds and minimum size protection", () => {
    const orig: [number, number, number, number] = [100, 100, 80, 60]; // x2=180, y2=160
    expect(resizeBBox(orig, "nw", 80, 70, 512, 512)).toEqual([80, 70, 100, 90]);
    expect(resizeBBox(orig, "ne", 220, 80, 512, 512)).toEqual([100, 80, 120, 80]);
    expect(resizeBBox(orig, "se", 250, 200, 512, 512)).toEqual([100, 100, 150, 100]);
    expect(resizeBBox(orig, "sw", 60, 210, 512, 512)).toEqual([60, 100, 120, 110]);
    expect(resizeBBox(orig, "n", 140, 50, 512, 512)).toEqual([100, 50, 80, 110]);
    expect(resizeBBox(orig, "s", 140, 210, 512, 512)).toEqual([100, 100, 80, 110]);
    expect(resizeBBox(orig, "w", 50, 130, 512, 512)).toEqual([50, 100, 130, 60]);
    expect(resizeBBox(orig, "e", 240, 130, 512, 512)).toEqual([100, 100, 140, 60]);

    // Never inverts or collapses below MIN_BBOX_SIZE (2px)
    expect(resizeBBox(orig, "w", 300, 130, 512, 512)).toEqual([178, 100, 2, 60]);
    expect(resizeBBox(orig, "e", 10, 130, 512, 512)).toEqual([100, 100, 2, 60]);
    expect(resizeBBox(orig, "n", 140, 300, 512, 512)).toEqual([100, 158, 80, 2]);
    expect(resizeBBox(orig, "s", 140, 10, 512, 512)).toEqual([100, 100, 80, 2]);

    // Clamps strictly to image bounds
    expect(resizeBBox(orig, "nw", -50, -30, 512, 512)).toEqual([0, 0, 180, 160]);
    expect(resizeBBox(orig, "se", 999, 999, 512, 512)).toEqual([100, 100, 412, 412]);
  });

  it("prefers smaller enclosing boxes during hit-testing so nested boxes remain selectable", () => {
    const big: AnnotationMark = { id: "big", label_id: "a", type: "bbox", bbox: [0, 0, 300, 300] };
    const small: AnnotationMark = { id: "small", label_id: "b", type: "bbox", bbox: [50, 50, 40, 40] };
    expect(hitTestMarks([small, big], 60, 60)?.id).toBe("small");
    expect(hitTestMarks([big, small], 10, 10)?.id).toBe("big");
    expect(hitTestMarks([big, small], 400, 400)).toBeNull();
  });

  it("promotes AI drafts preserving id, partitions without duplicates, and upgrades origin on edit", () => {
    const d1: AnnotationMark = { id: "ai_1", label_id: "copper", type: "bbox", bbox: [10, 10, 30, 30], origin: "ai_draft", score: 0.92 };
    const d2: AnnotationMark = { id: "ai_2", label_id: "stain", type: "bbox", bbox: [80, 80, 40, 40], origin: "ai_draft", score: 0.81 };
    const d3: AnnotationMark = { id: "ai_3", label_id: "stain", type: "bbox", bbox: [200, 200, 30, 30], origin: "ai_draft" };

    const promoted = promoteAIDraftToMark(d1, [], () => "fallback_id");
    expect(promoted.id).toBe("ai_1");
    expect(promoted.origin).toBe("ai_accepted");

    // Duplicate promotion falls back to generated id
    const dupPromoted = promoteAIDraftToMark(d1, [promoted], () => "fallback_id");
    expect(dupPromoted.id).toBe("fallback_id");

    const parts = partitionAIDrafts([d1, d2, d3], [promoted], new Set(["ai_3"]));
    expect(parts.accepted.map((m) => m.id)).toEqual(["ai_1"]);
    expect(parts.pending.map((m) => m.id)).toEqual(["ai_2"]);
    expect(parts.dismissed.map((m) => m.id)).toEqual(["ai_3"]);

    expect(markOriginAfterEdit("ai_accepted")).toBe("ai_modified");
    expect(markOriginAfterEdit("ai_modified")).toBe("ai_modified");
    expect(markOriginAfterEdit("human")).toBe("human");
    expect(markOriginAfterEdit(undefined)).toBe("human");

    const relabeled = updateMarkLabel([promoted], "ai_1", "stain");
    expect(relabeled.changed).toBe(true);
    expect(relabeled.marks[0]).toMatchObject({ id: "ai_1", label_id: "stain", origin: "ai_modified" });

    const noop = updateMarkLabel(relabeled.marks, "ai_1", "stain");
    expect(noop.changed).toBe(false);
  });
});
