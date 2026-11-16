package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type admissionFunc func(context.Context, Call) (func(context.Context, CallResult) error, error)

func (f admissionFunc) Acquire(ctx context.Context, call Call) (func(context.Context, CallResult) error, error) {
	return f(ctx, call)
}

func TestQuotaWaitResumesSameStepWithCommittedToolResult(t *testing.T) {
	attempts, upstreamCalls, displays, finishes := 0, 0, 0, 0
	var first Call
	admission := admissionFunc(func(ctx context.Context, call Call) (func(context.Context, CallResult) error, error) {
		attempts++
		if attempts == 1 {
			first = call
			return nil, &QuotaError{Reason: "minute_budget", RetryAfter: time.Millisecond}
		}
		if call != first {
			t.Error("waiting changed request attribution or reservation")
		}
		return func(context.Context, CallResult) error { finishes++; return nil }, nil
	})
	srv := stubUpstream(t, func(w http.ResponseWriter, body map[string]any) {
		upstreamCalls++
		messages := body["messages"].([]any)
		last := messages[len(messages)-1].(map[string]any)
		if last["tool_call_id"] != "committed-write" || last["content"] != "already completed exactly once" {
			t.Error("committed result lost during wait")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeChunk(w, map[string]any{"content": "continued"}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	request := fixtureRequest()
	request.Messages = append(request.Messages, ModelMessage{Role: "assistant", ToolCalls: []ToolCall{{ID: "committed-write", Name: "read_file", Arguments: []byte(`{}`)}}}, ModelMessage{Role: "tool", ToolCallID: "committed-write", Content: "already completed exactly once"})
	client := New(Config{BaseURL: srv.URL, DefaultModel: "fixture", Capabilities: fixtureCapabilities(), Admission: admission, MaxRetries: retries(0)})
	result, err := client.Complete(context.Background(), request, func(event Event) error {
		if strings.Contains(event.Text, "Waiting") {
			displays++
		}
		return nil
	})
	if err != nil || result == nil || result.Message.Content != "continued" || attempts != 2 || upstreamCalls != 1 || finishes != 1 || displays != 1 {
		t.Fatalf("wait did not resume one step: result=%v error=%v admissions=%d HTTP=%d finishes=%d displays=%d", result, err, attempts, upstreamCalls, finishes, displays)
	}
}

func TestQuotaWaitIsCancellableAndOversizedRequestsNeverWait(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprint(permanent), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			attempts, displays := 0, 0
			ctx = context.WithValue(ctx, admissionEventKey{}, func(Event) error { displays++; cancel(); return nil })
			_, err := acquireWithWait(ctx, admissionFunc(func(context.Context, Call) (func(context.Context, CallResult) error, error) {
				attempts++
				delay := time.Minute
				if permanent {
					delay = 0
				}
				return nil, &QuotaError{RetryAfter: delay}
			}), Call{})
			if attempts != 1 {
				t.Fatal("unexpected admission retry")
			}
			if permanent {
				if !errors.Is(err, ErrQuotaExceeded) || displays != 0 {
					t.Fatal("oversized request entered wait")
				}
			} else if !errors.Is(err, context.Canceled) || displays != 1 {
				t.Fatalf("wait ignored cancellation: %v", err)
			}
		})
	}
}

func TestFailedTerminalRetainsUsageBudgetAndSafeReasonWithoutToolCalls(t *testing.T) {
	for _, api := range []string{"chat_completions", "responses"} {
		for _, kind := range []string{"limit", "failed", "interrupted"} {
			if api == "chat_completions" && kind == "failed" {
				continue
			}
			t.Run(api+"_"+kind, func(t *testing.T) {
				ledger := &recordedAdmission{}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if api == "responses" {
						responseEvent(w, "response.function_call_arguments.delta", map[string]any{"output_index": 0, "delta": `{"path":`})
						if kind == "interrupted" {
							return
						}
						event, status := "response.incomplete", "incomplete"
						if kind == "failed" {
							event, status = "response.failed", "failed"
						}
						responseEvent(w, event, map[string]any{"response": map[string]any{"status": status, "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "usage": map[string]any{"input_tokens": 123, "output_tokens": 100}, "error": map[string]any{"code": "server_error", "message": "private diagnostic"}}})
					} else {
						writeChunk(w, map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "partial", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":`}}}}, nil)
						if kind == "interrupted" {
							return
						}
						writeChunk(w, map[string]any{}, "length")
						fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":123,\"completion_tokens\":100}}\n\ndata: [DONE]\n\n")
					}
				}))
				defer srv.Close()
				caps := fixtureCapabilities()
				caps.API = api
				client := New(Config{BaseURL: srv.URL, DefaultModel: "fixture", Capabilities: caps, Admission: ledger, MaxRetries: retries(0)})
				result, err := client.Complete(context.Background(), fixtureRequest(), nil)
				code := "model_output_limit_exceeded"
				if kind == "failed" {
					code = "model_upstream_error"
				}
				if kind == "interrupted" {
					code = "model_stream_interrupted"
				}
				if result != nil || err == nil || FailureCode(err) != code {
					t.Fatalf("unsafe or unclassified failure: response=%v error=%v code=%s", result, err, FailureCode(err))
				}
				reason, budget, usage := FailureDetails(err)
				if budget != 100 || reason == "unknown" || strings.Contains(err.Error(), "private") {
					t.Fatalf("lost or unsafe diagnostics: reason=%s budget=%d error=%v", reason, budget, err)
				}
				if kind != "interrupted" {
					if usage == nil || usage.InputTokens != 123 || usage.OutputTokens != 100 || len(ledger.results) != 1 || ledger.results[0].Usage == nil || ledger.results[0].Usage.OutputTokens != 100 {
						t.Fatalf("billed usage lost on failure: details=%+v ledger=%+v", usage, ledger.results)
					}
					if ledger.results[0].Outcome != "failed" {
						t.Fatal("failed response billed as successful response")
					}
				} else if usage != nil || len(ledger.results) != 1 || ledger.results[0].Outcome != "failed" {
					t.Fatal("interrupted stream fabricated usage or a successful outcome")
				}
			})
		}
	}
}

func TestQuotaWaitHasBoundedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		attempts := 0
		_, err := acquireWithWait(context.Background(), admissionFunc(func(context.Context, Call) (func(context.Context, CallResult) error, error) {
			attempts++
			return nil, &QuotaError{RetryAfter: time.Minute}
		}), Call{})
		if !errors.Is(err, ErrQuotaExceeded) || time.Since(start) != 2*time.Minute || attempts != 3 {
			t.Fatalf("wait not bounded: elapsed=%s attempts=%d error=%v", time.Since(start), attempts, err)
		}
	})
}

func TestTerminationDiagnosticsRejectArbitraryProviderReason(t *testing.T) {
	failure := stepFailure(ErrIncompleteResponse, "private-url-or-provider-text", 100, nil)
	reason, limit, _ := FailureDetails(failure)
	if reason != "unknown" || limit != 100 || strings.Contains(failure.Error(), "private") {
		t.Fatal("unsafe diagnostic escaped allowlist")
	}
}

func TestSDKRetryPolicyCannotRestartAdmissionWaitOrOversizedRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, delay := range []time.Duration{0, time.Minute} {
			attempts := 0
			client := New(Config{BaseURL: "http://127.0.0.1:1", DefaultModel: "fixture", Capabilities: fixtureCapabilities(), Admission: admissionFunc(func(context.Context, Call) (func(context.Context, CallResult) error, error) {
				attempts++
				return nil, &QuotaError{RetryAfter: delay}
			})})
			started := time.Now()
			_, err := client.Complete(context.Background(), fixtureRequest(), nil)
			expectedAttempts, expectedDuration := 1, time.Duration(0)
			if delay > 0 {
				expectedAttempts, expectedDuration = 3, 2*time.Minute
			}
			if !errors.Is(err, ErrQuotaExceeded) || attempts != expectedAttempts || time.Since(started) != expectedDuration {
				t.Fatalf("SDK restarted local admission policy: attempts=%d duration=%s error=%v", attempts, time.Since(started), err)
			}
		}
	})
}

func TestTruncatedResponseWithMissingUsageKeepsUsageUnknown(t *testing.T) {
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			ledger := &recordedAdmission{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if api == "responses" {
					responseEvent(w, "response.incomplete", map[string]any{"response": map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"}, "usage": map[string]any{}}})
				} else {
					writeChunk(w, map[string]any{}, "length")
					fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{}}\n\ndata: [DONE]\n\n")
				}
			}))
			defer srv.Close()
			caps := fixtureCapabilities()
			caps.API = api
			client := New(Config{BaseURL: srv.URL, DefaultModel: "fixture", Capabilities: caps, Admission: ledger, MaxRetries: retries(0)})
			response, err := client.Complete(context.Background(), fixtureRequest(), nil)
			_, _, usage := FailureDetails(err)
			if response != nil || FailureCode(err) != "model_output_limit_exceeded" || usage != nil || len(ledger.results) != 1 || ledger.results[0].Usage != nil || ledger.results[0].Outcome != "failed" {
				t.Fatalf("unknown usage became zero: response=%v error=%v usage=%+v ledger=%+v", response, err, usage, ledger.results)
			}
		})
	}
}
