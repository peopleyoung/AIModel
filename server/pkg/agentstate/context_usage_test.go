package agentstate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestContextUsageSurvivesRestoreAndInvalidatesChangedRequest(t *testing.T) {
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 512000, MaxOutputTokens: 256000, MaxToolArgumentBytes: 65536, MaxTools: 128}
	request := llm.Request{Messages: contextFixture().Messages, MaxOutputTokens: caps.MaxOutputTokens, Tools: []llm.Tool{{Name: "read_file", Parameters: json.RawMessage(`{"type":"object", "properties":{}}`)}}}
	request.Messages[3].Content = strings.Repeat("historical data ", 2000)
	cp := Checkpoint{Messages: request.Messages, ContextUsage: MeasureContext(request, &llm.Usage{InputTokens: 4000}, "deployment-a", caps)}
	raw, _ := json.Marshal(cp)
	var restored Checkpoint
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	request.Messages = append(append([]llm.ModelMessage(nil), restored.Messages...), llm.ModelMessage{Role: "assistant", Content: "read complete"}, llm.ModelMessage{Role: "user", Content: "continue"})
	// jsonb may reorder and reformat tool arguments without changing identity.
	request.Messages[2].ToolCalls = []llm.ToolCall{{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"unused":1, "path":"a"}`)}}
	request.Tools[0].Parameters = json.RawMessage(`{"properties":{},"type":"object"}`)
	if estimate, ok := restored.ContextUsage.Estimate(request, "deployment-a", caps); !ok || estimate < 4000 || estimate > 5000 {
		t.Fatalf("restored measurement unusable: estimate=%d ok=%v", estimate, ok)
	}
	for _, change := range []string{"model", "capabilities", "tools", "prefix", "output", "media"} {
		t.Run(change, func(t *testing.T) {
			var next llm.Request
			data, _ := json.Marshal(request)
			_ = json.Unmarshal(data, &next)
			target, limits := "deployment-a", caps
			switch change {
			case "model":
				target = "deployment-b"
			case "capabilities":
				limits.ContextTokens++
			case "tools":
				next.Tools[0].Name = "changed"
			case "prefix":
				next.Messages[0].Content += " changed"
			case "output":
				next.MaxOutputTokens--
			case "media":
				next.Messages[len(next.Messages)-1].Attachments = []llm.AttachmentRef{{ID: "image"}}
			}
			if _, ok := restored.ContextUsage.Estimate(next, target, limits); ok {
				t.Fatal("changed request reused stale provider measurement")
			}
		})
	}
	if cp.WithSummary(4, "observations").ContextUsage != nil || MeasureContext(request, nil, "deployment-a", caps) != nil {
		t.Fatal("compacted history or absent usage retained a stale measurement")
	}
}
