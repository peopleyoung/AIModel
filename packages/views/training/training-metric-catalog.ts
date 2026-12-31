import type { TrainingMetric } from "@multica/core/api/training-schemas";

const detection = ["map50_95", "map50", "precision", "recall"];
const segmentation = ["mask_map50_95", "mask_map50", ...detection];

function metricIdentity(name: string, segment: boolean) {
  const match = /^(?:metrics\/)?(map50(?:[-_]95)?|precision|recall)(?:\(([bm])\))?$/.exec(
    name.toLowerCase().replaceAll(" ", ""),
  );
  if (!match?.[1]) return { key: name, rank: 0 };
  const base = match[1].replace("-", "_");
  const suffix = match[2];
  const ap = base.startsWith("map");
  const key = ap && suffix === "m" ? "mask_" + base : base;
  if (key === name) return { key, rank: 0 };
  if (!suffix) return { key, rank: 2 };
  // AP has distinct box and mask keys. Precision and recall share one key.
  return { key, rank: ap || suffix === (segment ? "m" : "b") ? 1 : 3 };
}

function sample(points: TrainingMetric[]) {
  points.sort((a, b) => a.sequence - b.sequence);
  if (points.length <= 500) return points;
  const stride = (points.length - 1) / 499;
  return Array.from({ length: 500 }, (_, i) => points[Math.round(i * stride)]!);
}

export function metricCatalog(task: string | undefined, metrics: TrainingMetric[]) {
  const segment = task === "yolo_seg";
  const primary = segment ? segmentation : detection;
  const groups = new Map<string, Map<string, { rank: number; points: TrainingMetric[] }>>();
  for (const point of metrics) {
    const name = point.metric_name;
    if (!name || !Number.isFinite(point.metric_value)) continue;
    const { key, rank } = metricIdentity(name, segment);
    const names = groups.get(key) ?? new Map<string, { rank: number; points: TrainingMetric[] }>();
    const series = names.get(name) ?? { rank, points: [] };
    series.points.push(point);
    names.set(name, series);
    groups.set(key, names);
  }
  const extra = [...groups.keys()].filter(key => !primary.includes(key)).sort();
  return [...primary, ...extra].map(key => {
    const names = groups.get(key);
    const candidates = [...(names?.entries() ?? [])].sort(([a, x], [b, y]) =>
      x.rank - y.rank || (a < b ? -1 : a > b ? 1 : 0),
    );
    const preferred = candidates[0]?.[1];
    const ties = candidates.filter(([, series]) => series.rank === preferred?.rank);
    return {
      key,
      values: sample(preferred?.points ?? []),
      conflictingNames: ties.length > 1 ? ties.map(([name]) => name) : [],
    };
  });
}
