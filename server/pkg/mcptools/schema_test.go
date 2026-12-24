package mcptools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuiltinToolSchemasSerializeRequiredAsArrays(t *testing.T) {
	suites := []struct {
		name  string
		path  string
		tools []ToolDefinition
	}{
		{name: "annotation", path: "/mcp/annotation", tools: AnnotationTools()},
		{name: "assets", path: "/mcp/assets", tools: AssetTools()},
		{name: "data-processing", path: "/mcp/data-processing", tools: DataProcessingTools()},
		{name: "training", path: "/mcp/training", tools: TrainingTools()},
	}

	server := NewServer(Config{})
	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			for _, tool := range suite.tools {
				t.Run("tool/"+tool.Name, func(t *testing.T) {
					encodedTool := marshalAndDecodeJSON(t, tool)
					toolMap, ok := encodedTool.(map[string]any)
					if !ok {
						t.Fatalf("tool %s has JSON type %T, want object", tool.Name, encodedTool)
					}
					inputSchema, ok := toolMap["inputSchema"]
					if !ok {
						t.Fatalf("tool %s has no inputSchema", tool.Name)
					}
					assertRequiredArraysRecursively(t, inputSchema, "tool "+tool.Name+" inputSchema")
					assertToolSchemaClosed(t, encodedTool, "tool "+tool.Name)
				})
			}

			request := httptest.NewRequest(http.MethodPost, suite.path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("tools/list status = %d, want %d", response.Code, http.StatusOK)
			}

			var rawResponse any
			if err := json.Unmarshal(response.Body.Bytes(), &rawResponse); err != nil {
				t.Fatalf("decode tools/list response: %v", err)
			}
			encodedResponse := marshalAndDecodeJSON(t, rawResponse)
			tools := assertToolSchemaRequiredArrays(t, encodedResponse, suite.name+" tools/list response")
			for _, tool := range tools {
				assertToolSchemaClosed(t, tool, suite.name+" tools/list response")
			}

			if suite.name == "training" {
				assertEmptyRequiredArray(t, tools, "training_get_capabilities")
				assertEmptyRequiredArray(t, tools, "training_list_datasets")
				assertEmptyRequiredArray(t, tools, "training_list_jobs")
				assertEmptyRequiredArray(t, tools, "training_list_workers")
			}
		})
	}
}

func marshalAndDecodeJSON(t *testing.T, value any) any {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal generic JSON: %v", err)
	}
	return decoded
}

func assertToolSchemaRequiredArrays(t *testing.T, value any, path string) []any {
	t.Helper()

	tools := findToolList(value)
	if len(tools) == 0 {
		t.Fatalf("%s contains no tools/list tools", path)
	}
	for i, tool := range tools {
		toolMap, ok := tool.(map[string]any)
		if !ok {
			t.Errorf("%s tools[%d] has type %T, want object", path, i, tool)
			continue
		}
		name, _ := toolMap["name"].(string)
		inputSchema, ok := toolMap["inputSchema"]
		if !ok {
			t.Errorf("%s tool %q has no inputSchema", path, name)
			continue
		}
		assertRequiredArraysRecursively(t, inputSchema, path+" tool "+name+" inputSchema")
	}
	return tools
}

func findToolList(value any) []any {
	response, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	result, ok := response["result"].(map[string]any)
	if !ok {
		return nil
	}
	tools, _ := result["tools"].([]any)
	return tools
}

func assertRequiredArraysRecursively(t *testing.T, value any, path string) {
	t.Helper()

	switch current := value.(type) {
	case map[string]any:
		if required, exists := current["required"]; exists {
			names, ok := required.([]any)
			if !ok {
				t.Errorf("%s required has JSON type %T, want array", path, required)
			} else {
				for i, item := range names {
					name, ok := item.(string)
					if !ok || name == "" {
						t.Errorf("%s required[%d] = %#v, want non-empty string", path, i, item)
					}
				}
			}
		}
		for key, child := range current {
			assertRequiredArraysRecursively(t, child, fmt.Sprintf("%s.%s", path, key))
		}
	case []any:
		for i, child := range current {
			assertRequiredArraysRecursively(t, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

func assertToolSchemaClosed(t *testing.T, value any, path string) {
	t.Helper()

	tool, ok := value.(map[string]any)
	if !ok {
		t.Errorf("%s has type %T, want tool object", path, value)
		return
	}
	name, _ := tool["name"].(string)
	inputSchema, ok := tool["inputSchema"].(map[string]any)
	if !ok {
		t.Errorf("%s tool %q inputSchema has type %T, want object", path, name, tool["inputSchema"])
		return
	}
	if additionalProperties, ok := inputSchema["additionalProperties"].(bool); !ok || additionalProperties {
		t.Errorf("%s tool %q inputSchema additionalProperties = %#v, want false", path, name, inputSchema["additionalProperties"])
	}
}

func assertEmptyRequiredArray(t *testing.T, tools []any, name string) {
	t.Helper()

	for _, value := range tools {
		tool, ok := value.(map[string]any)
		if !ok || tool["name"] != name {
			continue
		}
		inputSchema, ok := tool["inputSchema"].(map[string]any)
		if !ok {
			t.Fatalf("%s inputSchema has type %T, want object", name, tool["inputSchema"])
		}
		required, ok := inputSchema["required"].([]any)
		if !ok || required == nil || len(required) != 0 {
			t.Fatalf("%s inputSchema.required = %#v, want serialized empty array []", name, inputSchema["required"])
		}
		return
	}
	t.Fatalf("tools/list response is missing %s", name)
}
