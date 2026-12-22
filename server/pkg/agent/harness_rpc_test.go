package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestHarnessPeerWriteDeadline(t *testing.T) {
	inputR, inputW := io.Pipe()
	outputR, outputW := io.Pipe()
	defer inputR.Close()
	defer outputW.Close()
	defer outputR.Close()
	peer := newHarnessPeer(inputW, outputR)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := peer.call(ctx, "initialize", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
func TestHarnessPeerFinalResponseBeforeEOF(t *testing.T) {
	for i := 0; i < 20; i++ {
		inputR, inputW := io.Pipe()
		outputR, outputW := io.Pipe()
		peer := newHarnessPeer(inputW, outputR)
		go func() {
			defer inputR.Close()
			defer outputW.Close()
			s := bufio.NewScanner(inputR)
			if s.Scan() {
				var f harnessFrame
				json.Unmarshal(s.Bytes(), &f)
				raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": f.ID, "result": map[string]any{}})
				outputW.Write(append(raw, '\n'))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := peer.call(ctx, "shutdown", nil, nil)
		cancel()
		inputW.Close()
		outputR.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
func TestHarnessPeerRejectsApprovalRequest(t *testing.T) {
	inputR, inputW := io.Pipe()
	outputR, outputW := io.Pipe()
	defer inputR.Close()
	defer inputW.Close()
	defer outputR.Close()
	defer outputW.Close()
	peer := newHarnessPeer(inputW, outputR)
	outputW.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"approval/request","params":{}}` + "\n"))
	select {
	case <-peer.done:
	case <-time.After(time.Second):
		t.Fatal("unexpected approval remained open")
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.err == nil || peer.err.Error() != "unsupported Harness host request" {
		t.Fatal(peer.err)
	}
}

func TestHarnessPeerRetainsRedactedRPCErrorMetadata(t *testing.T) {
	inputR, inputW := io.Pipe()
	outputR, outputW := io.Pipe()
	peer := newHarnessPeer(inputW, outputR)
	secretMessage := "Authorization: Bearer bearer-value Proxy-Authorization: Basic basic-value x-api-key: api-value Cookie: session=cookie-value https://user:password@provider.invalid token=token-value api_key=sk-proj-abcdefghijklmnopqrstuvwxyz123456 ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	go func() {
		defer inputR.Close()
		scanner := bufio.NewScanner(inputR)
		if scanner.Scan() {
			var request harnessFrame
			_ = json.Unmarshal(scanner.Bytes(), &request)
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32041, "message": strings.Repeat(secretMessage+" ", 5)}})
			_, _ = outputW.Write(append(raw, '\n'))
		}
		_ = outputW.Close()
	}()
	err := peer.call(context.Background(), "session/prompt", map[string]any{"content": "private prompt"}, nil)
	_ = inputW.Close()
	if err == nil {
		t.Fatal("expected RPC error")
	}
	var rpcErr *HarnessRPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error type = %T, %v", err, err)
	}
	if rpcErr.Method != "session/prompt" || rpcErr.Code != -32041 {
		t.Fatalf("metadata = %#v", rpcErr)
	}
	if len(rpcErr.Message) > harnessRPCMessageLimit {
		t.Fatalf("message length = %d", len(rpcErr.Message))
	}
	if got := limitedDiagnosticText(strings.Repeat("a", harnessRPCMessageLimit+10), harnessRPCMessageLimit); len(got) != harnessRPCMessageLimit {
		t.Fatalf("limited message length = %d", len(got))
	}
	for _, secret := range []string{"bearer-value", "basic-value", "api-value", "cookie-value", "user:password", "token-value", "sk-proj-abcdefghijklmnopqrstuvwxyz", "ghp_abcdefghijklmnopqrstuvwxyz"} {
		if strings.Contains(rpcErr.Message, secret) {
			t.Fatalf("RPC error leaked %q: %s", secret, rpcErr.Message)
		}
	}
}
