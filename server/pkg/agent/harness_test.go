package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
)

// The test binary is the fake SDK peer. No Node or installed agent is resolved.
var _ = flag.String("profile", "", "fake SDK profile")
var _ = flag.String("patch", "", "fake SDK patch")

func TestHarnessHelperProcess(t *testing.T) {
	mode := os.Getenv("MULTICA_FAKE_HARNESS")
	if mode == "" {
		return
	}
	send := func(value any) { raw, _ := json.Marshal(value); os.Stdout.Write(append(raw, '\n')) }
	reply := func(id json.RawMessage, value any) { send(map[string]any{"jsonrpc": "2.0", "id": id, "result": value}) }
	prompts := 0
	session := ""
	var waiting json.RawMessage
	event := func(seq int, reason string) {
		endReason := map[string]any{"kind": reason}
		if mode == "model-error" {
			endReason["error"] = map[string]any{"code": os.Getenv("MULTICA_FAKE_HARNESS_ERROR_CODE"), "message": "400: private prompt, Bearer provider-secret, http://private-provider.example"}
		}
		send(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": session, "event": map[string]any{"type": "turn/end", "seq": seq, "data": map[string]any{"reason": endReason}}}})
		if mode != "missing-flush" {
			send(map[string]any{"jsonrpc": "2.0", "method": "multica.session-flushed", "params": map[string]any{"sessionId": session, "seq": seq, "committed": mode != "failed-flush"}})
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var f harnessFrame
		json.Unmarshal(scanner.Bytes(), &f)
		switch f.Method {
		case "initialize":
			reply(f.ID, map[string]any{"serverInfo": map[string]any{"name": "deepseek-harness-sdk-runtime"}})
		case "session/resume":
			send(map[string]any{"jsonrpc": "2.0", "id": f.ID, "error": map[string]any{"code": -1, "message": "missing session"}})
		case "session/prompt":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			json.Unmarshal(f.Params, &p)
			session = p.SessionID
			prompts++
			reply(f.ID, map[string]any{"messageId": "receipt"})
			if mode == "exit-zero" {
				os.Exit(0)
			}
			reason := "completed"
			if mode == "model-error" {
				reason = "error"
			}
			if mode == "max-tokens" {
				reason = "max-tokens"
			}
			if mode == "supplement-error" && prompts > 1 {
				reason = "error"
			}
			if mode != "missing-end" {
				event(prompts*10, reason)
			}
			if prompts > 1 && waiting != nil {
				reply(waiting, map[string]any{})
				waiting = nil
			}
		case "session/wait":
			if mode == "supplement-error" && prompts == 1 {
				waiting = f.ID
			} else {
				reply(f.ID, map[string]any{})
			}
		case "shutdown":
			reply(f.ID, map[string]any{})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func fakeHarnessBackend(t *testing.T, mode string) Backend {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return NewHarness(HarnessOptions{Distribution: harness.Distribution{Node: exe, Entry: "-test.run=TestHarnessHelperProcess", Lifecycle: "/test/lifecycle.mjs"}, Profile: harness.Profile{Home: t.TempDir(), Gateway: "http://fake.invalid/v1", Model: "fake-model", MaxOutputTokens: 1024}, Env: []string{"MULTICA_FAKE_HARNESS=" + mode}})
}
func TestHarnessDurabilityAndFailure(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		resume     bool
	}{{"completed", "completed", false}, {"failed-flush", "failed", false}, {"max-tokens", "failed", false}, {"exit-zero", "failed", false}, {"missing-flush", "timeout", false}, {"missing-end", "timeout", false}, {"completed", "failed", true}} {
		t.Run(tc.mode+map[bool]string{true: "-resume"}[tc.resume], func(t *testing.T) {
			opts := ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second}
			if tc.resume {
				opts.ResumeSessionID = "missing-session"
			}
			session, err := fakeHarnessBackend(t, tc.mode).Execute(context.Background(), "prompt", opts)
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != tc.want {
				t.Fatalf("got %+v, want %s", result, tc.want)
			}
			if _, ok := <-session.Result; ok {
				t.Fatal("more than one result")
			}
			if tc.want == "completed" && !session.TerminalObserved() {
				t.Fatal("missing durability barrier")
			}
		})
	}
}
func TestHarnessSupplementUsesLatestOutcome(t *testing.T) {
	session, err := fakeHarnessBackend(t, "supplement-error").Execute(context.Background(), "first", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second, EnableTaskSupplement: true})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for !session.SupplementReady() {
		if time.Now().After(deadline) {
			t.Fatal("not ready")
		}
		time.Sleep(time.Millisecond)
	}
	if err = session.Supplement(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("first turn hid supplemental failure: %+v", result)
	}
	if err = session.Supplement(context.Background(), "late"); err == nil {
		t.Fatal("accepted input after terminal")
	}
}

func TestHarnessModelFailureIsActionableAndRedacted(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{"INVALID_REQUEST", "DeepSeek Harness model request rejected (INVALID_REQUEST); check the model API protocol and request limits"},
		{"AUTH", "DeepSeek Harness model authentication failed (AUTH)"},
		{"RATE_LIMIT", "DeepSeek Harness model rate limited (RATE_LIMIT)"},
		{"SERVER", "DeepSeek Harness model service failed (SERVER)"},
		{"QUOTA", "DeepSeek Harness model rate limited (QUOTA)"},
		{"ACCOUNT_QUOTA", "DeepSeek Harness model rate limited (ACCOUNT_QUOTA)"},
		{"CONTEXT_WINDOW_EXCEEDED", "DeepSeek Harness model context limit exceeded (CONTEXT_WINDOW_EXCEEDED)"},
		{"TIMEOUT", "DeepSeek Harness model request timed out (TIMEOUT)"},
		{"TRANSPORT", "DeepSeek Harness model connection failed (TRANSPORT)"},
		{"EMPTY_RESPONSE", "DeepSeek Harness model returned an empty response (EMPTY_RESPONSE)"},
		{"UNSUPPORTED_REASONING_EFFORT", "DeepSeek Harness model reasoning setting is unsupported (UNSUPPORTED_REASONING_EFFORT)"},
		{"UNRECOGNIZED", "DeepSeek Harness stopped: error"},
		{"AUTH: Bearer injected-secret", "DeepSeek Harness stopped: error"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			b := fakeHarnessBackend(t, "model-error").(*harnessBackend)
			b.options.Env = append(b.options.Env, "MULTICA_FAKE_HARNESS_ERROR_CODE="+tc.code)
			s, err := b.Execute(context.Background(), "prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for range s.Messages {
			}
			r := <-s.Result
			if r.Status != "failed" || r.Error != tc.want {
				t.Fatalf("got status %q, error %q; want %q", r.Status, r.Error, tc.want)
			}
			for _, secret := range []string{"provider-secret", "private prompt", "private-provider", "injected-secret"} {
				if strings.Contains(r.Error, secret) {
					t.Fatal("provider details leaked")
				}
			}
		})
	}
}
