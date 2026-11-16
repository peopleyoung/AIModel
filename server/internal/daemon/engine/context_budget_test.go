package engine

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/agentstate"
	"github.com/multica-ai/multica/server/pkg/llm"
	"strings"
	"testing"
)

func TestMeasuredContextPreservesLongHistoryUntilActualPressure(t *testing.T) {
	req := llm.Request{Messages: []llm.ModelMessage{{Role: "user", Content: strings.Repeat("training history ", 1000)}}, MaxOutputTokens: 1024}
	var b contextBudget
	conservative := b.estimate(req)
	b.observe(req, &llm.Usage{InputTokens: 2500})
	next := req
	next.Messages = append(append([]llm.ModelMessage{}, req.Messages...), llm.ModelMessage{Role: "assistant", Content: "job shell-123 is running"})
	if got := b.estimate(next); got >= conservative || got < 2500 {
		t.Fatalf("provider measurement ignored: %d vs %d", got, conservative)
	}
	next.Messages[0].Content = "changed projection"
	if b.estimate(next) >= 2500 {
		t.Fatal("replaced history reused stale usage")
	}
	b.observe(req, nil)
	if b.estimate(req) != conservative {
		t.Fatal("missing usage treated as zero")
	}
}

func TestRestoredContextUsagePreventsUnnecessaryCompaction(t *testing.T) {
	dir := t.TempDir()
	host, err := tools.New(dir, tools.Permissions{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 65536, MaxTools: 128}
	messages := []llm.ModelMessage{{Role: "user", Content: strings.Repeat("historical information ", 1500)}}
	req := llm.Request{Messages: messages, Tools: host.Definitions(), MaxOutputTokens: 1024}
	checkpoint := agentstate.Checkpoint{InputTaskID: "prior", Messages: messages, ContextUsage: agentstate.MeasureContext(req, &llm.Usage{InputTokens: 4000}, "fixture\x00deployment", caps)}
	raw, _ := json.Marshal(checkpoint)
	var restored agentstate.Checkpoint
	_ = json.Unmarshal(raw, &restored)
	store := &memoryStore{session: agentstate.Session{ID: "session", LeaseToken: "lease", Checkpoint: restored}}
	steps := 0
	model := modelFunc(func(_ context.Context, input llm.Request, _ agentstate.Session, _ func(llm.Event) error) (*llm.Response, error) {
		steps++
		if input.Messages[len(input.Messages)-1].Content != "continue" {
			return nil, errors.New("lost current input")
		}
		return &llm.Response{Message: llm.ModelMessage{Role: "assistant", Content: "investigation completed"}, Usage: &llm.Usage{InputTokens: 4100}}, nil
	})
	b := New(model, store, host, Config{TaskID: "current", Model: "fixture", ContextKey: "deployment", Capabilities: caps})
	session, err := b.Execute(context.Background(), "continue", agent.ExecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" || steps != 1 {
		t.Fatalf("restored measurement did not prevent unnecessary compaction: status=%s error=%s steps=%d", result.Status, result.Error, steps)
	}
}
