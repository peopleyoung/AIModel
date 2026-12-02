import { z } from "zod";

export const ontologyAssetSearchConnector = "multica.assets.search/v1";
export const ontologyPreannotationDeliveryConnector = "multica.preannotation.delivery/v1";
export const ontologyTrainingSubmissionConnector = "multica.training.submit/v1";
export const ontologyDeploymentStatusConnector = "multica.training.deployment-status/v1";
const mapping = z.object({ behavior_id: z.string(), connector_version: z.string() })
  .transform(v => ({ behaviorId: v.behavior_id, connectorVersion: v.connector_version }));
export const OntologyBehaviorMappingSchema = mapping;
const reason = z.enum(["", "mapping_missing", "write_connector_unavailable", "atomic_write_unavailable", "behavior_not_in_role", "connector_mismatch", "unknown"]).catch("unknown");
export const OntologyExecutionPolicySchema = z.object({
  contract: z.string(), mappings: z.array(mapping),
  behaviors: z.array(z.object({ behavior_id: z.string(), connector_version: z.string(), executable: z.boolean().default(false), blocked_reason: reason })),
  connectors: z.array(z.object({ version: z.string(), interface: z.string(), input_conversion: z.string(), output_conversion: z.string(), prerequisites: z.array(z.string()), idempotency: z.string(), result_lookup: z.string(), read_only: z.boolean(), atomic_write: z.boolean() })),
}).refine(v => new Set(v.mappings.map(m => m.behaviorId)).size === v.mappings.length && new Set(v.behaviors.map(b => b.behavior_id)).size === v.behaviors.length)
  .transform(v => {
    const compatible = v.contract === "multica-ontology-execution/v1" && v.connectors.every(c =>
      (c.version === ontologyAssetSearchConnector || c.version === ontologyDeploymentStatusConnector) && c.read_only && !c.atomic_write ||
      c.version === ontologyPreannotationDeliveryConnector && !c.read_only && !c.atomic_write ||
      c.version === ontologyTrainingSubmissionConnector && !c.read_only && c.atomic_write) &&
      v.mappings.every(m => [ontologyAssetSearchConnector, ontologyPreannotationDeliveryConnector, ontologyTrainingSubmissionConnector, ontologyDeploymentStatusConnector].includes(m.connectorVersion) && v.behaviors.some(b => b.behavior_id === m.behaviorId && b.connector_version === m.connectorVersion));
    return { contract: v.contract, mappings: v.mappings, compatible,
      behaviors: v.behaviors.map(b => ({ behaviorId: b.behavior_id, connectorVersion: b.connector_version,
        executable: compatible && b.executable && b.blocked_reason === "" && v.mappings.some(m => m.behaviorId === b.behavior_id && m.connectorVersion === b.connector_version) && v.connectors.some(c => c.version === b.connector_version),
        blockedReason: compatible ? b.blocked_reason : "unknown" as const })),
      connectors: v.connectors.map(c => ({ version: c.version, interface: c.interface, inputConversion: c.input_conversion, outputConversion: c.output_conversion, prerequisites: c.prerequisites, idempotency: c.idempotency, resultLookup: c.result_lookup, readOnly: c.read_only, atomicWrite: c.atomic_write })),
    };
  });
export type OntologyExecutionPolicy = z.infer<typeof OntologyExecutionPolicySchema>;
export type OntologyBehaviorMapping = z.infer<typeof OntologyBehaviorMappingSchema>;
