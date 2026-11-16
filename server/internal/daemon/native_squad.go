package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/pkg/llm"
)

// A confirmed no_action evaluation is the protocol's silent terminal result.
// Requiring another model message contradicts the instruction to remain silent.
func (h *nativeToolHost) CanFinishSilently(messages []llm.ModelMessage) bool {
	if !h.task.IsLeaderTask || h.task.IssueID == "" || h.task.SquadID == "" || len(messages) < 2 {
		return false
	}
	callMessage, result := messages[len(messages)-2], messages[len(messages)-1]
	if callMessage.Role != "assistant" || len(callMessage.ToolCalls) != 1 || result.Role != "tool" {
		return false
	}
	call := callMessage.ToolCalls[0]
	if call.Name != "multica_record_squad_evaluation" || result.ToolCallID != call.ID {
		return false
	}
	var args struct {
		Outcome string `json:"outcome"`
	}
	var receipt struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	return json.Unmarshal(call.Arguments, &args) == nil && args.Outcome == "no_action" && json.Unmarshal([]byte(result.Content), &receipt) == nil && receipt.ID != "" && receipt.Action == "squad_leader_evaluated"
}

// The server still checks current leadership and task provenance. The model
// cannot select another task, issue, squad or actor for its evaluation.
func (h *nativeToolHost) squadEvaluation(ctx context.Context, call llm.ToolCall) (string, error) {
	if !h.task.IsLeaderTask || !nativeResourceID(h.task.IssueID) || !nativeResourceID(h.task.SquadID) {
		return "", errors.New("squad evaluation requires an issue-bound leader run")
	}
	var args struct {
		Outcome string `json:"outcome"`
		Reason  string `json:"reason"`
	}
	if err := decodeNativeToolArguments(call.Arguments, &args); err != nil {
		return "", err
	}
	if args.Outcome != "action" && args.Outcome != "no_action" && args.Outcome != "failed" || strings.TrimSpace(args.Reason) == "" || len(args.Reason) > 2000 {
		return "", errors.New("evaluation requires action, no_action or failed and a reason up to 2000 bytes")
	}
	return h.request(ctx, http.MethodPost, "/api/issues/"+url.PathEscape(h.task.IssueID)+"/squad-evaluated", args)
}
