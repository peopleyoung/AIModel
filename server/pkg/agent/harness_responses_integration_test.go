package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestHarnessDistributionResponses(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer provider-only-key" || body["store"] != false || body["model"] != "fake-model" || body["max_output_tokens"] != float64(1024) {
			t.Error("wrong protocol, model, budget, persistence or provider credential")
		}
		calls.Add(1)
		writeHarnessFakeResponses(w, "responses answer")
	}))
	defer upstream.Close()
	caps := llm.Capabilities{API: "responses", StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxTools: 128, MaxToolArgumentBytes: 1 << 20}
	client := llm.New(llm.Config{BaseURL: upstream.URL, APIKey: "provider-only-key", DefaultModel: "fake-model", Capabilities: caps})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer fake-run-token" {
			t.Error("wrong Harness route or run credential")
			w.WriteHeader(403)
			return
		}
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		response, err := client.Forward(r.Context(), "responses", body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if err := llm.CopyProxyResponse(w, response); err != nil {
			t.Error(err)
		}
	}))
	defer gateway.Close()
	options := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: t.TempDir(), Gateway: gateway.URL + "/v1", Model: "fake-model", API: "responses", ContextTokens: 32768, MaxOutputTokens: 1024}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-run-token"}}
	session, err := NewHarness(options).Execute(context.Background(), "Answer with text.", ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "responses answer" || calls.Load() != 1 || !session.TerminalObserved() {
		t.Fatalf("result %+v; upstream calls %d", result, calls.Load())
	}
}

func writeHarnessFakeResponses(w http.ResponseWriter, answer string) {
	item := map[string]any{"type": "message", "id": "msg_fake", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": answer, "annotations": []any{}}}}
	response := map[string]any{"id": "resp_fake", "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "resp_fake", "status": "in_progress"}},
		{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "msg_fake", "role": "assistant", "content": []any{}}},
		{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": answer},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		raw, _ := json.Marshal(event)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
	}
}

// The official adapter owns conversion when an existing Chat Completions
// session switches to a Responses deployment, including its foreign tool IDs.
func TestHarnessDistributionResumeChatToResponses(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	home := t.TempDir()
	longID := "call_" + strings.Repeat("g", 39)
	var chatCalls, responsesCalls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid model request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			var name string
			json.Unmarshal(body["model"], &name)
			if name != "fake-grok" {
				t.Error("wrong initial model")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if chatCalls.Add(1) == 1 {
				args, _ := json.Marshal(map[string]any{"file_path": filepath.Join(cwd, "history.txt"), "content": "official tool result"})
				chunk := map[string]any{"id": "chat_fake", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": longID, "type": "function", "function": map[string]any{"name": "write", "arguments": string(args)}}}}, "finish_reason": nil}}}
				raw, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", raw)
				fmt.Fprint(w, `data: {"id":"chat_fake","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			} else {
				fmt.Fprint(w, `data: {"id":"chat_fake","choices":[{"index":0,"delta":{"role":"assistant","content":"old model answer"},"finish_reason":null}]}`+"\n\n"+`data: {"id":"chat_fake","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}
		case "/v1/responses":
			responsesCalls.Add(1)
			var name string
			json.Unmarshal(body["model"], &name)
			if name != "fake-gpt" {
				t.Error("wrong resumed model")
			}
			var items []struct {
				Type, Role string
				CallID     string `json:"call_id"`
				Content    json.RawMessage
			}
			if json.Unmarshal(body["input"], &items) != nil {
				t.Error("invalid Responses history")
			}
			calls := map[string]bool{}
			results := map[string]bool{}
			hasAnswer := false
			for _, item := range items {
				switch item.Type {
				case "function_call":
					calls[item.CallID] = true
				case "function_call_output":
					results[item.CallID] = true
				}
				if strings.Contains(string(item.Content), "old model answer") {
					hasAnswer = true
				}
			}
			if len(calls) != 1 || len(results) != 1 || !hasAnswer {
				t.Error("resumed history lost its answer or tool exchange")
			}
			for id := range calls {
				if id == "" || !results[id] {
					t.Error("converted tool IDs are unpaired")
				}
			}
			writeHarnessFakeResponses(w, "resumed GPT answer")
		default:
			t.Error("wrong model protocol route")
			w.WriteHeader(400)
		}
	}))
	defer model.Close()
	options := HarnessOptions{Distribution: d, Profile: harness.Profile{Home: home, Gateway: model.URL + "/v1", Model: "fake-grok", ContextTokens: 1000000, MaxOutputTokens: 1024, Permissions: harness.Config{WriteFiles: true}}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-only-key"}}
	run := func(resume string) Result {
		t.Helper()
		s, e := NewHarness(options).Execute(context.Background(), "Answer briefly.", ExecOptions{Cwd: cwd, Timeout: 45 * time.Second, ResumeSessionID: resume})
		if e != nil {
			t.Fatal(e)
		}
		for range s.Messages {
		}
		r := <-s.Result
		if r.Status != "completed" || !s.TerminalObserved() {
			t.Fatalf("result %+v", r)
		}
		return r
	}
	first := run("")
	options.Profile.API = "responses"
	options.Profile.Model = "fake-gpt"
	second := run(first.SessionID)
	if second.SessionID != first.SessionID || second.Output != "resumed GPT answer" || chatCalls.Load() != 2 || responsesCalls.Load() != 1 {
		t.Fatalf("result %+v; Chat calls %d; Responses calls %d", second, chatCalls.Load(), responsesCalls.Load())
	}
}
