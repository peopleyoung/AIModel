import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const ontologyKeys = {
  all: (wsId: string) => ["ontology", wsId] as const,
  candidate: (wsId: string, id: string, revision = 0) => ["ontology", wsId, "candidate", id, revision] as const,
  candidateHistory: (wsId: string, id: string, before = 0) => ["ontology", wsId, "candidate-history", id, before] as const,
  materials: (wsId: string, cursor = "") => ["ontology", wsId, "materials", cursor] as const,
  revision: (wsId: string, materialId: string, revision: number) =>
    ["ontology", wsId, "materials", materialId, "revisions", revision] as const,
};

export function ontologySourceMaterialsOptions(wsId: string, cursor = "") {
  return queryOptions({
    queryKey: ontologyKeys.materials(wsId, cursor),
    queryFn: () => api.listOntologySourceMaterials(wsId, cursor),
    enabled: !!wsId,
  });
}

export function ontologySourceMaterialRevisionOptions(wsId: string, materialId: string, revision: number) {
  return queryOptions({
    queryKey: ontologyKeys.revision(wsId, materialId, revision),
    queryFn: () => api.getOntologySourceMaterialRevision(wsId, materialId, revision),
    enabled: !!wsId && !!materialId && revision > 0,
  });
}

export function ontologyExtractionsOptions(wsId: string) {
  return queryOptions({
    queryKey: [...ontologyKeys.all(wsId), "extractions"],
    queryFn: () => api.listOntologyExtractions(wsId),
    enabled: !!wsId,
    refetchInterval: query => query.state.data?.some(item =>
      ["queued", "running", "waiting_for_answer", "cancel_requested"].includes(item.state)) ? 3000 : false,
  });
}

export function ontologyExtractionOptions(wsId: string, id: string, poll = false) {
  return queryOptions({
    queryKey: [...ontologyKeys.all(wsId), "extraction", id],
    queryFn: async () => {
      const result = await api.getOntologyExtraction(wsId, id);
      if (!result || result.id !== id || result.workspaceId !== wsId) throw new Error("Invalid extraction response");
      return result;
    },
    enabled: !!wsId && !!id,
    refetchInterval: query => poll && !["candidate_ready", "cancelled"].includes(query.state.data?.state ?? "") ? 3000 : false,
  });
}

export function ontologyCandidateOptions(wsId: string, id: string, revision?: number) {
  return queryOptions({ queryKey: ontologyKeys.candidate(wsId, id, revision), queryFn: async () => {
    const result = await api.getOntologyCandidate(wsId, id, revision);
    if (!result) throw new Error("Invalid candidate response");
    return result;
  }, enabled: !!wsId && !!id });
}

export function ontologyCandidateHistoryOptions(wsId: string, id: string, before?: number) {
  return queryOptions({ queryKey: ontologyKeys.candidateHistory(wsId, id, before), queryFn: async () => {
    const result = await api.listOntologyCandidateRevisions(wsId, id, before);
    if (!result) throw new Error("Invalid candidate history");
    return result;
  }, enabled: !!wsId && !!id });
}

export function stageReviewPoliciesOptions(wsId: string) {
 return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "review-policies"], queryFn: async () => {
  const result = await api.getStageReviewPolicies(wsId); if (!result) throw new Error("Invalid review policies"); return result;
 }, enabled: !!wsId });
}
export function ontologyPublicationReviewsOptions(wsId: string, id: string, before = "") {
 return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "publication-reviews", id, before], queryFn: async () => {
  const result = await api.listOntologyPublicationReviews(wsId, id, before); if (!result) throw new Error("Invalid review history"); return result;
 }, enabled: !!wsId && !!id });
}
export function ontologyPublicationsOptions(wsId: string, id: string, before = 0) {
 return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "versions", id, before], queryFn: async () => {
  const result = await api.listOntologyPublications(wsId, id, before); if (!result) throw new Error("Invalid publication history"); return result;
 }, enabled: !!wsId && !!id });
}
export function ontologyPublicationOptions(wsId: string, id: string, version: number) {
 return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "version", id, version], queryFn: async () => {
  const result = await api.getOntologyPublication(wsId, id, version); if (!result) throw new Error("Invalid publication"); return result;
 }, enabled: !!wsId && !!id && version > 0 });
}

export function ontologyPublicationLibraryOptions(wsId: string, before = "") {
 return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "publication-library", before], queryFn: async () => {
  const result = await api.listOntologyPublicationLibrary(wsId, before); if (!result) throw new Error("Invalid ontology library"); return result;
 }, enabled: !!wsId });
}

export function ontologyRoleBindingsOptions(wsId: string) {
  return queryOptions({ queryKey: [...ontologyKeys.all(wsId), "role-bindings"], queryFn: async () => {
    const result = await api.listOntologyRoleBindings(wsId);
    if (!result) throw new Error("Invalid role binding response");
    return result;
  }, enabled: !!wsId });
}

export const trainingProcessKeys = {
 all: (wsId: string) => ["training-processes", wsId] as const,
 list: (wsId: string, before = "") => ["training-processes", wsId, "list", before] as const,
 detail: (wsId: string, id: string) => ["training-processes", wsId, "detail", id] as const,
 history: (wsId: string, id: string, before: number) => ["training-processes", wsId, "history", id, before] as const,
};
export function trainingProcessesOptions(wsId: string, before = "") {
 return queryOptions({ queryKey: trainingProcessKeys.list(wsId, before), queryFn: async () => { const result = await api.listTrainingProcesses(wsId, before); if (!result) throw new Error("Invalid training processes"); return result; }, enabled: !!wsId, refetchInterval: 10000 });
}
export function trainingProcessOptions(wsId: string, id: string) {
 return queryOptions({ queryKey: trainingProcessKeys.detail(wsId, id), queryFn: async () => { const result = await api.getTrainingProcess(wsId, id); if (!result) throw new Error("Invalid training process"); return result; }, enabled: !!wsId && !!id, refetchInterval: 5000 });
}
export function trainingProcessHistoryOptions(wsId: string, id: string, before = 2147483647) {
 return queryOptions({ queryKey: trainingProcessKeys.history(wsId, id, before), queryFn: async () => { const result = await api.listTrainingProcessHistory(wsId, id, before); if (!result) throw new Error("Invalid training process history"); return result; }, enabled: !!wsId && !!id });
}

export function trainingProcessReviewsOptions(wsId: string, id: string, before = "") {
 return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "reviews", id, before], queryFn: async () => {const result=await api.listTrainingProcessReviews(wsId,id,before);if(!result)throw new Error("Invalid G1 review history");return result;},enabled:!!wsId && !!id,refetchInterval:5000 });
}

export function trainingDatasetOptions(wsId: string, id: string) {
 return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "dataset", id], queryFn: async () => { const result = await api.getTrainingDataset(wsId, id); if (!result) throw new Error("Invalid G2 dataset"); return result; }, enabled: !!wsId && !!id });
}
export function trainingDatasetHistoryOptions(wsId: string, id: string, before = 2147483647) {
 return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "dataset-history", id, before], queryFn: async () => { const result = await api.listTrainingDatasetHistory(wsId, id, before); if (!result) throw new Error("Invalid G2 history"); return result; }, enabled: !!wsId && !!id });
}

export function trainingDatasetReviewsOptions(wsId: string, id: string, before: string) {
 return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "dataset-reviews", id, before], queryFn: async () => { const result = await api.listTrainingDatasetReviews(wsId, id, before); if (!result) throw new Error("Invalid G2 reviews"); return result; }, enabled: !!wsId && !!id && !!before });
}


export function trainingAuthorizationOptions(wsId: string, id: string) {
  return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "authorization", id], queryFn: () => api.trainingInputAuthorization(wsId, id), enabled: !!wsId && !!id });
}

export function trainingPlanOptions(wsId: string, id: string) {
  return queryOptions({ queryKey: [...trainingProcessKeys.all(wsId), "plan", id], queryFn: () => api.trainingPlan(wsId, id), enabled: !!wsId && !!id });
}

export function processTrainingRunsOptions(wsId: string, id: string, cursor = "") {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "runs", id, cursor],
    queryFn: () => api.listProcessTrainingRuns(wsId, id, cursor),
    enabled: !!wsId && !!id,
    refetchInterval: 5000,
  });
}

export function trainingRunAcceptanceOptions(wsId: string, processId: string, runId: string) {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "acceptance", processId, runId],
    queryFn: () => api.trainingRunAcceptance(wsId, processId, runId),
    enabled: !!wsId && !!processId && !!runId,
  });
}

export function trainingHandoffsOptions(wsId: string, processId: string, before = "") {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "handoffs", processId, before],
    queryFn: () => api.listTrainingHandoffs(wsId, processId, before),
    enabled: !!wsId && !!processId,
    refetchInterval: 10000,
  });
}

export function trainingIterationHistoryOptions(wsId: string, processId: string, before = "") {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "iterations", processId, before],
    queryFn: () => api.listTrainingIterations(wsId, processId, before),
    enabled: !!wsId && !!processId,
  });
}

export function trainingReleaseOptions(wsId: string, processId: string) {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "release", processId],
    queryFn: () => api.trainingRelease(wsId, processId),
    enabled: !!wsId && !!processId,
  });
}

export function trainingDeploymentsOptions(wsId: string, processId: string) {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), "deployments", processId],
    queryFn: () => api.listTrainingDeployments(wsId, processId),
    refetchInterval: query => query.state.data?.canObserve && query.state.data.items.length > 0 ? 30_000 : false,
    enabled: !!wsId && !!processId,
  });
}

export function trainingMonitoringOptions(wsId: string, processId: string, deploymentId: string) {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), processId, "monitoring", deploymentId],
    queryFn: () => api.trainingDeploymentMonitoring(wsId, processId, deploymentId),
    staleTime: 15_000,
  });
}

export function trainingRollbacksOptions(wsId: string, processId: string, deploymentId: string) {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), processId, "rollbacks", deploymentId],
    queryFn: () => api.listTrainingRollbacks(wsId, processId, deploymentId),
  });
}

export function trainingFeedbackOptions(wsId: string, processId: string, deploymentId: string, feedbackId = "") {
  return queryOptions({
    queryKey: [...trainingProcessKeys.all(wsId), processId, "feedback", deploymentId, feedbackId],
    queryFn: () => api.listTrainingFeedback(wsId, processId, deploymentId, feedbackId),
  });
}
