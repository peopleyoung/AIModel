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
  onboardings: (wsId: string) => ["training", wsId, "workers", "onboarding"] as const,
  onboardingConfig: (wsId: string) => ["training", wsId, "workers", "onboarding", "config"] as const,
  onboarding: (wsId: string, id: string) => ["training", wsId, "workers", "onboarding", id] as const,
  capabilities: (wsId: string) => ["training", wsId, "capabilities"] as const,
  datasets: (wsId: string) => ["training", wsId, "datasets"] as const,
  jobs: (wsId: string) => ["training", wsId, "jobs"] as const,
  list: (wsId: string, filters: TrainingJobFilters = {}) => ["training", wsId, "jobs", "list", filters] as const,
  detail: (wsId: string, id: string) => ["training", wsId, "jobs", "detail", id] as const,
  sequence: (wsId: string, id: string, kind: "metrics" | "logs") => ["training", wsId, "sequence", id, kind] as const,
};
export function trainingWorkersOptions(wsId: string, active = true) {
  return queryOptions({ queryKey: trainingKeys.workers(wsId), queryFn: () => api.listTrainingWorkers(wsId), enabled: !!wsId, refetchInterval: active ? 15000 : false });
}
export function trainingWorkerOptions(wsId: string, workerId: string, active = true) {
  return queryOptions({
    queryKey: trainingKeys.worker(wsId, workerId),
    queryFn: ({ signal }) => api.getTrainingWorker(wsId, workerId, signal),
    enabled: !!wsId && !!workerId && active,
    refetchInterval: query => {
      if (!active) return false;
      const worker = query.state.data;
      const heartbeatAt = worker?.last_heartbeat_at ? Date.parse(worker.last_heartbeat_at) : Number.NaN;
      const heartbeatAge = Date.now() - heartbeatAt;
      return worker?.state === "active" && Number.isFinite(heartbeatAt) && heartbeatAge >= -60_000 && heartbeatAge < 60_000 ? 15_000 : 5000;
    },
    refetchIntervalInBackground: false,
  });
}
export function trainingWorkerOnboardingsOptions(wsId: string, active = true) {
  return queryOptions({
    queryKey: trainingKeys.onboardings(wsId),
    queryFn: ({ signal }) => api.listTrainingWorkerOnboardings(wsId, signal),
    enabled: !!wsId && active,
    refetchInterval: query => {
      if (!active) return false;
      const hasActiveOnboarding = query.state.data?.items.some(item => {
        if (item.state === "cancelled") return item.errorMessage === "token_revoke_pending";
        if (item.state === "running") return true;
        if (item.state !== "pending") return false;
        if (item.mode !== "command") return true;
        const expiresAt = item.bootstrapCodeExpiresAt
          ? Date.parse(item.bootstrapCodeExpiresAt)
          : Date.parse(item.createdAt) + 15 * 60 * 1000;
        return !Number.isFinite(expiresAt) || expiresAt > Date.now();
      });
      return hasActiveOnboarding ? 30_000 : false;
    },
    refetchIntervalInBackground: false,
  });
}
export function trainingWorkerOnboardingConfigOptions(wsId: string, active = true) {
  return queryOptions({ queryKey: trainingKeys.onboardingConfig(wsId), queryFn: ({ signal }) => api.trainingWorkerOnboardingConfig(wsId, signal), enabled: !!wsId && active });
}
export function trainingWorkerOnboardingOptions(wsId: string, id: string, active = true) {
  return queryOptions({
    queryKey: trainingKeys.onboarding(wsId, id),
    queryFn: ({ signal }) => api.getTrainingWorkerOnboarding(wsId, id, signal),
    enabled: !!wsId && !!id && active,
    refetchInterval: query => {
      if (!active || query.state.status === "error") return false;
      const onboarding = query.state.data;
      if (!onboarding) return 1800;
      const state = onboarding.state;
      if (state === "pending" && onboarding.mode === "command") {
        const expiresAt = onboarding.bootstrapCodeExpiresAt
          ? Date.parse(onboarding.bootstrapCodeExpiresAt)
          : Date.parse(onboarding.createdAt) + 15 * 60 * 1000;
        if (Number.isFinite(expiresAt) && expiresAt <= Date.now()) return false;
      }
      return state === "succeeded" || state === "failed" || state === "cancelled" ? false : 1800;
    },
    refetchIntervalInBackground: false,
  });
}
export function trainingCapabilitiesOptions(wsId: string) {
  return queryOptions({ queryKey: trainingKeys.capabilities(wsId), queryFn: () => api.trainingCapabilities(wsId), enabled: !!wsId });
}
export function trainingDatasetsOptions(wsId: string, limit = 10) {
  return infiniteQueryOptions({ queryKey: [...trainingKeys.datasets(wsId), limit], queryFn: ({ pageParam }) => api.listTrainingDatasets(wsId, pageParam, "", limit), initialPageParam: "", getNextPageParam: page => page.next_cursor || undefined, enabled: !!wsId });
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
