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
