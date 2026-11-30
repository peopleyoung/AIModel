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

// This executes only an explicitly supplied managed distribution against a fake
// HTTP model. It never discovers installed CLIs or reads model account config.
func TestHarnessDistributionResume(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("set MULTICA_TEST_HARNESS_DIR to the test distribution")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-run-token" {
			t.Errorf("unexpected model route/auth")
			w.WriteHeader(400)
			return
		}
		var req struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid model body")
			w.WriteHeader(400)
			return
		}
		n := requests.Add(1)
		if req.Model != "fake-model" {
			t.Errorf("model %q", req.Model)
		}
		if n > 1 {
			raw, _ := json.Marshal(req.Messages)
			if !strings.Contains(string(raw), "first answer") {
				t.Error("resumed history lost the first answer")
			}
		}
		answer := "first answer"
		if n > 1 {
			answer = "second answer"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":null}]}\n\n", answer)
		fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	home := t.TempDir()
	cwd := t.TempDir()
	options := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: home, WorkDir: cwd, Gateway: server.URL + "/v1", Model: "fake-model", ContextTokens: 32768, MaxOutputTokens: 1024, Instructions: "Answer the user's message. Do not call tools."}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-run-token"}}
	run := func(resume, prompt string) Result {
		t.Helper()
		session, err := NewHarness(options).Execute(context.Background(), prompt, ExecOptions{Cwd: cwd, Timeout: 45 * time.Second, ResumeSessionID: resume})
		if err != nil {
			t.Fatal(err)
		}
		for m := range session.Messages {
			t.Logf("%s: %s", m.Type, m.Content)
		}
		result := <-session.Result
		if result.Status != "completed" {
			t.Fatalf("result: %+v", result)
		}
		if !session.TerminalObserved() {
			t.Fatal("missing terminal durability barrier")
		}
		return result
	}
	first := run("", "first prompt")
	if first.Output != "first answer" {
		t.Fatalf("first output %q", first.Output)
	}
	files, err := filepath.Glob(filepath.Join(home, "sessions", "**"))
	if err != nil || len(files) == 0 {
		t.Fatal("no official session files")
	}
	second := run(first.SessionID, "second prompt")
	if second.SessionID != first.SessionID || second.Output != "second answer" {
		t.Fatalf("resume %+v", second)
	}
}
