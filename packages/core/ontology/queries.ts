import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const ontologyKeys = {
  all: (wsId: string) => ["ontology", wsId] as const,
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
