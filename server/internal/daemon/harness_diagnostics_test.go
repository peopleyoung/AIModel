package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestHarnessDiagnosticWriterRedactsAndEmitsStructuredFailure(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&output, nil))
	writer := newHarnessDiagnosticWriter(logger, "task-33")
	_, _ = writer.Write([]byte("provider failed Authorization: Bearer bearer-secret x-api-key: header-secret\n"))
	_, _ = writer.Write([]byte("proxy Proxy-Authorization: Basic proxy-secret Cookie: cookie-secret\n"))
	_, _ = writer.Write([]byte("endpoint https://url-user:url-password@provider.invalid token=kv-token secret=kv-secret password=kv-password credential=kv-credential api_key=sk-proj-abcdefghijklmnopqrstuvwxyz123456 ghp_abcdefghijklmnopqrstuvwxyz1234567890\n"))
	_, _ = writer.Write([]byte("model request body: {\"messages\":[{\"content\":\"private-prompt-text\"}]}\n"))
	writer.recordFailure(&agent.HarnessStageError{
		Stage:  "resume",
		Method: "session/resume",
		Err: &agent.HarnessRPCError{
			Method:  "session/resume",
			Code:    -32041,
			Message: "provider error password=rpc-password",
		},
	})

	logged := output.String()
	for _, want := range []string{"task-33", "stage=resume", "rpc_method=session/resume", "rpc_code=-32041", "provider failed", "[OMITTED]"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("missing %q in diagnostic log %s", want, logged)
		}
	}
	for _, secret := range []string{"bearer-secret", "header-secret", "proxy-secret", "cookie-secret", "url-user:url-password", "kv-token", "kv-secret", "kv-password", "kv-credential", "sk-proj-abcdefghijklmnopqrstuvwxyz", "ghp_abcdefghijklmnopqrstuvwxyz", "private-prompt-text", "rpc-password"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("diagnostic log leaked %q: %s", secret, logged)
		}
	}
}

func TestHarnessDiagnosticWriterBoundsInputLinesAndTail(t *testing.T) {
	writer := newHarnessDiagnosticWriter(nil, "task")
	_, _ = writer.Write(bytes.Repeat([]byte("x"), harnessDiagnosticMaxInputBytes+100))
	if writer.capturedBytes != harnessDiagnosticMaxInputBytes {
		t.Fatalf("captured bytes = %d", writer.capturedBytes)
	}
	if tail := writer.stderrTail(); len(tail) > harnessDiagnosticTailBytes {
		t.Fatalf("tail bytes = %d", len(tail))
	}
	if writer.capturedLines > harnessDiagnosticMaxLines {
		t.Fatalf("captured lines = %d", writer.capturedLines)
	}

	lines := newHarnessDiagnosticWriter(nil, "task")
	long := strings.Repeat("z", harnessDiagnosticMaxRawLine*2) + "\n"
	_, _ = lines.Write([]byte(long))
	_, _ = lines.Write([]byte(strings.Repeat("ordinary diagnostic\n", harnessDiagnosticMaxLines+10)))
	tail := lines.stderrTail()
	if lines.capturedLines != harnessDiagnosticMaxLines {
		t.Fatalf("captured lines = %d", lines.capturedLines)
	}
	if len(tail) > harnessDiagnosticTailBytes {
		t.Fatalf("tail bytes = %d", len(tail))
	}
	if strings.Contains(tail, strings.Repeat("z", harnessDiagnosticMaxLineBytes+1)) {
		t.Fatal("long diagnostic line was not truncated")
	}
	if got := len(strings.Split(tail, "\n")); got > harnessDiagnosticTailLines {
		t.Fatalf("tail lines = %d", got)
	}
	if !strings.Contains(tail, "ordinary diagnostic") {
		t.Fatalf("bounded capture did not retain its rolling tail: %q", tail)
	}
	for _, line := range strings.Split(tail, "\n") {
		if len(line) > harnessDiagnosticMaxLineBytes {
			t.Fatalf("line bytes = %d", len(line))
		}
	}
}

func TestHarnessDiagnosticWriterDoesNotSuppressOrdinaryErrors(t *testing.T) {
	var output bytes.Buffer
	writer := newHarnessDiagnosticWriter(slog.New(slog.NewTextHandler(&output, nil)), "task")
	lines := []string{
		"@deepseek-ai/dsh-system-prompt: plugin loaded",
		"Harness RPC session/prompt: timed out after 15s",
		"Error: failed to parse request body: unexpected token",
		`{"status":400,"body":"invalid model parameter"}`,
		`{"type":"error","content":"upstream gateway timeout"}`,
		`model request body: {"messages":[{"content":"private one-line prompt"}]}`,
		"provider returned 400 invalid_request_error",
		"TypeError: Cannot read properties of undefined",
		"    at runTurn (/opt/harness/dist/index.js:42:11)",
		`{"error":{"message":"invalid request","contentBlocks":[]}}`,
		"upstream 502 bad gateway",
		`escaped payload: {\"messages\":[{\"content\":\"private escaped prompt\"}]}`,
		"provider returned 400 after escaped request",
	}
	for _, line := range lines {
		_, _ = writer.Write([]byte(line + "\n"))
		_, _ = writer.Write([]byte("later stderr after trigger\n"))
	}
	_, _ = writer.Write([]byte("request data {\"messages\":[\n"))
	_, _ = writer.Write([]byte("{\"role\":\"user\",\"content\":\"multiline private prompt\"},\n"))
	_, _ = writer.Write([]byte("{\"role\":\"assistant\",\"content\":\"second private prompt\"}\n"))
	_, _ = writer.Write([]byte("]}\n"))
	_, _ = writer.Write([]byte("stderr after structured block\n"))
	_, _ = writer.Write([]byte("request {\"messages\":[\n"))
	_, _ = writer.Write([]byte("{\"content\":\"suppressed body line\"}\n"))
	_, _ = writer.Write([]byte("INFO provider returned a terminal error\n"))
	_, _ = writer.Write([]byte("\"messages\":\n"))
	_, _ = writer.Write([]byte("[\n"))
	_, _ = writer.Write([]byte("{\"content\":\"split private prompt\"}\n"))
	_, _ = writer.Write([]byte("]\n"))
	_, _ = writer.Write([]byte("ERROR process continued after split request block\n"))
	_, _ = writer.Write([]byte("long request " + `"messages":[{"content":"private truncated prompt"}]` + strings.Repeat("x", harnessDiagnosticMaxRawLine*2) + "\n"))
	_, _ = writer.Write([]byte("provider returned 413 after truncated request\n"))
	_, _ = writer.Write([]byte("    at parseRequest (/opt/harness/dist/index.js:51:9)\n"))
	writer.finalize()
	writer.recordFailure(&agent.HarnessStageError{
		Stage:  "prompt",
		Method: "session/prompt",
		Err: &agent.HarnessRPCError{
			Method:  "session/prompt",
			Code:    -32041,
			Message: `failed to parse request body: invalid messages: {"messages":[{"content":"private prompt"}]} role must be assistant or user`,
		},
	})
	logged := output.String()
	for _, want := range []string{
		"dsh-system-prompt: plugin loaded", "session/prompt: timed out after 15s",
		"failed to parse request body: unexpected token", "status", "invalid model parameter", "upstream gateway timeout",
		"type", "later stderr after trigger", "stderr after structured block", "INFO provider returned a terminal error",
		"ERROR process continued after split request block", "provider returned 400 invalid_request_error", "Cannot read properties of undefined",
		"runTurn (/opt/harness/dist/index.js:42:11)", "upstream 502 bad gateway", "provider returned 400 after escaped request",
		"provider returned 413 after truncated request", "parseRequest (/opt/harness/dist/index.js:51:9)",
		"rpc_method=session/prompt", "rpc_code=-32041", "[OMITTED]",
		"role must be assistant or user",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("diagnostic log omitted %q: %s", want, logged)
		}
	}
	if strings.Contains(logged, "private prompt") {
		t.Fatalf("structured request content leaked: %s", logged)
	}
}

func TestHarnessDiagnosticWriterHandlesEscapedAndMixedRequestBlocks(t *testing.T) {
	writer := newHarnessDiagnosticWriter(nil, "task")
	for _, line := range []string{
		`escaped payload: {\"messages\":[{\"content\":\"can't stop\"}],\"status\":400}`,
		"Error: ordinary provider failure after escaped payload",
		"    at handleResponse (/opt/harness/dist/index.js:73:5)",
		`{"contentBlocks": [], "messages": [`,
		`{"role":"user","content":"private mixed request content"}`,
		"]}",
		"ERROR process continued after mixed request block",
	} {
		_, _ = writer.Write([]byte(line + "\n"))
	}
	writer.finalize()
	tail := writer.stderrTail()
	for _, want := range []string{"status", "400", "ordinary provider failure after escaped payload", "handleResponse (/opt/harness/dist/index.js:73:5)", "ERROR process continued after mixed request block"} {
		if !strings.Contains(tail, want) {
			t.Errorf("diagnostic tail omitted %q: %s", want, tail)
		}
	}
	for _, secret := range []string{"can't stop", "private mixed request content"} {
		if strings.Contains(tail, secret) {
			t.Errorf("diagnostic tail leaked %q: %s", secret, tail)
		}
	}
}

func TestHarnessDiagnosticWriterRedactsPEMAndTruncatedBoundaries(t *testing.T) {
	writer := newHarnessDiagnosticWriter(nil, "task")
	_, _ = writer.Write([]byte("-----BEGIN EC PRIVATE KEY-----\n"))
	_, _ = writer.Write([]byte("base64-private-key-material\n"))
	_, _ = writer.Write([]byte("-----END EC PRIVATE KEY-----\n"))
	_, _ = writer.Write([]byte("after pem block\n"))
	_, _ = writer.Write([]byte(strings.Repeat("x", 1000) + " sk-" + strings.Repeat("s", 5000) + "\n"))
	_, _ = writer.Write([]byte(strings.Repeat("x", 1000) + " ghp_" + strings.Repeat("g", 5000) + "\n"))
	_, _ = writer.Write([]byte(strings.Repeat("x", 1000) + " eyJhbGci." + strings.Repeat("j", 5000) + "\n"))
	_, _ = writer.Write([]byte(strings.Repeat("x", 1000) + " https://user:" + strings.Repeat("p", 5000) + "@private.example/path\n"))
	_, _ = writer.Write([]byte(`escaped payload: {\"messages\":[{\"content\":\"deeply private prompt\"}],\"status\":400}` + "\n"))
	writer.finalize()
	_, _ = writer.Write([]byte(strings.Repeat("x", 4080) + " " + "ghs_" + strings.Repeat("s", 100) + "\n"))
	_, _ = writer.Write([]byte(strings.Repeat("x", 4080) + " " + "AKIA" + strings.Repeat("A", 100) + "\n"))
	writer.finalize()
	tail := writer.stderrTail()
	for _, want := range []string{"[REDACTED PRIVATE KEY]", "after pem block", "status", "[OMITTED]"} {
		if !strings.Contains(tail, want) {
			t.Errorf("tail omitted %q: %s", want, tail)
		}
	}
	for _, secret := range []string{"base64-private-key-material", "sk-ssss", "ghp_gggg", "eyJhbGci", "user:pppp", "deeply private prompt", "ghs_ssss", "AKIAAAAA"} {
		if strings.Contains(tail, secret) {
			t.Errorf("tail leaked %q: %s", secret, tail)
		}
	}
}

func TestHarnessDiagnosticWriterSnapshotsDoNotSplitPendingCredentials(t *testing.T) {
	var output bytes.Buffer
	writer := newHarnessDiagnosticWriter(slog.New(slog.NewTextHandler(&output, nil)), "task")
	_, _ = writer.Write([]byte("Authorization: Bear"))
	_ = writer.stderrTail()
	writer.recordFailure(errors.New("failure during a partial stderr line"))
	_, _ = writer.Write([]byte("er secret-token\n"))
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 128; i++ {
			_, _ = writer.Write([]byte("Authorization: Bear"))
			_, _ = writer.Write([]byte("er secret-token\n"))
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 128; i++ {
			_ = writer.stderrTail()
			writer.recordFailure(errors.New("concurrent test failure"))
		}
	}()
	close(start)
	wg.Wait()
	writer.finalize()
	writer.recordFailure(errors.New("final test failure"))
	if strings.Contains(writer.stderrTail(), "secret-token") || strings.Contains(output.String(), "secret-token") {
		t.Fatalf("concurrent diagnostic snapshot exposed a credential: %s", output.String())
	}
}

func TestHarnessDiagnosticWriterDeduplicatesTaskIDAndDowngradesCancellation(t *testing.T) {
	var output bytes.Buffer
	base := slog.New(slog.NewTextHandler(&output, nil)).With("task", "task-33")
	writer := newHarnessDiagnosticWriter(base, "task-33")
	writer.finalize()
	writer.recordFailure(context.Canceled)
	logged := output.String()
	if count := strings.Count(logged, "task_id="); count != 1 {
		t.Fatalf("task_id appears %d times: %s", count, logged)
	}
	if !strings.Contains(logged, "level=INFO") || strings.Contains(logged, "Harness execution failed") {
		t.Fatalf("cancellation was logged as an error: %s", logged)
	}

	output.Reset()
	writer.recordFailure(errors.Join(errors.New("provider returned a real failure"), context.Canceled))
	logged = output.String()
	if !strings.Contains(logged, "level=ERROR") || !strings.Contains(logged, "Harness execution failed") {
		t.Fatalf("mixed failure and cancellation was downgraded: %s", logged)
	}
}

func TestSummarizeHarnessErrorSkipsFixedTextAndExpandsJoinedErrors(t *testing.T) {
	err := &agent.HarnessStageError{
		Stage:  "wait",
		Method: "session/wait",
		Err: errors.Join(
			&agent.HarnessRPCError{Method: "session/wait", Code: -32041, Message: `request failed password="private value"`},
			errors.New("exit status 1"),
		),
	}
	chain := strings.Join(summarizeHarnessError(err), " | ")
	for _, want := range []string{"Harness RPC session/wait failed with code -32041", "exit status 1", "[REDACTED CREDENTIAL]"} {
		if !strings.Contains(chain, want) {
			t.Errorf("error summary omitted %q: %s", want, chain)
		}
	}
	if strings.Contains(chain, "AIModel 智能引擎执行失败") || strings.Contains(chain, "private value") {
		t.Fatalf("error summary retained fixed text or a secret: %s", chain)
	}
}
