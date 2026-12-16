package remotemcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// CompiledToolSchema holds a pre-resolved JSON Schema validator for one MCP tool.
type CompiledToolSchema struct {
	resolved *jsonschema.Resolved
}

// CompileToolSchema compiles a tool's inputSchema JSON Schema (Draft-07 or 2020-12).
func CompileToolSchema(raw json.RawMessage) (*CompiledToolSchema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte(`{"type":"object"}`)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return nil, fmt.Errorf("parse tool input schema: %w", err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("resolve tool input schema: %w", err)
	}
	return &CompiledToolSchema{resolved: resolved}, nil
}

// ValidateArguments checks raw JSON arguments against the compiled schema.
func (c *CompiledToolSchema) ValidateArguments(rawArgs json.RawMessage) error {
	if c == nil || c.resolved == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(rawArgs)
	var instance any
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		instance = map[string]any{}
	} else {
		if err := json.Unmarshal(trimmed, &instance); err != nil {
			return fmt.Errorf("arguments must be valid JSON: %w", err)
		}
		if instance == nil {
			instance = map[string]any{}
		}
	}
	return c.resolved.Validate(instance)
}

const maxAuditArgumentsPreviewBytes = 512

var sensitiveAuditKeyTokens = []string{
	"authorization",
	"token",
	"secret",
	"password",
	"passwd",
	"api_key",
	"apikey",
	"credential",
	"cookie",
	"private_key",
	"bearer",
}

// RedactAndPreviewArguments computes a stable SHA-256 over the raw arguments and
// returns a sensitive-field-redacted JSON preview capped at 512 bytes for audit logs.
func RedactAndPreviewArguments(rawArgs json.RawMessage) (string, string) {
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	digest := DigestBytes(trimmed)

	var decoded any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		preview := string(trimmed)
		if len(preview) > maxAuditArgumentsPreviewBytes {
			preview = preview[:maxAuditArgumentsPreviewBytes]
		}
		return digest, preview
	}
	redacted := redactValue(decoded)
	encoded, err := json.Marshal(redacted)
	if err != nil {
		return digest, "{}"
	}
	if len(encoded) > maxAuditArgumentsPreviewBytes {
		return digest, string(encoded[:maxAuditArgumentsPreviewBytes])
	}
	return digest, string(encoded)
}

func isSensitiveAuditKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, tok := range sensitiveAuditKeyTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func redactValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			if isSensitiveAuditKey(k) {
				out[k] = "[REDACTED]"
			} else {
				out[k] = redactValue(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}
