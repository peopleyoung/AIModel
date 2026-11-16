package agentstate

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/multica-ai/multica/server/pkg/llm"
)

// projectRepeatedReads keeps the latest identical large read verbatim. Durable
// history and tool-group boundaries are unchanged, including every write result.
func projectRepeatedReads(messages []llm.ModelMessage) []llm.ModelMessage {
	result := append([]llm.ModelMessage(nil), messages...)
	calls := map[string]llm.ToolCall{}
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			calls[call.ID] = call
		}
	}
	latest := map[string]string{}
	inventories := map[string]string{}
	for i := len(result) - 1; i >= 0; i-- {
		message := &result[i]
		call, ok := calls[message.ToolCallID]
		if message.Role != "tool" || len(message.Content) < 4<<10 || !ok || (call.Name != "multica_get_issue" && call.Name != "multica_list_comments") {
			continue
		}
		var args any
		decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
		decoder.UseNumber()
		if decoder.Decode(&args) != nil {
			continue
		}
		canonical, _ := json.Marshal(args)
		digest := prefixDigest([]llm.ModelMessage{{Role: "tool", Content: call.Name + "\n" + string(canonical) + "\n" + message.Content}})
		if id, duplicate := latest[digest]; duplicate {
			message.Content = fmt.Sprintf("[Identical read result omitted from model context; full result retained in later tool result %s. SHA-256: %s. Original retained in durable history.]", id, digest)
		} else {
			latest[digest] = message.ToolCallID
		}
		// Inventory identity is independent of the surrounding issue revision.
		// Keep every issue field; only replace an exactly repeated attachment
		// array with an explicit reference to the later, fully retained array.
		if call.Name == "multica_get_issue" {
			var issue map[string]json.RawMessage
			if json.Unmarshal([]byte(message.Content), &issue) != nil || len(issue["attachments"]) < 4<<10 || issue["_context_projection"] != nil {
				continue
			}
			var attachments []json.RawMessage
			if json.Unmarshal(issue["attachments"], &attachments) != nil || len(attachments) == 0 {
				continue
			}
			var inventory any
			decoder := json.NewDecoder(bytes.NewReader(issue["attachments"]))
			decoder.UseNumber()
			if decoder.Decode(&inventory) != nil {
				continue
			}
			encoded, _ := json.Marshal(inventory)
			key := prefixDigest([]llm.ModelMessage{{Role: "tool", Content: string(canonical) + "\n" + string(encoded)}})
			if id, duplicate := inventories[key]; duplicate {
				issue["attachments"] = json.RawMessage(`[]`)
				issue["_context_projection"], _ = json.Marshal(map[string]any{
					"omitted_attachment_count": len(attachments), "identical_inventory_tool_result_id": id, "inventory_sha256": key,
					"note": "Only the repeated attachment array is omitted. Issue revision and other fields remain verbatim. The full inventory is in the later tool result and durable history; re-read the issue to obtain current attachments.",
				})
				encoded, _ := json.Marshal(issue)
				message.Content = string(encoded)
			} else {
				inventories[key] = message.ToolCallID
			}
		}
	}
	return result
}
