// @vitest-environment node
import { describe, expect, it } from "vitest";
import { defaultTrainingRecipe, TrainingHardwareSchema, TrainingJobSchema, TrainingJobsSchema, TrainingMetricSchema, TrainingRecipeSchema } from "./training-schemas";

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
