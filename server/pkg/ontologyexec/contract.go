// Package ontologyexec defines the versioned, credential-free execution policy
// shared by the trusted server and managed runtime. Definitions are not grants.
package ontologyexec

const Contract = "multica-ontology-execution/v1"
const AssetSearch = "multica.assets.search/v1"

type Mapping struct {
	BehaviorID       string `json:"behavior_id"`
	ConnectorVersion string `json:"connector_version"`
}

type Behavior struct {
	BehaviorID       string `json:"behavior_id"`
	ConnectorVersion string `json:"connector_version"`
	Executable       bool   `json:"executable"`
	BlockedReason    string `json:"blocked_reason"`
}

type Connector struct {
	Version          string   `json:"version"`
	Interface        string   `json:"interface"`
	InputConversion  string   `json:"input_conversion"`
	OutputConversion string   `json:"output_conversion"`
	Prerequisites    []string `json:"prerequisites"`
	Idempotency      string   `json:"idempotency"`
	ResultLookup     string   `json:"result_lookup"`
	ReadOnly         bool     `json:"read_only"`
	AtomicWrite      bool     `json:"atomic_write"`
}

type Policy struct {
	Contract   string      `json:"contract"`
	Mappings   []Mapping   `json:"mappings"`
	Behaviors  []Behavior  `json:"behaviors"`
	Connectors []Connector `json:"connectors"`
}

// AssetSearchContract describes the implemented adapter, not an external URL
// supplied by a model, ontology document, or runtime configuration.
func AssetSearchContract() Connector {
	return Connector{Version: AssetSearch, Interface: "AssetService.List (workspace asset catalog)",
		InputConversion:  "search, kind, publication, format, framework, task_type, verification, review, tag, sort, cursor, limit; workspace from authenticated claim; no project/owner override",
		OutputConversion: "bounded asset/version metadata, applied_filters, next_cursor; no files or credentials",
		Prerequisites:    []string{"active_claim", "current_workspace_membership", "current_G0_publication", "current_role_binding", "explicit_readonly_mapping"},
		Idempotency:      "operation_id bound to exact claim, binding and request digest; completed response persisted atomically with local read",
		ResultLookup:     "GET /api/workspaces/{workspace}/ontology/behavior-operations/{operation_id}; never assume timeout means success",
		ReadOnly:         true, AtomicWrite: false}
}

const PreannotationDelivery = "multica.preannotation.delivery/v1"

func PreannotationDeliveryContract() Connector {
	return Connector{
		Version: PreannotationDelivery, Interface: "Propose preannotation delivery to the fixed workflow target",
		InputConversion:  "write_intent: propose_preannotation_import, workflow UUID, awaiting_manual_delivery, revision 0, ready_for_human_review, empty review_id; parameters: optional output_sha256 from the fixed workflow. The service pins the verified digest on first acceptance",
		OutputConversion: "Operation receipt with the fixed workflow, output digest, and manual delivery requirement",
		Prerequisites:    []string{"active_claim", "current_role_binding", "linked_training_process", "verified_crop_coverage", "allowlisted_annotation_target"},
		Idempotency:      "operation_id bound to exact claim and request",
		ResultLookup:     "GET /api/workspaces/{workspace}/ontology/behavior-operations/{operation_id}",
		ReadOnly:         false, AtomicWrite: false,
	}
}

const TrainingSubmission = "multica.training.submit/v1"

func TrainingSubmissionContract() Connector {
	return Connector{
		Version: TrainingSubmission, Interface: "Submit a fixed, human-approved training plan",
		InputConversion:  "Read the current training_submission from multica_get_role_view and send its exact write_intent and parameters",
		OutputConversion: "Existing managed training run identity and fixed approval provenance",
		Prerequisites:    []string{"active_claim", "current_role_binding", "current_G1_G2_G3", "exact_input_authorization", "managed_runner"},
		Idempotency:      "one persistent run per process and plan digest",
		ResultLookup:     "GET /api/workspaces/{workspace}/ontology/behavior-operations/{operation_id}",
		ReadOnly:         false, AtomicWrite: true,
	}
}

const DeploymentStatus = "multica.training.deployment-status/v1"

func DeploymentStatusContract() Connector {
	return Connector{
		Version: DeploymentStatus, Interface: "Read recorded deployment status for the linked training process",
		InputConversion:  "Empty parameters. The training process comes from the active claim.",
		OutputConversion: "Deployment, model version, target, coverage and last recorded observation time",
		Prerequisites:    []string{"active_claim", "current_role_binding", "linked_training_process", "explicit_readonly_mapping"},
		Idempotency:      "Use a new operation ID for a fresh status snapshot",
		ResultLookup:     "GET /api/workspaces/{workspace}/ontology/behavior-operations/{operation_id}",
		ReadOnly:         true,
	}
}
