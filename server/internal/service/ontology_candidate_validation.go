package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/pkg/nuwa"
	"gopkg.in/yaml.v3"
)

var candidateFaces = []struct {
	file, model string
	sections    []string
}{
	{"m1-object-model.yaml", "object", []string{"aggregates", "masters"}},
	{"m2-behavior-model.yaml", "behavior", []string{"behaviors"}},
	{"m3-rule-model.yaml", "rule", []string{"rules"}},
	{"me-event-model.yaml", "event", []string{"events"}},
	{"m4-scene-model.yaml", "scene", []string{"use_cases"}},
	{"m6-flow-model.yaml", "flow", []string{"flows"}},
	{"io-model.yaml", "io", []string{"tables", "queries", "contracts"}},
	{"cases.yaml", "cases", []string{"cases"}},
}

var candidateName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func contentHash(content string) string {
	hash := sha256.Sum256([]byte(content))
	return hex.EncodeToString(hash[:])
}
func candidateFileKnown(name string) bool {
	if name == "manifest.json" {
		return true
	}
	for _, face := range candidateFaces {
		if face.file == name {
			return true
		}
	}
	return false
}
func candidateString(value any) string { text, _ := value.(string); return text }
func candidateKind(section string) string {
	switch section {
	case "aggregates", "masters", "entities":
		return "object"
	case "compositions":
		return "composition"
	case "behaviors":
		return "behavior"
	case "rules":
		return "rule"
	case "events":
		return "event"
	case "use_cases":
		return "scene"
	case "flows":
		return "flow"
	case "tables":
		return "table"
	case "queries":
		return "query"
	case "contracts":
		return "contract"
	case "cases":
		return "case"
	}
	return "unknown"
}

// Decode only bounded JSON-compatible YAML. Anchors, aliases, duplicate keys,
// custom tags and multiple documents must not change the reviewed meaning.
func candidateYAML(content string) (map[string]any, error) {
	decoder := yaml.NewDecoder(strings.NewReader(content))
	var root yaml.Node
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected object")
	}
	count := 0
	var check func(*yaml.Node, int) bool
	check = func(node *yaml.Node, depth int) bool {
		count++
		if count > 40000 || depth > 32 || node.Kind == yaml.AliasNode || node.Anchor != "" {
			return false
		}
		switch node.Tag {
		case "", "!!map", "!!seq", "!!str", "!!int", "!!float", "!!bool", "!!null":
		default:
			return false
		}
		if node.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i < len(node.Content); i += 2 {
				key := node.Content[i]
				if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || seen[key.Value] {
					return false
				}
				seen[key.Value] = true
			}
		}
		for _, child := range node.Content {
			if !check(child, depth+1) {
				return false
			}
		}
		return true
	}
	if !check(&root, 0) {
		return nil, fmt.Errorf("unsupported YAML structure")
	}
	var doc map[string]any
	if err := root.Decode(&doc); err != nil {
		return nil, err
	}
	if _, err := json.Marshal(doc); err != nil {
		return nil, err
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, fmt.Errorf("multiple documents")
	}
	return doc, nil
}

type candidateValidator struct {
	elements []OntologyCandidateElement
	findings []OntologyCandidateFinding
	symbols  map[string]string
	fields   map[string]bool
}

func (v *candidateValidator) finding(code, file, path, id, reference string) {
	if len(v.findings) >= 2000 {
		return
	}
	v.findings = append(v.findings, OntologyCandidateFinding{Code: code, File: file, Path: path, ElementID: id, Reference: reference})
}

func (v *candidateValidator) addElement(file, section, path string, data map[string]any) {
	name := candidateString(data["name"])
	id := file + "#" + path
	if !candidateName.MatchString(name) {
		v.finding("invalid_name", file, path+"/name", id, name)
	}
	kind := candidateKind(section)
	if old := v.symbols[kind+":"+name]; old != "" {
		v.finding("duplicate_name", file, path+"/name", id, name)
	} else {
		v.symbols[kind+":"+name] = id
	}
	capability, gap := "definition", ""
	if kind == "rule" {
		capability, gap = "guidance", "connector_not_bound"
	}
	if kind == "behavior" || kind == "event" || kind == "flow" || kind == "contract" {
		capability, gap = "unimplemented", "connector_not_bound"
	}
	v.elements = append(v.elements, OntologyCandidateElement{ID: id, File: file, Section: section, Name: name, Label: candidateString(data["cn_name"]), Digest: extractionDigest(data), Data: data, Relations: []OntologyCandidateRelation{}, Capability: capability, CapabilityGap: gap})
	if len(v.elements) > 4096 {
		v.finding("validation_limit", file, path, id, "")
		return
	}
	if kind == "object" {
		for _, nested := range []string{"entities", "compositions"} {
			if value, exists := data[nested]; exists {
				rows, ok := value.([]any)
				if !ok {
					v.finding("invalid_schema", file, path+"/"+nested, id, "")
					continue
				}
				for i, raw := range rows {
					row, ok := raw.(map[string]any)
					if !ok {
						v.finding("invalid_schema", file, path+"/"+nested, id, "")
						continue
					}
					v.addElement(file, nested, fmt.Sprintf("%s/%s/%d", path, nested, i), row)
				}
			}
		}
	}
}

func (v *candidateValidator) need(element *OntologyCandidateElement, path string, value any, required bool, kinds ...string) {
	if value == nil && !required {
		return
	}
	ref, ok := value.(string)
	if !ok || strings.TrimSpace(ref) == "" {
		if required || value != nil {
			v.finding("invalid_reference", element.File, path, element.ID, "")
		}
		return
	}
	for _, kind := range kinds {
		if target := v.symbols[kind+":"+ref]; target != "" {
			element.Relations = append(element.Relations, OntologyCandidateRelation{path, target})
			return
		}
	}
	v.finding("missing_reference", element.File, path, element.ID, ref)
}

func (v *candidateValidator) refs(element *OntologyCandidateElement, field string, kinds ...string) {
	value, exists := element.Data[field]
	if !exists {
		return
	}
	rows, ok := value.([]any)
	if !ok {
		v.finding("invalid_schema", element.File, field, element.ID, "")
		return
	}
	for i, ref := range rows {
		v.need(element, fmt.Sprintf("%s/%d", field, i), ref, true, kinds...)
	}
}

func (v *candidateValidator) text(element *OntologyCandidateElement, data map[string]any, field, path string, required bool) {
	value, exists := data[field]
	if !exists && !required {
		return
	}
	if _, ok := value.(string); !ok || required && strings.TrimSpace(candidateString(value)) == "" {
		v.finding("invalid_schema", element.File, path, element.ID, field)
	}
}

func (v *candidateValidator) textList(element *OntologyCandidateElement, field string) {
	value, exists := element.Data[field]
	if !exists {
		return
	}
	rows, ok := value.([]any)
	if !ok {
		v.finding("invalid_schema", element.File, field, element.ID, "")
		return
	}
	for i, value := range rows {
		if _, ok := value.(string); !ok || strings.TrimSpace(candidateString(value)) == "" {
			v.finding("invalid_schema", element.File, fmt.Sprintf("%s/%d", field, i), element.ID, "")
		}
	}
}

func (v *candidateValidator) records(element *OntologyCandidateElement, field string, required bool) []map[string]any {
	value, exists := element.Data[field]
	if !exists && !required {
		return nil
	}
	rows, ok := value.([]any)
	if !ok {
		v.finding("invalid_schema", element.File, field, element.ID, "")
		return nil
	}
	result := []map[string]any{}
	seen := map[string]bool{}
	for i, raw := range rows {
		row, ok := raw.(map[string]any)
		path := fmt.Sprintf("%s/%d", field, i)
		if !ok {
			v.finding("invalid_schema", element.File, path, element.ID, "")
			continue
		}
		name := candidateString(row["name"])
		if strings.TrimSpace(name) == "" || seen[name] {
			v.finding("invalid_schema", element.File, path+"/name", element.ID, name)
		}
		seen[name] = true
		result = append(result, row)
	}
	return result
}

func (v *candidateValidator) validateElement(element *OntologyCandidateElement) {
	d := element.Data
	v.text(element, d, "cn_name", "cn_name", true)
	v.text(element, d, "source", "source", false)
	v.textList(element, "aliases")
	switch candidateKind(element.Section) {
	case "object":
		v.text(element, d, "type", "type", element.Section == "aggregates")
		for i, attr := range v.records(element, "attributes", false) {
			path := fmt.Sprintf("attributes/%d", i)
			v.text(element, attr, "type", path+"/type", true)
			if candidateString(attr["type"]) == "enum" {
				values, ok := attr["enum"].([]any)
				if !ok || len(values) == 0 {
					v.finding("invalid_schema", element.File, path+"/enum", element.ID, "")
				}
				for j, value := range values {
					if _, ok := value.(string); !ok || strings.TrimSpace(candidateString(value)) == "" {
						v.finding("invalid_schema", element.File, fmt.Sprintf("%s/enum/%d", path, j), element.ID, "")
					}
				}
			}
			if ref := attr["ref"]; ref != nil && ref != "" {
				v.need(element, path+"/ref", ref, true, "object")
			}
		}
		if ref := d["target"]; ref != nil && ref != "" {
			v.need(element, "target", ref, true, "object")
		}
	case "behavior":
		v.text(element, d, "type", "type", true)
		objectRequired := d["type"] != "工序" && d["type"] != "计算" && d["type"] != "事件处理"
		v.need(element, "object", d["object"], objectRequired, "object")
		for _, field := range []string{"returns", "preconditions", "failure_effects"} {
			v.textList(element, field)
		}
		v.refs(element, "rules", "rule")
		v.refs(element, "events", "event")
		v.refs(element, "tables", "table")
		v.refs(element, "writes", "object")
		v.refs(element, "reads", "object")
		for i, param := range v.records(element, "params", false) {
			v.text(element, param, "type", fmt.Sprintf("params/%d/type", i), true)
			if value, exists := param["required"]; exists {
				if _, ok := value.(bool); !ok {
					v.finding("invalid_schema", element.File, fmt.Sprintf("params/%d/required", i), element.ID, "")
				}
			}
		}
		if value, exists := d["post"]; exists {
			rows, ok := value.([]any)
			if !ok {
				v.finding("invalid_schema", element.File, "post", element.ID, "")
			} else {
				for i, raw := range rows {
					row, ok := raw.(map[string]any)
					if !ok || !v.fields[candidateString(row["field"])] {
						v.finding("missing_reference", element.File, fmt.Sprintf("post/%d/field", i), element.ID, candidateString(row["field"]))
					}
				}
			}
		}
	case "rule":
		v.text(element, d, "type", "type", true)
		v.text(element, d, "expr", "expr", true)
		v.text(element, d, "message", "message", true)
		v.need(element, "object", d["object"], true, "object")
		v.refs(element, "used_by", "behavior")
		v.refs(element, "subscribe", "event")
	case "composition":
		v.need(element, "target", d["target"], true, "object")
	case "event":
		v.text(element, d, "after", "after", true)
		v.need(element, "producer", d["producer"], true, "behavior")
		v.refs(element, "subscribers", "rule")
		for i, payload := range v.records(element, "payload", false) {
			v.need(element, fmt.Sprintf("payload/%d/from", i), payload["from"], true, "behavior")
		}
	case "scene":
		v.need(element, "entry", d["entry"], true, "behavior")
		rows, ok := d["steps"].([]any)
		if !ok {
			v.finding("invalid_schema", element.File, "steps", element.ID, "")
		}
		for i, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				v.finding("invalid_schema", element.File, fmt.Sprintf("steps/%d", i), element.ID, "")
				continue
			}
			kind := map[string]string{"action": "behavior", "check": "rule", "fact": "event"}[candidateString(row["type"])]
			if candidateString(row["type"]) == "confirm" {
				v.text(element, row, "ref", fmt.Sprintf("steps/%d/ref", i), true)
			} else if kind == "" {
				v.finding("invalid_schema", element.File, fmt.Sprintf("steps/%d/type", i), element.ID, "")
			} else {
				v.need(element, fmt.Sprintf("steps/%d/ref", i), row["ref"], true, kind)
			}
		}
	case "flow":
		v.refs(element, "objects", "object")
		rows := v.records(element, "activities", true)
		activities := map[string]bool{}
		for _, row := range rows {
			activities[candidateString(row["name"])] = true
		}
		for _, field := range []string{"start", "end"} {
			if !activities[candidateString(d[field])] {
				v.finding("missing_reference", element.File, field, element.ID, candidateString(d[field]))
			}
		}
		for i, row := range rows {
			v.text(element, row, "type", fmt.Sprintf("activities/%d/type", i), true)
			if ref := row["use_case"]; ref != nil && ref != "" {
				v.need(element, fmt.Sprintf("activities/%d/use_case", i), ref, true, "scene")
			}
			if value, exists := row["branches"]; exists {
				branches, ok := value.([]any)
				if !ok {
					v.finding("invalid_schema", element.File, fmt.Sprintf("activities/%d/branches", i), element.ID, "")
				}
				for j, raw := range branches {
					branch, ok := raw.(map[string]any)
					path := fmt.Sprintf("activities/%d/branches/%d/to", i, j)
					if !ok {
						v.finding("invalid_schema", element.File, path, element.ID, "")
						continue
					}
					v.need(element, path, branch["to"], true, "scene")
				}
			}
			if next, exists := row["next"]; exists {
				refs := []any{next}
				if list, ok := next.([]any); ok {
					refs = list
				}
				for _, ref := range refs {
					if !activities[candidateString(ref)] {
						v.finding("missing_reference", element.File, fmt.Sprintf("activities/%d/next", i), element.ID, candidateString(ref))
					}
				}
			}
		}
	case "table":
		v.need(element, "object", d["object"], true, "object")
		for i, column := range v.records(element, "columns", true) {
			v.text(element, column, "type", fmt.Sprintf("columns/%d/type", i), true)
		}
	case "query":
		v.need(element, "table", d["table"], false, "table")
		v.need(element, "object", d["object"], true, "object")
		v.need(element, "behavior", d["behavior"], false, "behavior")
	case "contract":
		for _, field := range []string{"entry", "behavior"} {
			if ref := d[field]; ref != nil && ref != "" {
				v.need(element, field, ref, true, "behavior")
			}
		}
		if ref := d["table"]; ref != nil && ref != "" {
			v.need(element, "table", ref, true, "table")
		}
		v.need(element, "object", d["object"], false, "object")
		if value, exists := d["operations"]; exists {
			operations, ok := value.([]any)
			if !ok {
				v.finding("invalid_schema", element.File, "operations", element.ID, "")
			}
			for i, raw := range operations {
				operation, ok := raw.(map[string]any)
				path := fmt.Sprintf("operations/%d/query", i)
				if !ok {
					v.finding("invalid_schema", element.File, path, element.ID, "")
					continue
				}
				v.need(element, path, operation["query"], false, "query")
			}
		}
	case "case":
		for _, field := range []string{"given", "when", "then"} {
			v.text(element, d, field, field, true)
		}
		for _, field := range []string{"behavior", "scene"} {
			if ref := d[field]; ref != nil && ref != "" {
				v.need(element, field, ref, true, field)
			}
		}
	}
}

func validateOntologyCandidate(extraction OntologyExtraction, sources []nuwa.ExtractionSource, document ontologyCandidateDocument) ([]OntologyCandidateElement, []OntologyCandidateFinding) {
	v := candidateValidator{elements: []OntologyCandidateElement{}, findings: []OntologyCandidateFinding{}, symbols: map[string]string{}, fields: map[string]bool{}}
	files := map[string]nuwa.ExtractionArtifact{}
	for _, artifact := range document.Artifacts {
		if !candidateFileKnown(artifact.Name) || files[artifact.Name].Name != "" || contentHash(artifact.Content) != artifact.SHA256 {
			v.finding("invalid_file", artifact.Name, "", "", "")
		}
		files[artifact.Name] = artifact
	}
	if len(document.Artifacts) != 9 {
		v.finding("missing_file", "", "", "", "")
	}
	for _, face := range candidateFaces {
		file, exists := files[face.file]
		if !exists {
			v.finding("missing_file", face.file, "", "", "")
			continue
		}
		doc, err := candidateYAML(file.Content)
		if err != nil || candidateString(doc["model_type"]) != face.model {
			v.finding("invalid_schema", face.file, "", "", "")
			continue
		}
		for _, field := range []string{"version", "framework", "phase", "domain"} {
			if value, ok := doc[field].(string); !ok || strings.TrimSpace(value) == "" {
				v.finding("invalid_schema", face.file, field, "", "")
			}
		}
		for _, section := range face.sections {
			value, exists := doc[section]
			if !exists && section == "masters" {
				continue
			}
			rows, ok := value.([]any)
			if !ok {
				v.finding("invalid_schema", face.file, section, "", "")
				continue
			}
			for i, raw := range rows {
				row, ok := raw.(map[string]any)
				if !ok {
					v.finding("invalid_schema", face.file, fmt.Sprintf("/%s/%d", section, i), "", "")
					continue
				}
				if len(v.elements) >= 4096 {
					v.finding("validation_limit", face.file, section, "", "")
					break
				}
				v.addElement(face.file, section, fmt.Sprintf("/%s/%d", section, i), row)
			}
		}
	}
	objects := 0
	toolKinds := map[string]string{}
	for _, element := range v.elements {
		kind := candidateKind(element.Section)
		if kind == "behavior" || kind == "query" || kind == "contract" {
			if previous := toolKinds[element.Name]; previous != "" && previous != kind {
				v.finding("duplicate_name", element.File, "name", element.ID, element.Name)
			}
			toolKinds[element.Name] = kind
		}
		if candidateKind(element.Section) == "object" {
			objects++
			if attrs, ok := element.Data["attributes"].([]any); ok {
				for _, raw := range attrs {
					if attr, ok := raw.(map[string]any); ok {
						v.fields[element.Name+"."+candidateString(attr["name"])] = true
					}
				}
			}
		}
	}
	if objects == 0 {
		v.finding("object_required", "m1-object-model.yaml", "aggregates", "", "")
	}
	for i := range v.elements {
		v.validateElement(&v.elements[i])
	}
	v.manifest(files["manifest.json"], extraction)
	reviews := map[string]OntologyCandidateReview{}
	for _, review := range document.Reviews {
		reviews[review.ElementID] = review
	}
	known := map[string]bool{}
	allowedSources := map[string]bool{}
	for _, source := range sources {
		allowedSources[source.ID] = true
	}
	decisions := map[string]bool{}
	for _, decision := range extraction.Decisions {
		decisions[decision.CardID+"@"+strconv.Itoa(decision.Revision)] = strings.TrimSpace(decision.Reason) != ""
	}
	for _, element := range v.elements {
		known[element.ID] = true
		review, exists := reviews[element.ID]
		if !exists || !review.Reviewed {
			v.finding("review_required", element.File, "", element.ID, "")
		}
		if exists && review.ElementDigest != element.Digest {
			v.finding("review_stale", element.File, "", element.ID, "")
		}
		if strings.TrimSpace(review.Reason) == "" {
			v.finding("reason_required", element.File, "", element.ID, "")
		}
		if len(review.Evidence)+len(review.DecisionIDs) == 0 {
			v.finding("evidence_missing", element.File, "", element.ID, "")
		}
		for _, ref := range review.Evidence {
			if !allowedSources[ref] {
				v.finding("invalid_evidence", element.File, "", element.ID, ref)
			}
		}
		for _, ref := range review.DecisionIDs {
			if !decisions[ref] {
				v.finding("invalid_evidence", element.File, "", element.ID, ref)
			}
		}
	}
	for _, review := range document.Reviews {
		if !known[review.ElementID] {
			v.finding("unknown_element", "", "", review.ElementID, "")
		}
	}
	for _, issue := range document.Issues {
		if issue.ElementID != "" && !known[issue.ElementID] {
			v.finding("unknown_element", "", "", issue.ElementID, "")
		}
		if issue.State != "resolved" || strings.TrimSpace(issue.Resolution) == "" {
			v.finding("unresolved_issue", "", "", issue.ElementID, issue.ID)
		}
	}
	return v.elements, v.findings
}

func (v *candidateValidator) manifest(file nuwa.ExtractionArtifact, extraction OntologyExtraction) {
	if file.Name == "" {
		v.finding("missing_file", "manifest.json", "", "", "")
		return
	}
	doc, err := candidateYAML(file.Content)
	if err != nil || !json.Valid([]byte(file.Content)) || candidateString(doc["model_type"]) != "MANIFEST" {
		v.finding("invalid_manifest", file.Name, "", "", "")
		return
	}
	models, ok := doc["model_files"].([]any)
	if !ok || len(models) != 6 {
		v.finding("invalid_manifest", file.Name, "model_files", "", "")
	} else {
		for i, model := range models {
			if model != candidateFaces[i].file {
				v.finding("invalid_manifest", file.Name, "model_files", "", "")
			}
		}
	}
	if doc["io_file"] != "io-model.yaml" || doc["cases_file"] != "cases.yaml" {
		v.finding("invalid_manifest", file.Name, "io_file", "", "")
	}
	if doc["human_approval"] != false || doc["production_enabled"] != false {
		v.finding("authority_claim", file.Name, "human_approval", "", "")
	}
	meta, ok := doc["multica_extraction"].(map[string]any)
	if !ok {
		v.finding("invalid_manifest", file.Name, "multica_extraction", "", "")
		return
	}
	for _, flag := range []string{"g0_approved", "publication", "implementation_execution"} {
		if meta[flag] != false {
			v.finding("authority_claim", file.Name, "multica_extraction/"+flag, "", "")
		}
	}
	for key, value := range map[string]string{"id": extraction.ID, "build_id": extraction.BuildID, "input_digest": extraction.InputDigest} {
		if saved, exists := meta[key]; exists && saved != value {
			v.finding("invalid_manifest", file.Name, "multica_extraction/"+key, "", "")
		}
	}
}
