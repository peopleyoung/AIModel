package nuwa

import "encoding/json"

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

const ExtractionTool = "nuwa_extract"
const PublishedOntologyTool = "nuwa_read_ontology"
const RemoteToolPrefix = "nuwa_mcp_"

var PublishedOntology = Tool{
	Name:        PublishedOntologyTool,
	Description: "Read a model from the ontology version pinned to this chat run. Read the behavior and rule models before deciding which business operation to call. The result includes the project's configured tool mappings.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"file":{"type":"string","enum":["manifest.json","m1-object-model.yaml","m2-behavior-model.yaml","m3-rule-model.yaml","me-event-model.yaml","m4-scene-model.yaml","m6-flow-model.yaml","io-model.yaml","cases.yaml"]}},"required":["file"],"additionalProperties":false}`),
}

var Extraction = Tool{
	Name: ExtractionTool,
	Description: "Extract a business ontology from attachments uploaded by the user in this chat. Read status when resuming and use evidence with a segment_id to locate an extraction source in the original attachment. " +
		"Start pins materials and the current embedding model. Prepare runs material processing. Ask the user to confirm materials in the chat panel before building. " +
		"Build phases 1–4. Use tasks to read each pending card's task_id and expect. For each model card, call answer with arguments.task_id, arguments.result as JSON matching expect, and arguments.reason with the evidence. " +
		"Submit one card per call and use the latest extraction.revision from each response for the next change. After the model cards are answered, run build again for the same phase. The user handles human decisions and publication in the chat panel.",
	InputSchema: json.RawMessage(`{
		"type":"object",
		"properties":{
			"action":{"type":"string","enum":["start","prepare","status","evidence","tasks","answer","build","transcribe"]},
			"domain":{"type":"string"},
			"revision":{"type":"integer"},
			"materials":{"type":"array","items":{"type":"object","properties":{"attachment_id":{"type":"string"},"start_line":{"type":"integer"},"end_line":{"type":"integer"}},"required":["attachment_id"],"additionalProperties":false}},
			"arguments":{"type":"object","description":"Action parameters. For answer, pass task_id, result, and reason together for one card. For build, pass phase from 1 to 4. For evidence, pass segment_id."}
		},
		"required":["action"],"additionalProperties":false,
		"if":{"properties":{"action":{"const":"answer"}}},
		"then":{
			"required":["revision","arguments"],
			"properties":{"arguments":{
				"properties":{
					"task_id":{"type":"string","minLength":1,"description":"The exact task_id returned by tasks."},
					"result":{"not":{"type":"null"},"description":"The answer as JSON in the card's expect format. A C2 classification card uses an object with an answers array."},
					"reason":{"type":"string","pattern":"\\S","description":"Why this answer follows from the source material or recorded evidence."}
				},
				"required":["task_id","result","reason"]
			}}
		}
	}`),
}
