// @vitest-environment node
import { describe, expect, it } from "vitest";
import { trainingConflict, defaultTrainingRecipe, TrainingHardwareSchema, TrainingJobSchema, TrainingJobsSchema, TrainingMetricSchema, TrainingRecipeSchema } from "./training-schemas";

describe("training response schemas", () => {
  it("defaults unknown job states and nullable cancellation proposals safely", () => {
    const parsed = TrainingJobSchema.parse({ id: "job-1", status: "future-state", pending_cancel_proposal: null });
    expect(parsed.status).toBe("failed");
    expect(parsed.pending_cancel_proposal).toBeNull();
    expect(parsed.last_metric_seq).toBe(0);
  });

  it("drops malformed rows and rejects a missing required job id", () => {
    expect(TrainingJobsSchema.parse({ items: [{ status: "running" }, { id: "job-2", status: "queued" }] }).items.map(job => job.id)).toEqual(["job-2"]);
    expect(TrainingJobSchema.safeParse({ status: "running" }).success).toBe(false);
  });

  it("requires finite metric values and a valid closed recipe", () => {
    expect(TrainingMetricSchema.safeParse({ sequence: 2, metric_value: Number.NaN }).success).toBe(false);
    expect(TrainingMetricSchema.safeParse({ sequence: 2, metric_value: Number.POSITIVE_INFINITY }).success).toBe(false);
    expect(TrainingRecipeSchema.safeParse({ framework: "other" }).success).toBe(false);
  });

  it("accepts CPU recipes with a bounded core request and CPU worker hardware", () => {
    const recipe = defaultTrainingRecipe("00000000-0000-4000-8000-000000000001");
    recipe.resources = { ...recipe.resources, device_type: "cpu", gpu_count: 0, cpu_count: 4 };
    expect(TrainingRecipeSchema.safeParse(recipe).success).toBe(true);
    expect(TrainingRecipeSchema.safeParse({ ...recipe, resources: { ...recipe.resources, cpu_count: 65 } }).success).toBe(false);
    expect(TrainingHardwareSchema.parse({ compute_type: "cpu", cpu_count: 8, gpus: [] }).compute_type).toBe("cpu");
  });
});

it.each([
  ["cpu", 0, 1, true], ["cpu", 0, 64, true], ["cpu", 0, undefined, true],
  ["cpu", 0, 0, false], ["cpu", 0, 65, false], ["cpu", 1, 4, false],
  ["gpu", 1, undefined, true], ["gpu", 8, undefined, true], ["gpu", 9, undefined, false],
  ["gpu", 0, undefined, false], ["gpu", 1, 4, false], [undefined, 1, 4, false],
])("validates %s with %s GPUs and %s CPU cores", (device_type, gpu_count, cpu_count, valid) => {
  const recipe = defaultTrainingRecipe("00000000-0000-4000-8000-000000000001");
  expect(TrainingRecipeSchema.safeParse({ ...recipe, resources: { ...recipe.resources, device_type, gpu_count, cpu_count } }).success).toBe(valid);
});

it("keeps workspace counts separate from page rows and never invents missing counts", () => {
  const summary = { proposed: 2, active: 125, succeeded: 4, failed: 1 };
  expect(TrainingJobsSchema.parse({ items: [], summary }).summary).toEqual(summary);
  expect(TrainingJobsSchema.parse({ items: [] }).summary).toBeNull();
  expect(TrainingJobsSchema.parse({ summary: { ...summary, active: -2 } }).summary).toBeNull();
});

it("validates structured conflicts and deduplicates dataset blockers by code", () => {
  const conflict = { status: 409, body: { error: "Blocked", code: "dataset_ineligible", reasons: [
    { code: "not_verified", message: "Verify first" },
    { code: "bad_files", message: "Missing files", count: 3 }, null, { code: 1 },
    { code: "bad_files", message: "Duplicated" },
  ] } };
  expect(trainingConflict(conflict, ["not_verified", "not_approved"])).toMatchObject({
    code: "dataset_ineligible", reasons: [{ code: "not_verified", message: "Verify first" }, { code: "not_approved" }, { code: "bad_files", count: 3 }],
  });
  expect(trainingConflict({ status: 409, body: { reasons: [123] } })).toMatchObject({ code: "", reasons: [] });
  expect(trainingConflict({ ...conflict, status: 503 })).toBeNull();
});
