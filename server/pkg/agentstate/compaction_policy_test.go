package agentstate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestCompactionPolicyDefaultsAndValidation(t *testing.T) {
	p, err := ParseCompactionPolicy("")
	if err != nil || p.MaxOutputTokens != 65536 || p.RetryMaxOutputTokens != 131072 {
		t.Fatalf("policy=%+v err=%v", p, err)
	}
	custom, err := ParseCompactionPolicy(`{"max_output_tokens":262144}`)
	if err != nil || custom.MaxOutputTokens != 262144 || custom.RetryMaxOutputTokens != 262144 {
		t.Fatalf("custom retry default=%+v err=%v", custom, err)
	}
	for _, raw := range []string{`null`, `[]`, `{"unknown":1}`, `{"max_output_tokens":0}`, `{"max_output_tokens":-1}`, `{"max_output_tokens":131072,"retry_max_output_tokens":65536}`, `{"retry_max_output_tokens":10000001}`, `{} {}`} {
		if _, err := ParseCompactionPolicy(raw); err == nil {
			t.Errorf("accepted invalid policy %s", raw)
		}
	}
}

func TestSummaryBudgetAndRecoveryFitSelectedInput(t *testing.T) {
	cp := contextFixture()
	cp.Messages[3].Content = strings.Repeat("historical observation ", 1000)
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 512000, MaxOutputTokens: 256000, MaxToolArgumentBytes: 65536, MaxTools: 128}
	request, cut, err := cp.SummaryInput(caps)
	if err != nil || request.MaxOutputTokens != 65536 {
		t.Fatalf("request budget=%d cut=%d err=%v", request.MaxOutputTokens, cut, err)
	}
	retry, ok := (CompactionPolicy{}).RetryBudget(request, caps)
	if !ok || retry.MaxOutputTokens != 131072 || !sameJSON(retry.Messages, request.Messages) {
		t.Fatal("recovery did not increase budget while retaining the selected span")
	}
	encoded, _ := json.Marshal(retry)
	if int64(len(encoded))+retry.MaxOutputTokens+1024 > caps.ContextTokens {
		t.Fatal("summary recovery exceeded context window")
	}
	caps.ContextTokens = int64(len(encoded)) + request.MaxOutputTokens + 1024
	if _, ok := (CompactionPolicy{}).RetryBudget(request, caps); ok {
		t.Fatal("recovery retried without any additional context room")
	}
	caps.ContextTokens = 512000
	caps.MaxOutputTokens = 4096
	request, _, err = cp.SummaryInput(caps)
	if err != nil || request.MaxOutputTokens != 4096 {
		t.Fatalf("model cap was not respected: budget=%d error=%v", request.MaxOutputTokens, err)
	}
	if _, ok := (CompactionPolicy{}).RetryBudget(request, caps); ok {
		t.Fatal("recovery retried the same model cap")
	}
}
