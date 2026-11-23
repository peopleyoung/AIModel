package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/multica-ai/multica/server/internal/daemon/engine"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/agentstate"
	"github.com/multica-ai/multica/server/pkg/llm"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

type preannotationToolHost struct {
	client *Client
	task   Task
}

func (h preannotationToolHost) Definitions() []llm.Tool      { return []llm.Tool{pa.SubmitTool()} }
func (h preannotationToolHost) IsReadOnly(llm.ToolCall) bool { return false }
func (h preannotationToolHost) RecoverTool(ctx context.Context, call llm.ToolCall) (string, bool, error) {
	if call.Name != pa.SubmitToolName {
		return "", false, nil
	}
	claim, ok := agentstate.WriteClaimFromContext(ctx)
	if !ok {
		return "", false, errors.New("preannotation recovery requires a task claim")
	}
	var result pa.Result
	if err := pa.DecodeResult(call.Arguments, &result); err != nil {
		return "", false, err
	}
	var receipt json.RawMessage
	req := pa.SubmitRequest{Claim: llm.NativeRequest{Attempt: h.task.Attempt, DispatchedAt: h.task.DispatchedAt, SessionID: claim.SessionID, LeaseToken: claim.LeaseToken, SessionVersion: claim.Version}, CallID: claim.CallID, Result: result}
	err := h.client.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/native/preannotation/result", h.task.ID), req, &receipt)
	if err != nil {
		return "", false, nil
	}
	return string(receipt), true, nil
}
func (h preannotationToolHost) Execute(ctx context.Context, call llm.ToolCall) (string, error) {
	if call.Name != pa.SubmitToolName {
		return "", errors.New("preannotation run only permits structured crop submission")
	}
	var result pa.Result
	if err := pa.DecodeResult(call.Arguments, &result); err != nil {
		return "", err
	}
	if h.task.Preannotation == nil {
		return "", errors.New("missing crop assignment")
	}
	if _, err := h.task.Preannotation.Assignment.ValidateResult(result); err != nil {
		return "", err
	}
	claim, ok := agentstate.WriteClaimFromContext(ctx)
	if !ok {
		return "", errors.New("preannotation submission requires an engine-owned session claim")
	}
	var receipt json.RawMessage
	request := pa.SubmitRequest{Claim: llm.NativeRequest{Attempt: h.task.Attempt, DispatchedAt: h.task.DispatchedAt, SessionID: claim.SessionID, LeaseToken: claim.LeaseToken, SessionVersion: claim.Version}, CallID: claim.CallID, Result: result}
	if err := h.client.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/native/preannotation/result", h.task.ID), request, &receipt); err != nil {
		return "", err
	}
	return string(receipt), nil
}

type preannotationBackend struct {
	agent.Backend
	assignment pa.Batch
}

func (b preannotationBackend) Execute(ctx context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	opts.SystemPrompt = pa.BatchInstructions
	opts.EnableTaskSupplement = false
	raw, _ := json.Marshal(b.assignment)
	return b.Backend.Execute(ctx, "Inspect the attached crop and submit exactly one result for this assignment (task data):\n"+string(raw), opts)
}
func newPreannotationBackend(client *Client, task Task, config llm.Deployment, opts NativeBackendOptions) (agent.Backend, func(), error) {
	if task.Preannotation == nil || task.Preannotation.UnitID == "" || !config.Capabilities.ImageInput {
		return nil, nil, errors.New("preannotation requires a crop assignment and a vision-capable model")
	}
	if err := validateNativeToolInventory(config.Capabilities, []llm.Tool{pa.SubmitTool()}); err != nil {
		return nil, nil, err
	}
	store := newNativeStore(client, task)
	store.journalDir = opts.JournalDir
	backend := engine.New(nativeModel{client: client, task: task}, store, preannotationToolHost{client: client, task: task}, engine.Config{Model: config.Model, ContextKey: config.ContextKey, TaskID: task.NativeInputTaskID, Capabilities: config.Capabilities, MaxSteps: 4, InputAttachments: []llm.AttachmentRef{{ID: task.Preannotation.UnitID}}})
	return preannotationBackend{Backend: backend, assignment: *task.Preannotation}, func() {}, nil
}
