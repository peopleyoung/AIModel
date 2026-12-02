package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

// Exercise the real managed backend, pinned distribution and loopback MCP.
// Only the external model and HTTP server boundary are synthetic here.
func TestHarnessDistributionRunsRestrictedOntologyBehavior(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	var steps, operations atomic.Int32
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/native/config" {
			fmt.Fprint(w, `{"configured":true,"model":"fake-gpt","capabilities":{"api":"responses","context_tokens":1000000,"max_output_tokens":1024,"streaming_tool_calls":true,"max_tool_argument_bytes":65536,"max_tools":128,"image_input":false}}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/ontology/behavior-operations") {
			operations.Add(1)
			if r.Header.Get("Authorization") != "Bearer mat_behavior_fixture" {
				t.Error("lost task credential")
			}
			io.WriteString(w, `{"contract":"multica-ontology-execution/v1","operation_id":"`+assetTestID+`","binding_id":"binding-07","connector_version":"multica.assets.search/v1","status":"succeeded","result":{"items":[],"next_cursor":""}}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("unexpected API path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var request struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Input json.RawMessage `json:"input"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid model request")
		}
		if len(request.Tools) != 3 {
			t.Errorf("expected only 3 behavior tools; got %+v", request.Tools)
		}
		for _, tool := range request.Tools {
			if tool.Name != "mcp__multica__multica_get_role_view" && tool.Name != "mcp__multica__multica_execute_behavior" && tool.Name != "mcp__multica__multica_get_behavior_operation" {
				t.Errorf("raw tool exposed: %s", tool.Name)
			}
		}
		if strings.Contains(string(request.Input), "PRIVATE_CREDENTIAL_FIXTURE") {
			t.Error("business credential leaked to model")
		}
		step := steps.Add(1)
		var item map[string]any
		if step == 1 {
			item = map[string]any{"type": "function_call", "id": "fc_behavior", "call_id": "call_behavior", "name": "mcp__multica__multica_execute_behavior", "arguments": `{"operation_id":"` + assetTestID + `","behavior_id":"query","connector_version":"multica.assets.search/v1","parameters":{}}`, "status": "completed"}
		} else {
			if !strings.Contains(string(request.Input), "binding-07") || operations.Load() != 1 {
				t.Error("behavior result did not reach model")
			}
			item = map[string]any{"type": "message", "id": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "authorized query completed", "annotations": []any{}}}}
		}
		id := fmt.Sprintf("resp_%d", step)
		response := map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{{"type": "response.created", "response": map[string]any{"id": id, "status": "in_progress"}}, {"type": "response.output_item.added", "output_index": 0, "item": item}, {"type": "response.output_item.done", "output_index": 0, "item": item}, {"type": "response.completed", "response": response}} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer api.Close()
	task := Task{ID: assetTestID, AgentID: assetTestVersion, WorkspaceID: assetTestWS, Attempt: 1, DispatchedAt: "2026-12-02T00:00:00Z", CapabilityProtocolVersion: "deepseek-harness-v1", RemoteMCPDaemonToken: "mdt_fixture", Agent: &AgentData{CustomEnv: map[string]string{"BUSINESS_AUTH": "PRIVATE_CREDENTIAL_FIXTURE"}, RuntimeConfig: json.RawMessage(`{"shell":true,"write_files":true}`)}}
	task.Ontology = &ontologyTaskBinding{TaskID: task.ID, Attempt: task.Attempt, DispatchedAt: task.DispatchedAt, Execution: &ontologyexec.Policy{Contract: ontologyexec.Contract}}
	d := &Daemon{cfg: Config{HarnessDistribution: root, WorkspacesRoot: t.TempDir(), NativeAllowWrite: true, NativeAllowShell: true}, client: NewClient(api.URL)}
	backend, closeBackend, err := d.harnessBackend(context.Background(), task, t.TempDir(), map[string]string{"MULTICA_TOKEN": "mat_behavior_fixture", "BUSINESS_AUTH": "PRIVATE_CREDENTIAL_FIXTURE"}, json.RawMessage(`{"mcpServers":{"forbidden":{"url":"http://127.0.0.1:1","headers":{"Authorization":"PRIVATE_CREDENTIAL_FIXTURE"}}}}`), "Execute the authorized query.")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBackend()
	session, err := backend.Execute(context.Background(), "Query the assets.", agent.ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "authorized query completed" || steps.Load() != 2 || operations.Load() != 1 {
		t.Fatalf("restricted behavior failed: %+v; steps=%d operations=%d", result, steps.Load(), operations.Load())
	}
}
