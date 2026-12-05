package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

// Exercise the official Responses adapter and MCP client with a local model.
// No supplier account or production business endpoint is contacted.
func TestHarnessDistributionBusinessUpdateBody(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	distribution, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var reads, updates, steps atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues/issue" || r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Error("wrong business route or identity")
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case http.MethodGet:
			reads.Add(1)
		case http.MethodPut:
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["status"] != "in_progress" {
				t.Error("invalid update reached the API")
				w.WriteHeader(400)
				return
			}
			updates.Add(1)
		default:
			t.Error("unexpected business method")
			w.WriteHeader(405)
			return
		}
		status := "backlog"
		if updates.Load() > 0 {
			status = "in_progress"
		}
		json.NewEncoder(w).Encode(map[string]string{"status": status})
	}))
	defer api.Close()
	task := Task{ID: "task", WorkspaceID: "ws", IssueID: "issue"}
	cwd := t.TempDir()
	mcp, set, err := startTaskHarnessPlatform(context.Background(), task, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_test"}, cwd, harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Error("wrong model protocol")
			w.WriteHeader(400)
			return
		}
		var body struct {
			Input json.RawMessage
			Tools []struct {
				Name       string
				Parameters json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid model request")
			w.WriteHeader(400)
			return
		}
		found := false
		for _, tool := range body.Tools {
			if tool.Name == "mcp__multica__multica_request" {
				found = true
				if !strings.Contains(string(tool.Parameters), "body") {
					t.Error("model did not receive request body schema")
				}
			}
		}
		if !found {
			t.Error("business tool missing from model request")
		}
		step := steps.Add(1)
		var item map[string]any
		args := `{"method":"PUT","path":"/api/issues/issue"}`
		switch step {
		case 1:
		case 2:
			if !strings.Contains(string(body.Input), "Request was not sent") || !strings.Contains(string(body.Input), "body") {
				t.Error("missing body feedback did not reach the model")
			}
			if reads.Load() != 0 || updates.Load() != 0 {
				t.Error("malformed call reached the business API")
			}
			args = `{"method":"GET","path":"/api/issues/issue"}`
		case 3:
			if reads.Load() != 1 || updates.Load() != 0 || !strings.Contains(string(body.Input), "backlog") {
				t.Error("issue was not read before corrected update")
			}
			args = `{"method":"PUT","path":"/api/issues/issue","body":{"status":"in_progress"}}`
		case 4:
			if updates.Load() != 1 || !strings.Contains(string(body.Input), "in_progress") {
				t.Error("corrected update result did not reach the model")
			}
			item = map[string]any{"type": "message", "id": "msg_final", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "issue updated", "annotations": []any{}}}}
		default:
			t.Error("unexpected model retry")
			w.WriteHeader(400)
			return
		}
		if item == nil {
			item = map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", step), "call_id": fmt.Sprintf("call_%d", step), "name": "mcp__multica__multica_request", "arguments": args, "status": "completed"}
		}
		responseID := fmt.Sprintf("resp_%d", step)
		response := map[string]any{"id": responseID, "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": responseID, "status": "in_progress"}},
			{"type": "response.output_item.added", "output_index": 0, "item": item},
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": response},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer model.Close()
	options := agent.HarnessOptions{Distribution: distribution, Profile: harness.Profile{Home: t.TempDir(), Gateway: model.URL + "/v1", Model: "fake-gpt", API: "responses", ContextTokens: 1000000, MaxOutputTokens: 1024, MCP: mcp}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-model-token"}}
	session, err := agent.NewHarness(options).Execute(context.Background(), buildHarnessPrompt(task), agent.ExecOptions{Cwd: cwd, Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "issue updated" || !session.TerminalObserved() || steps.Load() != 4 || reads.Load() != 1 || updates.Load() != 1 {
		t.Fatalf("result %+v; steps=%d reads=%d updates=%d", result, steps.Load(), reads.Load(), updates.Load())
	}
}

func TestHarnessDistributionOntologyChat(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	distribution, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	const extraction = "nuwa_extract"
	const readOntology = "nuwa_read_ontology"
	const preview = "annotation_preview"
	const remote = "nuwa_mcp_inspect"
	var calls, steps atomic.Int32
	task := Task{
		ID: "ontology-run", WorkspaceID: "workspace", ChatSessionID: "chat",
		ChatMessage: "Use the approved annotation rules to inspect IMG-01.",
		Attempt:     2, DispatchedAt: "2026-12-03T08:00:00Z",
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mdt_fixture" {
			t.Error("missing run credential")
			w.WriteHeader(403)
			return
		}
		prefix := "/api/daemon/tasks/" + task.ID + "/harness/"
		switch r.URL.Path {
		case prefix + "ontology-tools":
			_ = json.NewEncoder(w).Encode([]nuwa.Tool{
				nuwa.Extraction, nuwa.PublishedOntology,
				{Name: preview, Description: "Preview the selected images", InputSchema: json.RawMessage(`{"type":"object","properties":{"version_id":{"type":"string"},"image_ids":{"type":"array","items":{"type":"string"}}},"required":["version_id","image_ids"]}`)},
				{Name: remote, Description: "Inspect one eligible image", InputSchema: json.RawMessage(`{"type":"object","properties":{"image_id":{"type":"string"}},"required":["image_id"]}`)},
			})
			return
		}
		var req struct {
			Claim     harness.Claim
			Tool      string
			Arguments map[string]json.RawMessage
			Command   map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
			req.Claim.Attempt != task.Attempt || req.Claim.DispatchedAt != task.DispatchedAt {
			t.Error("tool call lost its claim")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case prefix + "ontology":
			if req.Command["action"] != "status" {
				t.Error("wrong extraction command")
			}
			fmt.Fprint(w, `{"extraction":{"revision":7,"stage":"building"}}`)
		case prefix + "ontology-read":
			if req.Tool != readOntology || string(req.Arguments["file"]) != `"m3-rule-model.yaml"` {
				t.Error("wrong bound ontology read")
			}
			fmt.Fprint(w, `{"version_id":"published-ontology","content":"Only eligible images","tools":{"PreviewSubset":"annotation_preview","InspectImage":"nuwa_mcp_inspect"}}`)
		case prefix + "annotation":
			var imageIDs []string
			if req.Tool != preview || string(req.Arguments["version_id"]) != `"dataset-version"` ||
				json.Unmarshal(req.Arguments["image_ids"], &imageIDs) != nil || !slices.Equal(imageIDs, []string{"IMG-01"}) {
				t.Error("annotation preview lost its selected image or dataset version")
			}
			fmt.Fprint(w, `{"preview":{"id":"subset-preview","image_ids":["IMG-01"],"confirmed":false}}`)
		case prefix + "ontology-mcp":
			if req.Tool != remote || string(req.Arguments["image_id"]) != `"IMG-01"` {
				t.Error("wrong remote business call")
			}
			fmt.Fprint(w, `{"isError":true,"content":[{"type":"text","text":"IMG-01 was reserved by another task"}]}`)
		default:
			w.WriteHeader(404)
			return
		}
		calls.Add(1)
	}))
	defer api.Close()
	client := NewClient(api.URL)
	client.SetToken("mdt_fixture")
	cwd := t.TempDir()
	config, host, err := startTaskHarnessPlatform(context.Background(), task, client, api.URL, nil, cwd, harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages json.RawMessage
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "ontology-chat-model" {
			t.Error("Harness did not use the configured chat model")
			w.WriteHeader(400)
			return
		}
		hasTool := func(name string) bool {
			return slices.ContainsFunc(req.Tools, func(tool struct{ Function struct{ Name string } }) bool {
				return tool.Function.Name == "mcp__multica__"+name
			})
		}
		for _, name := range []string{extraction, readOntology, preview, remote} {
			if !hasTool(name) {
				t.Errorf("missing %s from Harness tool inventory", name)
			}
		}
		var name, args, expected string
		step := steps.Add(1)
		switch step {
		case 1:
			name, args, expected = extraction, `{"action":"status"}`, "inspect IMG-01"
		case 2:
			name, args, expected = readOntology, `{"file":"m3-rule-model.yaml"}`, "building"
		case 3:
			name, args, expected = preview, `{"version_id":"dataset-version","image_ids":["IMG-01"]}`, "published-ontology"
		case 4:
			name, args, expected = remote, `{"image_id":"IMG-01"}`, "subset-preview"
		case 5:
			expected = "IMG-01 was reserved by another task"
		default:
			t.Error("unexpected model step")
			w.WriteHeader(400)
			return
		}
		if !strings.Contains(string(req.Messages), expected) || calls.Load() != step-1 {
			t.Errorf("step %d did not observe %q after %d calls", step, expected, calls.Load())
		}
		w.Header().Set("Content-Type", "text/event-stream")
		delta := map[string]any{"role": "assistant"}
		finish := "stop"
		if name == "" {
			delta["content"] = "IMG-01 is already reserved."
		} else {
			finish = "tool_calls"
			delta["tool_calls"] = []any{map[string]any{
				"index": 0, "id": fmt.Sprint("call_", step), "type": "function",
				"function": map[string]any{"name": "mcp__multica__" + name, "arguments": args},
			}}
		}
		for _, choice := range []map[string]any{
			{"index": 0, "delta": delta},
			{"index": 0, "delta": map[string]any{}, "finish_reason": finish},
		} {
			raw, _ := json.Marshal(map[string]any{"id": fmt.Sprint("model_", step), "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	options := agent.HarnessOptions{
		Distribution: distribution,
		Profile: harness.Profile{
			Home: t.TempDir(), Gateway: model.URL + "/v1", Model: "ontology-chat-model",
			ContextTokens: 32768, MaxOutputTokens: 1024, MCP: config,
		},
		Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fixture"},
	}
	session, err := agent.NewHarness(options).Execute(context.Background(), buildHarnessPrompt(task), agent.ExecOptions{Cwd: cwd, Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "IMG-01 is already reserved." || steps.Load() != 5 || calls.Load() != 4 {
		t.Fatalf("unexpected chat result: %+v, steps=%d calls=%d", result, steps.Load(), calls.Load())
	}
}
