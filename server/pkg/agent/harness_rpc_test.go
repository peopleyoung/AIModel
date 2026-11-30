package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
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
