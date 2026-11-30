package handler

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

const nativeCapabilityProtocolVersion = "deepseek-harness-v1"

func nativeClaimRequirements(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var context map[string]json.RawMessage
	if json.Unmarshal(raw, &context) != nil || context == nil {
		return nil, errors.New("task context is not a JSON object")
	}
	value, exists := context["required_capabilities"]
	if !exists {
		return nil, nil
	}
	var requirements []string
	if json.Unmarshal(value, &requirements) != nil || requirements == nil || len(requirements) > 32 {
		return nil, errors.New("required_capabilities must be an array of at most 32 identifiers")
	}
	for i, id := range requirements {
		if id == "" || len(id) > 200 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\x00\r\n") {
			return nil, errors.New("required_capabilities contains an invalid identifier")
		}
		requirements[i] = id
	}
	sort.Strings(requirements)
	unique := requirements[:0]
	for _, id := range requirements {
		if len(unique) == 0 || unique[len(unique)-1] != id {
			unique = append(unique, id)
		}
	}
	return unique, nil
}
