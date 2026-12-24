package mcptools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestTrainingToolsAreClosedAndRecipeUsesCanonicalSchema(t *testing.T) {
	tools := TrainingTools()
	if len(tools) != 11 {
		t.Fatalf("tool count %d", len(tools))
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		seen[tool.Name] = true
		if tool.InputSchema["type"] != "object" {
			t.Errorf("%s input schema type = %v, want object", tool.Name, tool.InputSchema["type"])
		}
		if additionalProperties, ok := tool.InputSchema["additionalProperties"].(bool); !ok || additionalProperties {
			t.Errorf("%s accepts unknown fields", tool.Name)
		}
	}
	for _, name := range trainingToolNames {
		if !seen[name] {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"training_get_dataset_summary", "training_list_models"} {
		if seen[name] {
			t.Errorf("unexpected non-canonical tool %s", name)
		}
	}
	var recipe map[string]any
	for _, tool := range tools {
		if tool.Name == "training_propose_job" {
			properties, ok := tool.InputSchema["properties"].(map[string]any)
			if !ok {
				t.Fatalf("training_propose_job properties have type %T, want object", tool.InputSchema["properties"])
			}
			recipeMap, ok := properties["recipe"].(map[string]any)
			if !ok {
				t.Fatalf("training_propose_job recipe schema has type %T, want object", properties["recipe"])
			}
			recipe = recipeMap
			break
		}
	}
	if recipe == nil {
		t.Fatal("training_propose_job recipe schema is missing")
	}
	if recipe["type"] != "object" {
		t.Fatalf("recipe does not use the closed canonical schema: %v", recipe)
	}
	if additionalProperties, ok := recipe["additionalProperties"].(bool); !ok || additionalProperties {
		t.Fatalf("recipe allows unknown fields: %v", recipe["additionalProperties"])
	}
}

func TestTrainingToolCallUsesOnlyDaemonBridgeAndHidesBackendError(t *testing.T) {
	taskID := uuid.NewString()
	called := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.URL.Path != "/api/daemon/tasks/"+taskID+"/harness/training" {
			t.Errorf("unexpected bridge path %s", r.URL.Path)
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer daemon-secret" {
			t.Errorf("unexpected bridge auth or method")
		}
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if json.Unmarshal(raw, &payload) != nil || payload["tool"] != "training_propose_job" {
			t.Errorf("invalid bridge payload %s", raw)
		}
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"daemon-secret postgres://hidden"}`))
	}))
	defer backend.Close()
	server := NewServer(Config{BackendBaseURL: backend.URL})
	req := httptest.NewRequest(http.MethodPost, "/mcp/training", nil)
	req.Header.Set(HeaderTaskID, taskID)
	req.Header.Set(HeaderTaskAttempt, "1")
	req.Header.Set(HeaderTaskDispatched, "2026-12-22T00:00:00Z")
	req.Header.Set(HeaderTaskDaemonToken, "daemon-secret")
	content, err := server.callTrainingTool(context.Background(), req, "training_propose_job", json.RawMessage(`{"recipe":{}}`))
	if err == nil || !called {
		t.Fatalf("bridge result %v, called=%t", err, called)
	}
	for _, part := range content {
		if strings.Contains(part["text"].(string), "daemon-secret") {
			t.Fatal("backend error leaked credentials")
		}
	}
}
