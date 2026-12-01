import type { TFunction } from "i18next";
import type { OntologySourceMaterialInput } from "@multica/core/ontology";

export const materialTypes: OntologySourceMaterialInput["materialType"][] = ["procedure", "policy", "api_contract", "database_schema", "code", "sample", "other"];

export function knownScope(scope: string): scope is OntologySourceMaterialInput["accessScope"] {
  return scope === "workspace" || scope === "maintainers";
}

export function materialTypeLabel(type: string, t: TFunction<"ontology">) {
  switch (type) {
    case "procedure": return t($ => $.procedure);
    case "policy": return t($ => $.policy);
    case "api_contract": return t($ => $.api_contract);
    case "database_schema": return t($ => $.database_schema);
    case "code": return t($ => $.code);
    case "sample": return t($ => $.sample);
    case "other": return t($ => $.other);
    default: return t($ => $.unknown);
  }
}

export function codeNatureLabel(value: string, t: TFunction<"ontology">) {
  switch (value) {
    case "current": return t($ => $.current);
    case "historical": return t($ => $.historical);
    case "not_code": return t($ => $.not_code);
    default: return t($ => $.unknown);
  }
}
