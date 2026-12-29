// @vitest-environment node
import { expect, it } from "vitest";
import { TrainingMetricSchema } from "@multica/core/api/training-schemas";
import { metricCatalog } from "./training-metric-catalog";

function point(metric_name: string, metric_value = 1, sequence = 1) {
  return { ...TrainingMetricSchema.parse({ metric_name, metric_value: 1, sequence }), metric_value };
}

it("orders detection metrics before dynamic series and excludes non-finite data", () => {
  const series = metricCatalog("yolo_detect", [
    point("metrics/mAP50-95(B)", 0.8), point("map50_95", 0.9),
    point("metrics/mAP50", 0.7), point("metrics/mAP50(B)", 0.6),
    point("precision", NaN), point("bad", Infinity),
    ...["train/loss", "val/loss", "test/loss", "lr/pg0"].map(key => point(key)),
  ]);
  expect(series.map(item => item.key)).toEqual(["map50_95", "map50", "precision", "recall", "lr/pg0", "test/loss", "train/loss", "val/loss"]);
  expect(series[0]?.values.map(p => p.metric_value)).toEqual([0.9]);
  expect(series[1]?.values.map(p => p.metric_value)).toEqual([0.6]);
  expect(series[2]?.values).toEqual([]);
});

it("separates segmentation AP and resolves merged aliases independently of arrival order", () => {
  const items = ["metrics/mAP50_95(M)", "metrics/mAP50-95(M)", "metrics/mAP50(M)", "metrics/mAP50(B)",
    "metrics/precision(B)", "metrics/precision(M)", "metrics/precision", "metrics/recall(M)", "recall"].map(key => point(key));
  const series = metricCatalog("yolo_seg", items);
  expect(metricCatalog("yolo_seg", [...items].reverse())).toEqual(series);
  expect(series.map(item => item.key)).toEqual(["mask_map50_95", "mask_map50", "map50_95", "map50", "precision", "recall"]);
  expect(series.map(item => item.values[0]?.metric_name)).toEqual([
    "metrics/mAP50-95(M)", "metrics/mAP50(M)", undefined, "metrics/mAP50(B)", "metrics/precision(M)", "recall",
  ]);
  expect(series[0]?.conflictingNames).toEqual(["metrics/mAP50-95(M)", "metrics/mAP50_95(M)"]);
  expect(metricCatalog("yolo_detect", items)[2]?.values[0]?.metric_name).toBe("metrics/precision(B)");
});

it("samples at most 500 finite points and retains both endpoints", () => {
  const reversed = Array.from({ length: 1201 }, (_, n) => point("map50_95", n, n)).reverse();
  const values = metricCatalog("yolo_detect", reversed)[0]?.values;
  expect(values).toHaveLength(500);
  expect(values?.[0]?.metric_value).toBe(0);
  expect(values?.at(-1)?.metric_value).toBe(1200);
});
