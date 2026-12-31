// @vitest-environment node
import { describe, expect, it } from "vitest";
import { TrainingLogSchema, type TrainingLog } from "@multica/core/api/training-schemas";
import {
  TRAINING_LOG_RETAIN_LIMIT,
  displayLogLevel,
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
    const failures = [
      "Traceback",
      "RuntimeError: CUDA out of memory",
      "ValueError: invalid training target",
      "CUDA error: device-side assert triggered",
      "out of memory while allocating training batch",
      "training failed: unable to load weights",
      "640: 67%|██| 2/3\rOOM",
      "unknown failure",
    ]
      .map((message, index) => makeLog(index + 10, { level: "error", message }));
    expect(findFirstErrorLog(progress)).toBeNull();
    expect(findFirstErrorLog([...progress, ...failures])).toBe(failures[0]);
    expect(filterTrainingLogs(progress, "", "error")).toEqual([]);
    expect(filterTrainingLogs(progress, "", "info")).toEqual(progress);
    expect(formatLogLine(progress[0]!)).toContain("[1] info train");
    expect(filterTrainingLogs(failures, "", "error")).toEqual(failures);
  });

  it("downgrades historical space-joined frames and benign stderr while locating real errors", () => {
    const normalMessages = [
      `  0%|          | 0/3 [00:00<?, ?it/s]      1/100         0G      5.066      8.725       3.29         18        640:   0%|          | 0/3 [00:06<?, ?it/s]      1/100         0G      5.066      8.725       3.29         18        640:  33%|███▎      | 1/3 [00:06<00:12,  6.18s/it]      1/100         0G      4.824      7.864      3.156         17        640:  33%|███▎      | 1/3 [00:11<00:12,  6.18s/it]      1/100         0G      4.824      7.864      3.156         17        640:  67%|██████▋   | 2/3 [00:11<00:05,  5.47s/it]      1/100         0G      4.876      8.057      2.983         26        640:  67%|██████▋   | 2/3 [00:15<00:05,  5.47s/it]      1/100         0G      4.876      8.057      2.983         26        640: 100%|██████████| 3/3 [00:15<00:00,  4.98s/it]      1/100         0G      4.876      8.057      2.983         26        640: 100%|██████████| 3/3 [00:15<00:00,  5.18s/it]`,
      `                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95):   0%|          | 0/1 [00:00<?, ?it/s]                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95): 100%|██████████| 1/1 [00:01<00:00,  1.73s/it]                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95): 100%|██████████| 1/1 [00:01<00:00,  1.73s/it]`,
      `  0%|          | 0/3 [00:00<?, ?it/s]     37/100         0G      2.488      3.135      1.091         26        640:   0%|          | 0/3 [00:02<?, ?it/s]     37/100         0G      2.488      3.135      1.091         26        640:  33%|███▎      | 1/3 [00:02<00:04,  2.02s/it]     37/100         0G       2.42      4.325      1.143          8        640:  33%|███▎      | 1/3 [00:04<00:04,  2.02s/it]     37/100         0G       2.42      4.325      1.143          8        640:  67%|██████▋   | 2/3 [00:04<00:02,  2.29s/it]     37/100         0G      2.285      3.795      1.094         21        640:  67%|██████▋   | 2/3 [00:06<00:02,  2.29s/it]     37/100         0G      2.285      3.795      1.094         21        640: 100%|██████████| 3/3 [00:06<00:00,  2.12s/it]     37/100         0G      2.285      3.795      1.094         21        640: 100%|██████████| 3/3 [00:06<00:00,  2.14s/it]`,
      `Epoch GPU_mem box_loss cls_loss dfl_loss Instances Size 37/100 0G 2.488 3.135 1.091 26 640 38/100 0G 2.2 3.1 1.0 26 640`,
      `all 42 51 0.87 0.76 0.81 0.65 scratch 12 18 0.71 0.60 0.55 0.21`,
      `\u001b[34m\u001b[1mtrain: \u001b[0mScanning /dataset/labels/train...:   0%|          | 0/24 [00:00<?, ?it/s]\u001b[34m\u001b[1mtrain: \u001b[0mScanning /dataset/labels/train... 24 images, 1 backgrounds, 0 corrupt: 100%|██████████| 24/24 [00:00<00:00, 1200.00it/s]`,
      `\u001b[34m\u001b[1mval: \u001b[0mScanning /dataset/labels/val...:   0%|          | 0/7 [00:00<?, ?it/s]\u001b[34m\u001b[1mval: \u001b[0mScanning /dataset/labels/val... 7 images, 1 backgrounds, 0 corrupt: 100%|██████████| 7/7 [00:00<00:00, 700.00it/s]`,
      `[34m[1mtrain: [0mScanning /dataset/labels/train...   0%|          | 0/24 [00:00<?, ?it/s] [34m[1mtrain: [0mScanning /dataset/labels/train... 24 images, 1 backgrounds, 0 corrupt: 100%|██████████| 24/24 [00:00<00:00, 269.12it/s]`,
      `[34m[1mval: [0mScanning /dataset/labels/val...   0%|          | 0/7 [00:00<?, ?it/s] [34m[1mval: [0mScanning /dataset/labels/val... 7 images, 1 backgrounds, 0 corrupt: 100%|██████████| 7/7 [00:00<00:00, 409.11it/s]`,
      `/usr/local/lib/python3.12/site-packages/ultralytics/utils/plotting.py:954: UserWarning: Glyph 38706 (\\N{CJK UNIFIED IDEOGRAPH-9732}) missing from font(s) DejaVu Sans`,
      `  plt.savefig(fname, dpi=200)`,
      `  fig.savefig(save_dir, dpi=250)`,
      `  fig.savefig(plot_fname, dpi=250)`,
      `mkdir -p failed for path /nonexistent/.config/matplotlib: [Errno 13] Permission denied: '/nonexistent'`,
      `Matplotlib created a temporary cache directory at /tmp/matplotlib-nv3flcpb because there was an issue with the default path (/nonexistent/.config/matplotlib); it is highly recommended to set the MPLCONFIGDIR environment variable to a writable directory, in particular to speed up the import of Matplotlib and to better support multiprocessing.`,
    ].map((message, index) => makeLog(index + 1, { level: "error", message }));
    const runtimeFailure = makeLog(normalMessages.length + 1, {
      level: "error",
      message: "RuntimeError: CUDA out of memory while allocating training batch",
    });
    const logs = [...normalMessages, runtimeFailure];

    expect(normalMessages.map(displayLogLevel)).toEqual(normalMessages.map(() => "info"));
    expect(filterTrainingLogs(logs, "", "error")).toEqual([runtimeFailure]);
    expect(findFirstErrorLog(logs)).toBe(runtimeFailure);
    expect(displayLogLevel(makeLog(99, {
      level: "error",
      message: `${normalMessages[0]!.message} RuntimeError: failed to write results.csv`,
    }))).toBe("error");
    expect(displayLogLevel(makeLog(100, {
      level: "error",
      message: "mkdir -p failed for path /training/output: [Errno 13] Permission denied: '/training/output'",
    }))).toBe("error");
    expect(displayLogLevel(makeLog(101, {
      level: "error",
      message: "plt.savefig(fname, dpi=200) failed to write /training/results.png",
    }))).toBe("error");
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
