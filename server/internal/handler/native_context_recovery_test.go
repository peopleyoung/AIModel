package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agentstate"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestNativeSummaryOutputRecovery(t *testing.T) {
	for _, tc := range []struct {
		name       string
		finishes   []string
		maxOutput  int64
		text       string
		wantStatus int
		budgets    []int64
	}{
		{"default_budget_completes", []string{"stop"}, 256000, "Objective and completed read preserved.", 200, []int64{65536}},
		{"length_retries_once_with_more_room", []string{"length", "stop"}, 256000, "Recovered objective and completed read.", 200, []int64{65536, 131072}},
		{"repeated_length_preserves_history", []string{"length", "length"}, 256000, "incomplete", 502, []int64{65536, 131072}},
		{"model_cap_prevents_identical_retry", []string{"length"}, 32768, "incomplete", 502, []int64{32768}},
		{"transport_rejection_is_not_summary_retry", []string{"reject"}, 256000, "unused", 502, []int64{65536}},
		{"oversized_summary_preserves_history", []string{"stop"}, 256000, strings.Repeat("x", 129<<10), 502, []int64{65536}},
		{"nonshrinking_summary_preserves_history", []string{"stop"}, 256000, strings.Repeat("expanded history ", 2000), 502, []int64{65536}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine, token := "summary-"+uuid.NewString(), "mdt_"+uuid.NewString()
			dispatched := time.Now().UTC().Truncate(time.Microsecond)
			runtimeID := dbfx.Runtime(t, "summary recovery", testutil.Cols{"provider": "native", "daemon_id": machine})
			agentID := dbfx.Agent(t, "summary recovery", runtimeID)
			issueID := dbfx.Issue(t, "summary recovery")
			taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "running", "attempt": 1, "dispatched_at": dispatched})
			dbfx.Insert(t, "daemon_token", testutil.Cols{"workspace_id": testWorkspaceID, "daemon_id": machine, "token_hash": auth.HashToken(token), "expires_at": time.Now().Add(time.Hour)})
			checkpoint := agentstate.Checkpoint{InputTaskID: taskID, Messages: []llm.ModelMessage{
				{Role: "system", Content: "permissions"}, {Role: "user", Content: "original objective"},
				{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"original.txt"}`)}}},
				{Role: "tool", ToolCallID: "read", Content: strings.Repeat("observed historical data ", 600)},
				{Role: "assistant", Content: "read complete"}, {Role: "user", Content: "continue"},
			}}
			raw, _ := json.Marshal(checkpoint)
			lease := uuid.NewString()
			sessionID := dbfx.Insert(t, "native_session", testutil.Cols{"workspace_id": testWorkspaceID, "agent_id": agentID, "scope_type": "issue", "scope_id": issueID, "daemon_id": machine, "work_dir": t.TempDir(), "active_task_id": taskID, "active_dispatch": dispatched, "lease_token": lease, "lease_until": time.Now().Add(2 * time.Minute), "checkpoint": raw})
			var budgets []int64
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Tools               []json.RawMessage
					MaxCompletionTokens int64 `json:"max_completion_tokens"`
				}
				if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Tools) != 0 {
					t.Error("summary request must have no tools")
				}
				budgets = append(budgets, input.MaxCompletionTokens)
				var version int64
				var stored []byte
				var after agentstate.Checkpoint
				if err := testPool.QueryRow(context.Background(), "SELECT version, checkpoint FROM native_session WHERE id=$1", sessionID).Scan(&version, &stored); err != nil {
					t.Error(err)
				} else if json.Unmarshal(stored, &after) != nil || version != 0 || !equalSummaryCheckpoint(after, checkpoint) {
					t.Error("summary attempt changed original checkpoint before commit")
				}
				finish := tc.finishes[min(len(budgets)-1, len(tc.finishes)-1)]
				if finish == "reject" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				// Model the original failure: a tiny generation budget is exhausted.
				if input.MaxCompletionTokens <= 2048 {
					finish = "length"
				}
				frame, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": tc.text}, "finish_reason": finish}}})
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", frame)
			}))
			defer model.Close()
			h := &Handler{Queries: testHandler.Queries, TaskService: testHandler.TaskService, LLM: llm.New(llm.Config{BaseURL: model.URL, DefaultModel: "summary-fixture", Capabilities: llm.Capabilities{StreamingToolCalls: true, ContextTokens: 512000, MaxOutputTokens: tc.maxOutput, MaxToolArgumentBytes: 65536, MaxTools: 128}})}
			session := agentstate.Session{ID: sessionID, LeaseToken: lease, Checkpoint: checkpoint}
			r := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/native/checkpoint/compact", agentstate.CheckpointRequest{Claim: llm.NativeRequest{Attempt: 1, DispatchedAt: dispatched.Format(time.RFC3339Nano)}, Session: session}), "taskId", taskID, "operation", "compact")
			r.Header.Set("Authorization", "Bearer "+token)
			r = r.WithContext(middleware.WithDaemonContext(r.Context(), testWorkspaceID, machine))
			testutil.Call(t, h.NativeCheckpoint, r).Want(tc.wantStatus)
			if !reflect.DeepEqual(budgets, tc.budgets) {
				t.Errorf("summary request budgets=%v, want %v", budgets, tc.budgets)
			}
			var version int64
			var stored []byte
			var after agentstate.Checkpoint
			if err := testPool.QueryRow(context.Background(), "SELECT version, checkpoint FROM native_session WHERE id=$1", sessionID).Scan(&version, &stored); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(stored, &after); err != nil {
				t.Fatal(err)
			}
			if tc.wantStatus == 200 {
				if version != 1 || after.Summary == nil || !equalSummaryCheckpoint(agentstate.Checkpoint{Messages: after.Messages}, agentstate.Checkpoint{Messages: checkpoint.Messages}) {
					t.Fatal("successful compaction lost audit history or failed to commit")
				}
			} else if version != 0 || !equalSummaryCheckpoint(after, checkpoint) {
				t.Fatal("failed compaction changed durable checkpoint")
			}
		})
	}
}

func equalSummaryCheckpoint(a, b agentstate.Checkpoint) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	var l, r any
	_ = json.Unmarshal(left, &l)
	_ = json.Unmarshal(right, &r)
	return reflect.DeepEqual(l, r)
}
