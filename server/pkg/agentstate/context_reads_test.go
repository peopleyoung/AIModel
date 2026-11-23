package agentstate

import (
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/llm"
	"strings"
	"testing"
)

func TestRepeatedReadProjectionKeepsLatestStateWritesAndAudit(t *testing.T) {
	cp := Checkpoint{Messages: []llm.ModelMessage{{Role: "user", Content: "inspect"}}}
	content := strings.Repeat("attachment inventory ", 300)
	for i, name := range []string{"multica_get_issue", "multica_get_issue", "multica_create_comment", "multica_get_issue"} {
		id := fmt.Sprint(i)
		result := content
		if i == 3 {
			result += " changed revision"
		}
		cp.Messages = append(cp.Messages, llm.ModelMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: id, Name: name, Arguments: json.RawMessage(`{"issue_id":"YANG-13"}`)}}}, llm.ModelMessage{Role: "tool", ToolCallID: id, Content: result})
	}
	original, _ := json.Marshal(cp)
	projected := cp.ModelMessages()
	if len(projected[2].Content) > 500 || !strings.Contains(projected[2].Content, "later tool result 1") {
		t.Fatal("old identical inventory retained")
	}
	if projected[4].Content != content || projected[6].Content != content || !strings.Contains(projected[8].Content, "changed revision") {
		t.Fatal("latest read, write receipt or changed state removed")
	}
	if err := llm.ValidateHistory(projected, 65536, false); err != nil {
		t.Fatal(err)
	}
	projectedAgain := (Checkpoint{Messages: projected}).ModelMessages()
	firstProjection, _ := json.Marshal(projected)
	secondProjection, _ := json.Marshal(projectedAgain)
	if string(firstProjection) != string(secondProjection) {
		t.Fatal("repeated-read projection is not idempotent")
	}
	after, _ := json.Marshal(cp)
	if string(original) != string(after) || !cp.MatchesMessages(projected) || !cp.MatchesMessages(cp.Messages) {
		t.Fatal("projection mutated durable history or failed authorization")
	}
	if cp.MatchesMessages(append([]llm.ModelMessage{{Role: "user", Content: "tampered"}}, projected[1:]...)) {
		t.Fatal("projection weakened history validation")
	}
}

func TestIssueInventoryProjectionPreservesRevisionAndChangedAttachments(t *testing.T) {
	var attachments []map[string]any
	for i := 0; i < 85; i++ {
		attachments = append(attachments, map[string]any{"id": fmt.Sprint(i), "filename": strings.Repeat("attachment", 12), "size_bytes": 9007199254740993})
	}
	cp := Checkpoint{Messages: []llm.ModelMessage{{Role: "user", Content: "inspect"}}}
	for i := 0; i < 3; i++ {
		if i == 2 {
			attachments[0]["filename"] = "changed attachment"
		}
		content, _ := json.Marshal(map[string]any{"id": "issue-id", "revision": i + 1, "status": "blocked", "updated_at": fmt.Sprint(i), "attachments": attachments})
		id := fmt.Sprint(i)
		cp.Messages = append(cp.Messages, llm.ModelMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: id, Name: "multica_get_issue", Arguments: json.RawMessage(`{"issue_id":"YANG-13"}`)}}}, llm.ModelMessage{Role: "tool", ToolCallID: id, Content: string(content)})
	}
	original, _ := json.Marshal(cp)
	projection := cp.ModelMessages()
	var old map[string]json.RawMessage
	if err := json.Unmarshal([]byte(projection[2].Content), &old); err != nil {
		t.Fatal(err)
	}
	if string(old["revision"]) != "1" || string(old["status"]) != `"blocked"` || string(old["updated_at"]) != `"0"` || string(old["attachments"]) != `[]` || !strings.Contains(string(old["_context_projection"]), "identical_inventory_tool_result_id") {
		t.Fatal("inventory pruning lost issue state or failed to explain the omitted array")
	}
	if projection[4].Content != cp.Messages[4].Content || projection[6].Content != cp.Messages[6].Content {
		t.Fatal("latest identical inventory or changed attachments were removed")
	}
	if err := llm.ValidateHistory(projection, 65536, false); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(cp)
	if string(after) != string(original) || !cp.MatchesMessages(projection) {
		t.Fatal("inventory projection changed durable history or authorization")
	}
}
