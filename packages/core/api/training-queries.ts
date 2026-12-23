import { queryOptions, infiniteQueryOptions } from "@tanstack/react-query";
import { api } from "./index";
import type { TrainingJobFilters } from "./training-schemas";
import type { QueryClient } from "@tanstack/react-query";
import type { TrainingLog, TrainingMetric } from "./training-schemas";

const TRAINING_LOG_LIMIT = 2000;

export const trainingKeys = {
  all: (wsId: string) => ["training", wsId] as const,
  workers: (wsId: string) => ["training", wsId, "workers"] as const,
  worker: (wsId: string, id: string) => ["training", wsId, "workers", id] as const,
  datasets: (wsId: string) => ["training", wsId, "datasets"] as const,
  jobs: (wsId: string) => ["training", wsId, "jobs"] as const,
  list: (wsId: string, filters: TrainingJobFilters = {}) => ["training", wsId, "jobs", "list", filters] as const,
  detail: (wsId: string, id: string) => ["training", wsId, "jobs", "detail", id] as const,
  sequence: (wsId: string, id: string, kind: "metrics" | "logs") => ["training", wsId, "sequence", id, kind] as const,
};
export function trainingWorkersOptions(wsId: string, active = true) {
  return queryOptions({ queryKey: trainingKeys.workers(wsId), queryFn: () => api.listTrainingWorkers(wsId), enabled: !!wsId, refetchInterval: active ? 15000 : false });
}
export function trainingDatasetsOptions(wsId: string) {
  return infiniteQueryOptions({ queryKey: trainingKeys.datasets(wsId), queryFn: ({ pageParam }) => api.listTrainingDatasets(wsId, pageParam), initialPageParam: "", getNextPageParam: page => page.next_cursor || undefined, enabled: !!wsId });
}
export function trainingJobsOptions(wsId: string, filters: TrainingJobFilters = {}) {
  return queryOptions({ queryKey: trainingKeys.list(wsId, filters), queryFn: () => api.listTrainingJobs(wsId, filters), enabled: !!wsId });
}
export function trainingJobOptions(wsId: string, id: string) {
  return queryOptions({ queryKey: trainingKeys.detail(wsId, id), queryFn: () => api.getTrainingJob(wsId, id), enabled: !!wsId && !!id });
}
export function trainingMetricsOptions(client: QueryClient, wsId: string, id: string, active = true) {
  const key = trainingKeys.sequence(wsId, id, "metrics");
  return queryOptions({ queryKey: key, queryFn: async () => {
    const previous = client.getQueryData<{ items: TrainingMetric[]; next_seq: number }>(key);
    const next = await api.trainingMetrics(wsId, id, previous?.next_seq ?? 0);
    const seen = new Set(previous?.items.map(item => item.sequence) ?? []);
    return { items: [...(previous?.items ?? []), ...next.items.filter(item => !seen.has(item.sequence))], next_seq: Math.max(previous?.next_seq ?? 0, next.next_seq) };
  }, enabled: !!wsId && !!id, refetchInterval: active ? 5000 : false });
}
export function trainingLogsOptions(client: QueryClient, wsId: string, id: string, active = true) {
  const key = trainingKeys.sequence(wsId, id, "logs");
  return queryOptions({ queryKey: key, queryFn: async () => {
    const previous = client.getQueryData<{ items: TrainingLog[]; next_seq: number; truncated?: boolean }>(key);
    const next = await api.trainingLogs(wsId, id, previous?.next_seq ?? 0);
    const seen = new Set(previous?.items.map(item => item.sequence) ?? []);
    const merged = [...(previous?.items ?? []), ...next.items.filter(item => !seen.has(item.sequence))];
    return { items: merged.slice(-TRAINING_LOG_LIMIT), next_seq: Math.max(previous?.next_seq ?? 0, next.next_seq), truncated: Boolean(previous?.truncated) || merged.length > TRAINING_LOG_LIMIT };
  }, enabled: !!wsId && !!id, refetchInterval: active ? 5000 : false });
}
