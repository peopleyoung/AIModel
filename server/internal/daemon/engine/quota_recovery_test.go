package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/agentstate"
	"github.com/multica-ai/multica/server/pkg/llm"
)

type quotaRecoveryHost struct{ writes int }

func (h *quotaRecoveryHost) Definitions() []llm.Tool {
	return []llm.Tool{{Name: "record_result", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}
}
func (h *quotaRecoveryHost) IsReadOnly(llm.ToolCall) bool { return false }
func (h *quotaRecoveryHost) Execute(context.Context, llm.ToolCall) (string, error) {
	h.writes++
	return "committed receipt", nil
}

type quotaRecoveryAdmission struct {
	attempts int
	inspect  func()
}

func (a *quotaRecoveryAdmission) Acquire(context.Context, llm.Call) (func(context.Context, llm.CallResult) error, error) {
	a.attempts++
	if a.attempts == 2 {
		a.inspect()
		return nil, &llm.QuotaError{Reason: "minute_budget", RetryAfter: time.Millisecond}
	}
	return func(context.Context, llm.CallResult) error { return nil }, nil
}

func TestEngineContinuesAfterQuotaWaitWithoutReplayingCommittedWrite(t *testing.T) {
	host := &quotaRecoveryHost{}
	store := &memoryStore{session: agentstate.Session{ID: "session", LeaseToken: "lease"}}
	admissions := &quotaRecoveryAdmission{inspect: func() {
		cp := store.session.Checkpoint
		if host.writes != 1 || len(cp.Tools) != 0 || cp.Messages[len(cp.Messages)-1].Content != "committed receipt" {
			t.Error("wait began before complete tool group was committed")
		}
	}}
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var request map[string]any
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("bad request")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"write-once\",\"type\":\"function\",\"function\":{\"name\":\"record_result\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			messages := request["messages"].([]any)
			last := messages[len(messages)-1].(map[string]any)
			if last["role"] != "tool" || last["content"] != "committed receipt" {
				t.Error("receipt lost after quota wait")
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"finished\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 65536, MaxTools: 10}
	retries, _ := llm.Retries(0)
	client := llm.New(llm.Config{BaseURL: srv.URL, DefaultModel: "fixture", Capabilities: caps, Admission: admissions, MaxRetries: retries})
	model := modelFunc(func(ctx context.Context, req llm.Request, _ agentstate.Session, emit func(llm.Event) error) (*llm.Response, error) {
		return client.Complete(ctx, req, emit)
	})
	session, err := New(model, store, host, Config{TaskID: "task", Model: "fixture", Capabilities: caps}).Execute(context.Background(), "record once", agent.ExecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waits := 0
	for message := range session.Messages {
		if strings.Contains(message.Content, "Waiting for shared model quota") {
			waits++
		}
	}
	result := <-session.Result
	if result.Status != "completed" || host.writes != 1 || requests != 2 || admissions.attempts != 3 || waits != 1 {
		t.Fatalf("quota recovery replayed or lost work: result=%+v writes=%d HTTP=%d admissions=%d waits=%d", result, host.writes, requests, admissions.attempts, waits)
	}
}
