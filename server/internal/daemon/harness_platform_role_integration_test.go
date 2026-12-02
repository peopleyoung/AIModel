package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/harness"
)

// The pinned official distribution talks only to a fake local model and API.
// The database-backed claim and materialization tests own publication validity.
func TestHarnessDistributionConsumesTaskRoleView(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	distribution, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var calls, steps atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/workspaces/bound-workspace/ontology/role-consumer" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer mat_role_fixture" || r.Header.Get("X-Workspace-ID") != "bound-workspace" {
			t.Error("role tool lost the authenticated run scope")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"task_id":"bound-task","binding_id":"binding-06","revision":1,"consumer_digest":"fixed-consumer","consumer":{"workspace_id":"bound-workspace","squad_id":"bound-squad","role":"Data review","contract":"multica-ontology-role/v1","execution_enabled":false}}`)
	}))
	defer api.Close()
	task := Task{ID: "bound-task", WorkspaceID: "bound-workspace", IssueID: "issue"}
	cwd := t.TempDir()
	mcp, host, err := startTaskHarnessPlatform(context.Background(), task, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_role_fixture"}, cwd, harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input json.RawMessage
			Tools []struct {
				Name       string
				Parameters json.RawMessage
			}
		}
		if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid fake-model protocol")
			w.WriteHeader(400)
			return
		}
		found := false
		for _, tool := range body.Tools {
			if tool.Name == "mcp__multica__multica_get_role_view" {
				found = true
				if !strings.Contains(string(tool.Parameters), `"additionalProperties":false`) {
					t.Error("role tool accepted model-supplied context")
				}
			}
		}
		if !found {
			t.Error("role consumer was not exposed to the official model adapter")
		}
		step := steps.Add(1)
		args := `{"squad_id":"forged-squad"}`
		if step == 2 {
			// The official SDK can reject extra properties against the schema
			// before the tool's own argument validation runs.
			if calls.Load() != 0 {
				t.Error("scope override was not rejected before the API")
			}
			args = `{}`
		}
		item := map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", step), "call_id": fmt.Sprintf("call_%d", step), "name": "mcp__multica__multica_get_role_view", "arguments": args, "status": "completed"}
		if step >= 3 {
			if calls.Load() != 1 || !strings.Contains(string(body.Input), "binding-06") || !strings.Contains(string(body.Input), "bound-squad") || !strings.Contains(string(body.Input), "Data review") {
				t.Error("fixed contextual definitions did not reach the model")
			}
			item = map[string]any{"type": "message", "id": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "role definitions received", "annotations": []any{}}}}
		}
		id := fmt.Sprintf("resp_%d", step)
		response := map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{{"type": "response.created", "response": map[string]any{"id": id, "status": "in_progress"}}, {"type": "response.output_item.added", "output_index": 0, "item": item}, {"type": "response.output_item.done", "output_index": 0, "item": item}, {"type": "response.completed", "response": response}} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer model.Close()
	options := agent.HarnessOptions{Distribution: distribution, Profile: harness.Profile{Home: t.TempDir(), Gateway: model.URL + "/v1", Model: "fake-gpt", API: "responses", ContextTokens: 1000000, MaxOutputTokens: 1024, MCP: mcp}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-role-token"}}
	session, err := agent.NewHarness(options).Execute(context.Background(), buildHarnessPrompt(task), agent.ExecOptions{Cwd: cwd, Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "role definitions received" || !session.TerminalObserved() || steps.Load() != 3 || calls.Load() != 1 {
		t.Fatalf("role consumption failed: %+v; steps=%d calls=%d", result, steps.Load(), calls.Load())
	}
}
