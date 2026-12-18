import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const dataProcessingKeys = {
  all: (wsId: string) => ["data-processing", wsId] as const,
  jobs: (wsId: string, filters?: Record<string, string>) =>
    ["data-processing", wsId, "jobs", filters ?? {}] as const,
  job: (wsId: string, jobId: string) => ["data-processing", wsId, "job", jobId] as const,
  localEntries: (wsId: string, rootIndex: number, path: string) =>
    ["data-processing", wsId, "local-entries", rootIndex, path] as const,
  matchingModels: (wsId: string, taskId: string, allowSuperset = true) =>
    ["data-processing", wsId, "matching-models", taskId, allowSuperset] as const,
};

export const dataProcessingJobsOptions = (wsId: string, filters?: Record<string, string>) =>
  queryOptions({
    queryKey: dataProcessingKeys.jobs(wsId, filters),
    queryFn: () => api.listDataProcessingJobs(wsId, filters),
    enabled: Boolean(wsId),
  });

export const dataProcessingJobOptions = (wsId: string, jobId: string) =>
  queryOptions({
    queryKey: dataProcessingKeys.job(wsId, jobId),
    queryFn: () => api.getDataProcessingJob(wsId, jobId),
    enabled: Boolean(wsId && jobId),
  });

export const localEntriesOptions = (wsId: string, rootIndex = 0, path = "") =>
  queryOptions({
    queryKey: dataProcessingKeys.localEntries(wsId, rootIndex, path),
    queryFn: () => api.listDataLocalEntries(wsId, rootIndex, path),
    enabled: Boolean(wsId),
  });

export const matchingModelsOptions = (wsId: string, taskId: string, allowSuperset = true) =>
  queryOptions({
    queryKey: dataProcessingKeys.matchingModels(wsId, taskId, allowSuperset),
    queryFn: () => api.listMatchingModelsForAnnotationTask(taskId, { allowSuperset }),
    enabled: Boolean(wsId && taskId),
  });
