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
)

func TestHarnessDistributionToolPermissions(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprintf("write=%v", write), func(t *testing.T) {
			cwd := t.TempDir()
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []map[string]any `json:"messages"`
					Tools    []struct {
						Function struct {
							Name string `json:"name"`
						} `json:"function"`
					} `json:"tools"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid model request")
					w.WriteHeader(400)
					return
				}
				n := requests.Add(1)
				for _, tool := range body.Tools {
					if tool.Function.Name == "bash" || tool.Function.Name == "subagent" || tool.Function.Name == "schedule" {
						t.Errorf("disabled tool exposed: %s", tool.Function.Name)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					args, _ := json.Marshal(map[string]any{"file_path": filepath.Join(cwd, "created.txt"), "content": "written by official tool"})
					chunk := map[string]any{"id": "test", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "tool-1", "type": "function", "function": map[string]any{"name": "write", "arguments": string(args)}}}}, "finish_reason": nil}}}
					raw, _ := json.Marshal(chunk)
					fmt.Fprintf(w, "data: %s\n\n", raw)
					fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
				} else {
					raw, _ := json.Marshal(body.Messages)
					if !strings.Contains(string(raw), "tool-1") {
						t.Error("tool result missing from next official model step")
					}
					fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				}
			}))
			defer upstream.Close()
			opts := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: t.TempDir(), Gateway: upstream.URL, Model: "fake-model", ContextTokens: 32768, MaxOutputTokens: 1024, Permissions: harness.Config{WriteFiles: write}}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-only-key"}}
			session, err := NewHarness(opts).Execute(context.Background(), "Write the file.", ExecOptions{Cwd: cwd, Timeout: 45 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			calls, results := 0, 0
			for m := range session.Messages {
				if m.Type == MessageToolUse {
					calls++
				}
				if m.Type == MessageToolResult {
					results++
				}
			}
			result := <-session.Result
			if result.Status != "completed" {
				t.Fatalf("%+v", result)
			}
			data, err := os.ReadFile(filepath.Join(cwd, "created.txt"))
			if write {
				if err != nil || string(data) != "written by official tool" {
					t.Fatal("official write failed", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("read-only policy allowed write")
			}
			if calls != 1 || results != 1 || requests.Load() != 2 {
				t.Fatalf("tool wiring calls=%d results=%d model=%d", calls, results, requests.Load())
			}
		})
	}
}
