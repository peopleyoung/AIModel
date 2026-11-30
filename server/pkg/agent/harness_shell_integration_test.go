package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestHarnessDistributionShellCredentialBoundary(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell contract; Windows uses the official PowerShell tool")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			args, _ := json.Marshal(map[string]any{"description": "Check scoped credential boundary", "command": `if [ -n "$DSH_MULTICA_MODEL_TOKEN" ]; then printf model-key-leaked; exit 1; fi; if [ "$DSH_MULTICA_TOKEN" = "mat_fake_business" ]; then python3 -c 'import os,json; e=json.loads(os.environ.get("DSH_MULTICA_ENV","{}")); assert e == {"CVAT_TOKEN":"fake_cvat_key","CVAT_URL":"http://fake.invalid"}' || exit 1; printf credential-boundary-ok; else printf missing-business-token; exit 1; fi`})
			raw, _ := json.Marshal(map[string]any{"id": "test", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "shell-1", "type": "function", "function": map[string]any{"name": "bash", "arguments": string(args)}}}}}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
			fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		} else {
			raw, _ := json.Marshal(body.Messages)
			if !strings.Contains(string(raw), "credential-boundary-ok") {
				t.Error("official subprocess lost credential boundary")
			}
			fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer upstream.Close()
	options := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: t.TempDir(), Gateway: upstream.URL, Model: "fake-model", ContextTokens: 32768, MaxOutputTokens: 1024, Permissions: harness.Config{Shell: true}, ShellEnvNames: []string{"CVAT_TOKEN", "CVAT_URL"}}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake_model_key", "MULTICA_TOKEN=mat_fake_business", "CVAT_TOKEN=fake_cvat_key", "CVAT_URL=http://fake.invalid"}}
	session, err := NewHarness(options).Execute(context.Background(), "Check credentials.", ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for message := range session.Messages {
		if message.Type == MessageToolResult && !strings.Contains(message.Output, "credential-boundary-ok") {
			t.Errorf("shell result %s", message.Output)
		}
	}
	result := <-session.Result
	if result.Status != "completed" || calls.Load() != 2 {
		t.Fatalf("%+v, calls=%d", result, calls.Load())
	}
}
