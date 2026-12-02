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
