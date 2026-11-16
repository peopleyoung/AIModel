package agentstate

import (
	"encoding/hex"
	"encoding/json"

	"github.com/multica-ai/multica/server/pkg/llm"
)

// ContextUsage is an advisory provider measurement, not model authorization.
// Fingerprints bind it to a text-only request prefix, model capabilities and
// tool definitions. The checkpoint carries no duplicate message content.
type ContextUsage struct {
	ModelDigest     string `json:"model_digest"`
	PrefixDigest    string `json:"prefix_digest"`
	ToolsDigest     string `json:"tools_digest"`
	MessageCount    int    `json:"message_count"`
	MessageBytes    int    `json:"message_bytes"`
	InputTokens     int64  `json:"input_tokens"`
	MaxOutputTokens int64  `json:"max_output_tokens"`
}

func (m *ContextUsage) valid(messageCount int) bool {
	if m == nil {
		return true
	}
	for _, digest := range []string{m.ModelDigest, m.PrefixDigest, m.ToolsDigest} {
		if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != 32 {
			return false
		}
	}
	return m.MessageCount > 0 && m.MessageCount <= messageCount && m.MessageBytes > 0 && m.MessageBytes <= 16<<20 && m.InputTokens > 0 && m.InputTokens <= 10_000_000 && m.MaxOutputTokens > 0 && m.MaxOutputTokens <= 10_000_000
}

func contextModelDigest(model string, caps llm.Capabilities) string {
	raw, _ := json.Marshal(caps)
	return prefixDigest([]llm.ModelMessage{{Role: "system", Content: model + "\n" + string(raw)}})
}

func contextToolsDigest(tools []llm.Tool) string {
	raw, _ := json.Marshal(tools)
	// Normalize schemas as JSON rather than as an opaque JSON string.
	return prefixDigest([]llm.ModelMessage{{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "schemas", Name: "schemas", Arguments: raw}}}})
}

func textOnlyContext(messages []llm.ModelMessage) bool {
	for _, message := range messages {
		if len(message.Attachments)+len(message.ImageRefs)+len(message.Images) > 0 {
			return false
		}
	}
	return true
}

func MeasureContext(request llm.Request, usage *llm.Usage, model string, caps llm.Capabilities) *ContextUsage {
	if usage == nil || usage.InputTokens <= 0 || usage.InputTokens > caps.ContextTokens || len(request.Messages) == 0 || !textOnlyContext(request.Messages) {
		return nil
	}
	raw, _ := normalizedJSON(request.Messages)
	return &ContextUsage{ModelDigest: contextModelDigest(model, caps), PrefixDigest: prefixDigest(request.Messages), ToolsDigest: contextToolsDigest(request.Tools), MessageCount: len(request.Messages), MessageBytes: len(raw), InputTokens: usage.InputTokens, MaxOutputTokens: request.MaxOutputTokens}
}

func (m *ContextUsage) Estimate(request llm.Request, model string, caps llm.Capabilities) (int64, bool) {
	if m == nil || m.InputTokens <= 0 || m.InputTokens > caps.ContextTokens || m.MessageCount <= 0 || m.MessageCount > len(request.Messages) || m.MessageBytes <= 0 || m.MaxOutputTokens != request.MaxOutputTokens || m.ModelDigest != contextModelDigest(model, caps) || m.ToolsDigest != contextToolsDigest(request.Tools) || !textOnlyContext(request.Messages) || m.PrefixDigest != prefixDigest(request.Messages[:m.MessageCount]) {
		return 0, false
	}
	raw, _ := normalizedJSON(request.Messages)
	return m.InputTokens + int64(max(0, len(raw)-m.MessageBytes)) + 256, true
}
