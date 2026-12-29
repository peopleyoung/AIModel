package mcptools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

func TestTrainingToolsAreClosedAndRecipeUsesCanonicalSchema(t *testing.T) {
	tools := TrainingTools()
	if len(tools) != 12 {
		t.Fatalf("tool count %d, want 12", len(tools))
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

func TestTrainingToolInputSchemasMatchBaseline(t *testing.T) {
	schemas := make(map[string]any, 11)
	for _, tool := range TrainingTools() {
		if tool.Name != "training_derive_yolo_dataset" {
			schemas[tool.Name] = tool.InputSchema
		}
	}
	baseline, err := json.Marshal(map[string]any{
		"tools":         schemas,
		"recipe_schema": trainingrecipe.Schema(),
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(baseline)
	got := hex.EncodeToString(digest[:])
	const want = "c16c1378c117ed03c51f61e32369459af4e247813f85309ea4a187493daaf022"
	if got != want {
		t.Fatalf("training MCP input schema digest = %s, want %s", got, want)
	}
}

func TestTrainingDeriveYOLODatasetSchemaAndBridge(t *testing.T) {
	const name = "training_derive_yolo_dataset"
	var schema map[string]any
	for _, tool := range TrainingTools() {
		if tool.Name == name {
			schema = tool.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("missing derive tool")
	}
	if got, ok := schema["required"].([]string); !ok || !slices.Equal(got, []string{"asset_id", "version_id"}) {
		t.Fatalf("unexpected required fields: %v", schema["required"])
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) != 2 || schema["additionalProperties"] != false {
		t.Fatalf("unexpected schema: %v", schema)
	}
	for _, field := range []string{"asset_id", "version_id"} {
		if got, ok := props[field].(map[string]any); !ok || got["type"] != "string" {
			t.Fatalf("invalid %s property: %v", field, props[field])
		}
	}
	taskID, assetID, versionID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/daemon/tasks/"+taskID+"/harness/training" || r.Header.Get("Authorization") != "Bearer daemon-secret" {
			t.Errorf("unexpected bridge request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Tool != name || payload.Arguments["asset_id"] != assetID || payload.Arguments["version_id"] != versionID {
			t.Errorf("invalid bridge payload: %+v (%v)", payload, err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"eligible":true,"format":"yolo"}`)
	}))
	defer backend.Close()
	server := NewServer(Config{BackendBaseURL: backend.URL})
	req := httptest.NewRequest(http.MethodPost, "/mcp/training", nil)
	req.Header.Set(HeaderTaskID, taskID)
	req.Header.Set(HeaderTaskAttempt, "1")
	req.Header.Set(HeaderTaskDispatched, "2026-12-22T00:00:00Z")
	req.Header.Set(HeaderTaskDaemonToken, "daemon-secret")
	args, err := json.Marshal(map[string]string{"asset_id": assetID, "version_id": versionID})
	if err != nil {
		t.Fatal(err)
	}
	content, err := server.callTrainingTool(context.Background(), req, name, args)
	if err != nil || len(content) != 1 || content[0]["text"] != `{"eligible":true,"format":"yolo"}` {
		t.Fatalf("derive bridge: %v, %v", content, err)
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
	if strings.Contains(err.Error(), "daemon-secret") || strings.Contains(err.Error(), "postgres://hidden") {
		t.Fatalf("backend error leaked sensitive information: %v", err)
	}
	for _, part := range content {
		if strings.Contains(part["text"].(string), "daemon-secret") {
			t.Fatal("backend error leaked credentials")
		}
	}
}

func TestTrainingToolCallPreservesStructuredPreflightErrors(t *testing.T) {
	taskID := uuid.NewString()
	backendError := `{"error":"dataset is not eligible for training","code":"dataset_ineligible","reasons":[{"code":"not_published","message":"数据集版本尚未发布","count":3},{"code":"task_type_mismatch","message":"数据集任务类型与配方要求的 yolo_detect 不匹配"}]}`
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(backendError))
	}))
	defer backend.Close()
	server := NewServer(Config{BackendBaseURL: backend.URL})

	for _, toolName := range []string{"training_preview_recipe", "training_propose_job"} {
		t.Run(toolName, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp/training", nil)
			req.Header.Set(HeaderTaskID, taskID)
			req.Header.Set(HeaderTaskAttempt, "1")
			req.Header.Set(HeaderTaskDispatched, "2026-12-22T00:00:00Z")
			req.Header.Set(HeaderTaskDaemonToken, "daemon-secret")
			_, err := server.callTrainingTool(context.Background(), req, toolName, json.RawMessage(`{"recipe":{}}`))
			if err == nil {
				t.Fatal("expected backend preflight error")
			}
			for _, detail := range []string{"dataset_ineligible", "not_published", "task_type_mismatch", "yolo_detect", `"count":3`} {
				if !strings.Contains(err.Error(), detail) {
					t.Errorf("error %q does not preserve %q", err.Error(), detail)
				}
			}
			if count := strings.Count(err.Error(), `"count":`); count != 1 {
				t.Errorf("error %q includes %d count fields, want only the positive count", err.Error(), count)
			}
			if strings.Contains(err.Error(), "daemon-secret") {
				t.Fatal("backend error leaked daemon token")
			}
		})
	}
}

func TestTrainingBackendErrorWhitelistsFieldsAndKeepsLegitimateDigest(t *testing.T) {
	digest := strings.Repeat("a", 64)
	body := []byte(`{"error":"dataset manifest digest ` + digest + ` is invalid","code":"dataset_ineligible","debug":"hidden debug payload","reasons":[{"code":"manifest_invalid","message":"fixed message","path":"/srv/private/dataset"}]}`)
	got := trainingBackendError(body, http.StatusConflict, "daemon-secret")
	if !strings.Contains(got, digest) {
		t.Fatalf("legitimate digest was redacted: %s", got)
	}
	for _, forbidden := range []string{"hidden debug payload", `"path"`, "/srv/private/dataset"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("error response retained non-whitelisted field %q: %s", forbidden, got)
		}
	}
	for _, allowed := range []string{"dataset_ineligible", "manifest_invalid", "fixed message"} {
		if !strings.Contains(got, allowed) {
			t.Errorf("error response omitted whitelisted field %q: %s", allowed, got)
		}
	}
}

func TestTrainingBackendErrorRejectsNonJSONAndOversizedBodies(t *testing.T) {
	for _, test := range []struct {
		name string
		body []byte
	}{
		{name: "non-json", body: []byte("backend secret text")},
		{name: "oversized", body: []byte(`{"error":"` + strings.Repeat("x", 8193) + `"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := trainingBackendError(test.body, http.StatusBadGateway, "daemon-secret")
			if got != "后端服务返回错误（HTTP 502）" {
				t.Fatalf("trainingBackendError = %q, want generic status fallback", got)
			}
		})
	}
}

func TestTrainingBackendErrorRedactsBearerPrivateKeyAndLocalPath(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    string
		forbid  []string
	}{
		{
			name:    "bearer token",
			message: "Bearer secret-token-value",
			want:    "Bearer [redacted]",
			forbid:  []string{"secret-token-value", "Bearer Bearer"},
		},
		{
			name:    "authorization bearer token",
			message: "Authorization: Bearer secret-token-value",
			want:    "Authorization: [redacted]",
			forbid:  []string{"secret-token-value"},
		},
		{
			name:    "private key",
			message: "-----BEGIN PRIVATE KEY-----\nprivate-key-payload\n-----END PRIVATE KEY-----",
			want:    "[redacted]",
			forbid:  []string{"private-key-payload", "BEGIN PRIVATE KEY"},
		},
		{
			name:    "local path",
			message: "failed to open /home/alice/.ssh/id_ed25519",
			want:    "[redacted_path]",
			forbid:  []string{"/home/alice"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"error": test.message})
			if err != nil {
				t.Fatal(err)
			}
			got := trainingBackendError(body, http.StatusConflict, "daemon-secret")
			if !strings.Contains(got, test.want) {
				t.Errorf("sanitized error %q does not contain %q", got, test.want)
			}
			for _, forbidden := range test.forbid {
				if strings.Contains(got, forbidden) {
					t.Errorf("sanitized error leaked %q: %s", forbidden, got)
				}
			}
		})
	}
}
