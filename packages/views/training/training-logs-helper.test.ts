// @vitest-environment node
import { describe, expect, it } from "vitest";
import { TrainingLogSchema, type TrainingLog } from "@multica/core/api/training-schemas";
import {
  TRAINING_LOG_RETAIN_LIMIT,
  filterTrainingLogs,
  findFirstErrorLog,
  formatLogLine,
  normalizeLogLevel,
  sliceRetainedLogs,
} from "./training-logs-helper";

function makeLog(sequence: number, overrides: Partial<TrainingLog> = {}): TrainingLog {
  return TrainingLogSchema.parse({
    id: `log-${sequence}`,
    job_id: "job-1",
    workspace_id: "ws-1",
    sequence,
    level: "info",
    stage: "train",
    message: `line ${sequence}`,
    recorded_at: "2026-12-29T00:00:00Z",
    ...overrides,
  });
}

describe("training-logs-helper", () => {
  it("normalizes warn/warning and other log levels", () => {
    expect(normalizeLogLevel("warn")).toBe("warning");
    expect(normalizeLogLevel("warning")).toBe("warning");
    expect(normalizeLogLevel("ERROR")).toBe("error");
    expect(normalizeLogLevel("debug")).toBe("debug");
    expect(normalizeLogLevel("info")).toBe("info");
  });

  it("retains strictly the latest 2000 lines and reports truncation accurately", () => {
    const exact = Array.from({ length: TRAINING_LOG_RETAIN_LIMIT }, (_, i) => makeLog(i + 1));
    expect(sliceRetainedLogs(exact, false)).toEqual({ items: exact, truncated: false });
    expect(sliceRetainedLogs(exact, true).truncated).toBe(true);

    const overflow = Array.from({ length: TRAINING_LOG_RETAIN_LIMIT + 1 }, (_, i) => makeLog(i + 1));
    const sliced = sliceRetainedLogs(overflow, false);
    expect(sliced.truncated).toBe(true);
    expect(sliced.items).toHaveLength(TRAINING_LOG_RETAIN_LIMIT);
    expect(sliced.items[0]?.sequence).toBe(2);
    expect(sliced.items.at(-1)?.sequence).toBe(TRAINING_LOG_RETAIN_LIMIT + 1);
  });

  it("filters logs by keyword and level and formats lines", () => {
    const logs = [
      makeLog(1, { level: "info", stage: "prepare", message: "Loading dataset" }),
      makeLog(2, { level: "warn", stage: "train", message: "Low batch size" }),
      makeLog(3, { level: "error", stage: "export", message: "ONNX export failed" }),
    ];

    expect(filterTrainingLogs(logs, "", "warning").map(l => l.sequence)).toEqual([2]);
    expect(filterTrainingLogs(logs, "onnx", "all").map(l => l.sequence)).toEqual([3]);
    expect(filterTrainingLogs(logs, "prepare", "info").map(l => l.sequence)).toEqual([1]);
    expect(filterTrainingLogs(logs, "export", "warning")).toEqual([]);
    expect(formatLogLine(logs[2]!)).toBe("[3] error export ONNX export failed");
  });

  it("filters and locates old tqdm output as informational while retaining real failures", () => {
    const progress = [
      "\r 36/100 0G 1.2 0.3 0.9 15 640: 67%|████  | 2/3 [00:02<00:01, 1.12it/s]\r640: 100%|██| 3/3",
      "Class Images Instances Box(P R mAP50 mAP50-95): 100%|██| 1/1",
      "Class Images Instances Box(P R mAP50 mAP50-95)",
      "all 42 51 0.87 0.76 0.81 0.65",
      "scratch 42 51 0.87 0.76 0.81 0.65",
      "Epoch GPU_mem box_loss cls_loss dfl_loss Instances Size",
      "---------------------",
    ].map((message, index) => makeLog(index + 1, { level: "error", message }));
    const failures = ["Traceback", "RuntimeError: CUDA out of memory", "640: 67%|██| 2/3\rOOM", "unknown failure"]
      .map((message, index) => makeLog(index + 10, { level: "error", message }));
    expect(findFirstErrorLog(progress)).toBeNull();
    expect(findFirstErrorLog([...progress, ...failures])).toBe(failures[0]);
    expect(filterTrainingLogs(progress, "", "error")).toEqual([]);
    expect(filterTrainingLogs(progress, "", "info")).toEqual(progress);
    expect(formatLogLine(progress[0]!)).toContain("[1] info train");
    expect(filterTrainingLogs(failures, "", "error")).toEqual(failures);
  });

  it("finds first error log by level, then error context, then keyword", () => {
    const byLevel = [
      makeLog(1, { level: "info", message: "starting" }),
      makeLog(2, { level: "error", message: "CUDA out of memory" }),
      makeLog(3, { level: "error", message: "secondary failure" }),
    ];
    expect(findFirstErrorLog(byLevel)?.sequence).toBe(2);

    const byContext = [
      makeLog(1, { level: "info", message: "starting" }),
      makeLog(2, { level: "warn", message: "onnx_validation_failed on node" }),
    ];
    expect(findFirstErrorLog(byContext, "onnx_validation_failed")?.sequence).toBe(2);

    const byKeyword = [
      makeLog(1, { level: "info", message: "starting" }),
      makeLog(2, { level: "info", message: "Traceback (most recent call last)" }),
    ];
    expect(findFirstErrorLog(byKeyword)?.sequence).toBe(2);

    expect(findFirstErrorLog([makeLog(1, { level: "info", message: "all good" })])).toBeNull();
  });
});
