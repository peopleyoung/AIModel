// @vitest-environment node
import { expect, it } from "vitest";
import { TrainingWorkerSchema } from "@multica/core/api/training-schemas";
import { capacity, isOnline, recommendedDevice } from "./training-capacity";

const now = Date.parse("2026-12-20T12:00:00Z");
const node = TrainingWorkerSchema.parse({
  id: "one", state: "active", last_heartbeat_at: new Date(now - 59_999).toISOString(),
  gpu_count: 1, max_parallel_jobs: 2, active_jobs: 1,
  hardware: { compute_type: "gpu", available_indices: [0], gpus: [{ index: 0, free_memory_bytes: 12 * 1024 ** 3 }] },
});

it("counts only active nodes with a recent heartbeat", () => {
  const stale = { ...node, last_heartbeat_at: new Date(now - 60_000).toISOString() };
  const cpu = TrainingWorkerSchema.parse({ ...node, id: "cpu", gpu_count: 0, hardware: { compute_type: "cpu", cpu_count: 8 } });
  expect(isOnline(stale, now)).toBe(false);
  expect(isOnline({ ...node, last_heartbeat_at: null }, now)).toBe(false);
  expect(capacity([node, cpu, stale, { ...node, state: "draining" }], now)).toEqual({ online: 2, cpus: 8, gpus: 1, used: 2, slots: 4 });
});

it("recommends one available GPU only when model memory and a job slot fit", () => {
  expect(recommendedDevice([node], "yolo11m", now)).toBe("gpu");
  expect(recommendedDevice([node], "yolo11l", now)).toBe("cpu");
  expect(recommendedDevice([{ ...node, active_jobs: 2 }], "yolo11n", now)).toBe("cpu");
  expect(recommendedDevice([{ ...node, hardware: { ...node.hardware, available_indices: [] } }], "yolo11n", now)).toBe("cpu");
  expect(recommendedDevice([{ ...node, state: "offline" }], "yolo11n", now)).toBe("cpu");
  expect(recommendedDevice([], "yolo11n", now)).toBe("cpu");
});
