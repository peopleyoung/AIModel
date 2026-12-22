package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
			endReason["error"] = map[string]any{"code": os.Getenv("MULTICA_FAKE_HARNESS_ERROR_CODE"), "message": `HTTP 400 invalid_api_key token="private prompt token" Authorization: Bearer provider-secret`}
		}
		eventData := map[string]any{"reason": endReason}
		if mode == "invalid-event" {
			eventData["reason"] = "malformed event detail"
		}
		send(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": session, "event": map[string]any{"type": "turn/end", "seq": seq, "data": eventData}}})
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
			if mode == "supplement-fail-exit" && prompts > 1 {
				send(map[string]any{"jsonrpc": "2.0", "id": f.ID, "error": map[string]any{"code": -32055, "message": "supplement request failed"}})
				os.Exit(1)
			}
			reply(f.ID, map[string]any{"messageId": "receipt"})
			if mode == "notify-extensions" {
				send(map[string]any{"jsonrpc": "2.0", "method": "server/heartbeat"})
				send(map[string]any{"jsonrpc": "2.0", "method": "server/extensions", "params": map[string]any{"unrelated": []any{"shape", "is", "different"}}})
			}
			if mode == "invalid-frame" {
				os.Stdout.Write([]byte("not-json\n"))
				os.Exit(0)
			}
			if mode == "oversized-frame" {
				os.Stdout.Write([]byte(strings.Repeat("x", (16<<20)+1) + "\n"))
				os.Exit(0)
			}
			if mode == "nonzero-exit" {
				os.Exit(1)
			}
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
			if mode != "missing-end" && mode != "cancelled-nonzero-exit" {
				event(prompts*10, reason)
			}
			if prompts > 1 && waiting != nil {
				reply(waiting, map[string]any{})
				waiting = nil
			}
		case "session/wait":
			if (mode == "supplement-error" || mode == "supplement-fail-exit") && prompts == 1 {
				waiting = f.ID
			} else {
				reply(f.ID, map[string]any{})
			}
		case "shutdown":
			reply(f.ID, map[string]any{})
			if mode == "cancelled-nonzero-exit" {
				os.Exit(1)
			}
			if mode == "completed-slow-shutdown" {
				time.Sleep(5 * time.Second)
				return
			}
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestHarnessCompletedResultIgnoresSlowProcessCleanup(t *testing.T) {
	b := fakeHarnessBackend(t, "completed-slow-shutdown").(*harnessBackend)
	var failure error
	b.options.OnFailure = func(err error) { failure = err }
	session, err := b.Execute(context.Background(), "prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	if failure != nil {
		t.Fatalf("slow cleanup triggered failure: %v", failure)
	}
}

func TestHarnessCancellationDoesNotReportProcessExitFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failureCh := make(chan error, 1)
	b := fakeHarnessBackend(t, "cancelled-nonzero-exit").(*harnessBackend)
	b.options.OnFailure = func(err error) { failureCh <- err }
	session, err := b.Execute(ctx, "prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for message := range session.Messages {
		if message.Type == MessageStatus && message.Status == "running" {
			cancel()
		}
	}
	result := <-session.Result
	if result.Status != "cancelled" {
		t.Fatalf("result = %+v", result)
	}
	select {
	case failure := <-failureCh:
		if !errors.Is(failure, context.Canceled) {
			t.Fatalf("failure does not preserve cancellation: %v", failure)
		}
		if text := harnessErrorTreeText(failure); strings.Contains(text, "exit status 1") {
			t.Fatalf("process shutdown exit upgraded cancellation: %s", text)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation failure callback was not called")
	}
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
	}{{"completed", "completed", false}, {"notify-extensions", "completed", false}, {"failed-flush", "failed", false}, {"max-tokens", "failed", false}, {"exit-zero", "failed", false}, {"missing-flush", "timeout", false}, {"missing-end", "timeout", false}, {"completed", "failed", true}} {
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
		{"INVALID_REQUEST", "模型请求被拒绝（INVALID_REQUEST），请检查模型 API 协议与请求参数限制"},
		{"AUTH", "模型认证失败（AUTH），请检查模型 API Key 配置"},
		{"RATE_LIMIT", "模型服务触发限流或配额不足（RATE_LIMIT）"},
		{"SERVER", "模型服务内部异常（SERVER）"},
		{"QUOTA", "模型服务触发限流或配额不足（QUOTA）"},
		{"ACCOUNT_QUOTA", "模型服务触发限流或配额不足（ACCOUNT_QUOTA）"},
		{"CONTEXT_WINDOW_EXCEEDED", "超出模型上下文长度限制（CONTEXT_WINDOW_EXCEEDED）"},
		{"TIMEOUT", "模型请求超时（TIMEOUT）"},
		{"TRANSPORT", "模型网络连接中断（TRANSPORT）"},
		{"EMPTY_RESPONSE", "模型返回空响应（EMPTY_RESPONSE）"},
		{"UNSUPPORTED_REASONING_EFFORT", "当前模型不支持所选推理强度设置（UNSUPPORTED_REASONING_EFFORT）"},
		{"UNRECOGNIZED", "AIModel 智能引擎已停止：error"},
		{"AUTH: Bearer injected-secret", "AIModel 智能引擎已停止：error"},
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

func TestHarnessFailureRetainsStageAndRPCDetails(t *testing.T) {
	b := fakeHarnessBackend(t, "completed").(*harnessBackend)
	var failure error
	b.options.OnFailure = func(err error) { failure = err }
	session, err := b.Execute(context.Background(), "private prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second, ResumeSessionID: "missing-session"})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || result.Error != "AIModel 智能引擎执行失败" {
		t.Fatalf("product result = %+v", result)
	}
	var stageErr *HarnessStageError
	if !errors.As(failure, &stageErr) || stageErr.Stage != "resume" || stageErr.Method != "session/resume" {
		t.Fatalf("failure stage = %#v, error = %v", stageErr, failure)
	}
	if failure.Error() != "AIModel 智能引擎执行失败" {
		t.Fatalf("stage error text = %q", failure.Error())
	}
	var rpcErr *HarnessRPCError
	if !errors.As(failure, &rpcErr) || rpcErr.Method != "session/resume" || rpcErr.Code != -1 || rpcErr.Message != "missing session" {
		t.Fatalf("RPC detail = %#v, error = %v", rpcErr, failure)
	}
}

func TestHarnessEventDecodeFailureKeepsGenericProductError(t *testing.T) {
	b := fakeHarnessBackend(t, "invalid-event").(*harnessBackend)
	var failure error
	b.options.OnFailure = func(err error) { failure = err }
	session, err := b.Execute(context.Background(), "prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || result.Error != "AIModel 智能引擎执行失败" {
		t.Fatalf("product result = %+v", result)
	}
	var stageErr *HarnessStageError
	if !errors.As(failure, &stageErr) || stageErr.Stage != "event_decode" || stageErr.Method != "turn/end" {
		t.Fatalf("failure stage = %#v, error = %v", stageErr, failure)
	}
}

func TestHarnessModelErrorDiagnosticsPreserveSafeRootCause(t *testing.T) {
	b := fakeHarnessBackend(t, "model-error").(*harnessBackend)
	b.options.Env = append(b.options.Env, "MULTICA_FAKE_HARNESS_ERROR_CODE=INVALID_REQUEST")
	var failure error
	b.options.OnFailure = func(err error) { failure = err }
	session, err := b.Execute(context.Background(), "private prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || result.Error != "模型请求被拒绝（INVALID_REQUEST），请检查模型 API 协议与请求参数限制" {
		t.Fatalf("product result = %+v", result)
	}
	var stageErr *HarnessStageError
	if !errors.As(failure, &stageErr) || stageErr.Stage != "wait" || stageErr.Method != "session/wait" {
		t.Fatalf("diagnostic stage = %#v, error = %v", stageErr, failure)
	}
	diagnostic := stageErr.Err.Error()
	for _, want := range []string{`outcome "error"`, `code "INVALID_REQUEST"`, "HTTP 400 invalid_api_key"} {
		if !strings.Contains(diagnostic, want) {
			t.Errorf("diagnostic omitted %q: %s", want, diagnostic)
		}
	}
	for _, secret := range []string{"private prompt token", "provider-secret"} {
		if strings.Contains(diagnostic, secret) || strings.Contains(result.Error, secret) {
			t.Errorf("sensitive model detail %q escaped redaction", secret)
		}
	}
}

func TestHarnessPeerAndProcessFailuresRetainUnderlyingErrors(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{mode: "nonzero-exit", want: "exit status 1"},
		{mode: "invalid-frame", want: "invalid Harness stdio frame"},
		{mode: "oversized-frame", want: "token too long"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			b := fakeHarnessBackend(t, tc.mode).(*harnessBackend)
			failureCh := make(chan error, 1)
			b.options.OnFailure = func(err error) { failureCh <- err }
			session, err := b.Execute(context.Background(), "prompt", ExecOptions{Cwd: t.TempDir(), Timeout: 8 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "failed" {
				t.Fatalf("result = %+v", result)
			}
			select {
			case failure := <-failureCh:
				if text := harnessErrorTreeText(failure); !strings.Contains(text, tc.want) {
					t.Fatalf("failure tree omitted %q: %s", tc.want, text)
				}
			case <-time.After(time.Second):
				t.Fatal("failure callback was not called")
			}
		})
	}
}

func TestHarnessSupplementFailureAndProcessExitReportOnce(t *testing.T) {
	b := fakeHarnessBackend(t, "supplement-fail-exit").(*harnessBackend)
	failures := make(chan error, 2)
	b.options.OnFailure = func(err error) { failures <- err }
	session, err := b.Execute(context.Background(), "first", ExecOptions{Cwd: t.TempDir(), Timeout: 5 * time.Second, EnableTaskSupplement: true})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for !session.SupplementReady() {
		if time.Now().After(deadline) {
			t.Fatal("supplement did not become ready")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.Supplement(context.Background(), "second"); err == nil {
		t.Fatal("supplement unexpectedly succeeded")
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("result = %+v", result)
	}
	select {
	case failure := <-failures:
		text := harnessErrorTreeText(failure)
		for _, want := range []string{"supplement request failed", "exit status 1"} {
			if !strings.Contains(text, want) {
				t.Errorf("failure tree omitted %q: %s", want, text)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("failure callback was not called")
	}
	select {
	case duplicate := <-failures:
		t.Fatalf("duplicate failure callback: %v", duplicate)
	default:
	}
}

func harnessErrorTreeText(err error) string {
	if err == nil {
		return ""
	}
	parts := []string{err.Error()}
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range many.Unwrap() {
			parts = append(parts, harnessErrorTreeText(child))
		}
	} else if child := errors.Unwrap(err); child != nil {
		parts = append(parts, harnessErrorTreeText(child))
	}
	return strings.Join(parts, "\n")
}
