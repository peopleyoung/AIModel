package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

func TestOversizedAdmissionStopsSDKRetries(t *testing.T) {
	upstream := &countingHTTPClient{}
	ledger := &recordedAdmission{}
	client := New(Config{BaseURL: "http://model.invalid", DefaultModel: "fixture", Admission: ledger, HTTPClient: upstream})
	attempts := 0
	_, err := client.sdk.Chat.Completions.New(context.Background(), openai.ChatCompletionNewParams{
		Model: "fixture", MaxTokens: openai.Int(128),
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage(strings.Repeat("A", MaxRequestBytes))},
	}, option.WithMiddleware(func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		attempts++
		return next(r)
	}))
	if !errors.Is(err, ErrRequestTooLarge) || attempts != 1 || upstream.requests.Load() != 0 || len(ledger.calls) != 0 {
		t.Fatalf("deterministic size rejection retried or reached admission/upstream: attempts=%d upstream=%d reservations=%d error=%v", attempts, upstream.requests.Load(), len(ledger.calls), err)
	}
}

type recordedAdmission struct {
	mu         sync.Mutex
	calls      []Call
	results    []CallResult
	deny       bool
	tokenLimit int64
}

func (a *recordedAdmission) Acquire(_ context.Context, call Call) (func(context.Context, CallResult) error, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.deny || a.tokenLimit > 0 && call.ReservedTokens > a.tokenLimit {
		return nil, ErrQuotaExceeded
	}
	a.calls = append(a.calls, call)
	return func(_ context.Context, result CallResult) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.results = append(a.results, result)
		return nil
	}, nil
}

func TestVisionAdmissionDoesNotReserveBase64BytesOrTheFullContextWindow(t *testing.T) {
	for _, api := range []string{"chat_completions", "responses"} {
		for _, count := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s_%d_images", api, count), func(t *testing.T) {
				ledger := &recordedAdmission{tokenLimit: 1_000_000}
				requests := 0
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests++
					w.Header().Set("Content-Type", "text/event-stream")
					if api == "responses" {
						responseEvent(w, "response.completed", map[string]any{"response": map[string]any{"id": "resp_vision", "status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "reviewed"}}}}, "usage": map[string]any{"input_tokens": 12000, "output_tokens": 20}}})
					} else {
						fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"reviewed\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":12000,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
					}
				}))
				defer provider.Close()
				caps := fixtureCapabilities()
				caps.API, caps.ContextTokens, caps.ImageInput = api, 1_024_000, true
				client := New(Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps, Admission: ledger, MaxRetries: retries(0)})
				images := make([]ImageInput, count)
				for i := range images {
					images[i] = ImageInput{ContentType: "image/jpeg", Data: make([]byte, 285042)}
				}
				_, err := client.Complete(context.Background(), Request{Messages: []ModelMessage{{Role: "user", Content: "inspect actual task image batch", Images: images}}, MaxOutputTokens: 100}, nil)
				if err != nil || requests != 1 {
					t.Fatalf("valid vision request rejected by default workspace quota: requests=%d error=%v", requests, err)
				}
				if len(ledger.results) != 1 || ledger.results[0].Usage == nil || ledger.results[0].Usage.InputTokens != 12000 {
					t.Fatal("actual provider usage was not reconciled")
				}
				if ledger.calls[0].ReservedTokens < int64(count)*8192 || ledger.calls[0].ReservedTokens >= 1_000_000 {
					t.Fatalf("unbounded or absent vision reservation: %d", ledger.calls[0].ReservedTokens)
				}
			})
		}
	}
}

func TestAdmissionAccountsForNativeAuxiliaryAndEverySDKRetry(t *testing.T) {
	for _, kind := range []string{"execution", "summary", "title", "quick_actions"} {
		t.Run(kind, func(t *testing.T) {
			admission := &recordedAdmission{}
			requests := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if requests == 1 {
					w.Header().Set("Retry-After-Ms", "1")
					w.WriteHeader(http.StatusServiceUnavailable)
					fmt.Fprint(w, `{"error":{"message":"private upstream diagnostic"}}`)
					return
				}
				if kind == "execution" || kind == "summary" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7,\"prompt_tokens_details\":{\"cached_tokens\":3}}}\n\ndata: [DONE]\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":3}}}`)
				}
			}))
			defer upstream.Close()
			retries, _ := Retries(1)
			client := New(Config{Admission: admission, BaseURL: upstream.URL, DefaultModel: "fixture", MaxRetries: retries, Capabilities: fixtureCapabilities()})
			ctx := WithCallScope(context.Background(), CallScope{WorkspaceID: "workspace", TaskID: "run", SessionID: "session", Purpose: kind})
			var err error
			if kind == "execution" || kind == "summary" {
				_, err = client.Complete(ctx, Request{Messages: []ModelMessage{{Role: "user", Content: "private prompt"}}, MaxOutputTokens: 100}, nil)
			} else if kind == "title" {
				_, err = client.GenerateText(ctx, "", "", "private prompt")
			} else {
				_, err = client.GenerateJSON(ctx, "", "JSON", "private prompt", 0, 100)
			}
			if err != nil {
				t.Fatal(err)
			}
			admission.mu.Lock()
			defer admission.mu.Unlock()
			if requests != 2 || len(admission.calls) != 2 || len(admission.results) != 2 {
				t.Fatalf("attempts=%d reservations=%d finishes=%d", requests, len(admission.calls), len(admission.results))
			}
			for i, call := range admission.calls {
				if call.Scope.Purpose != kind || call.Scope.WorkspaceID != "workspace" || call.Model != "fixture" || call.RetryAttempt != i || call.ReservedTokens < 100 {
					t.Fatalf("attempt lost accounting identity: %+v", call)
				}
			}
			if admission.results[0].Outcome != "failed" || admission.results[0].Usage != nil {
				t.Fatalf("failed attempt fabricated usage: %+v", admission.results[0])
			}
			result := admission.results[1]
			if result.Outcome != "completed" || result.Usage == nil || *result.Usage != (Usage{InputTokens: 11, OutputTokens: 7, CachedTokens: 3}) {
				t.Fatalf("reported usage lost or counted twice: %+v", result)
			}
		})
	}
}

func TestDeniedAdmissionNeverReachesUpstream(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; w.WriteHeader(http.StatusOK) }))
	defer upstream.Close()
	client := New(Config{Admission: &recordedAdmission{deny: true}, BaseURL: upstream.URL})
	_, err := client.GenerateText(context.Background(), "", "", "private prompt")
	if !errors.Is(err, ErrQuotaExceeded) || requests != 0 {
		t.Fatalf("denied model call reached upstream: calls=%d error=%v", requests, err)
	}
}

func TestAdmissionDistinguishesMissingInvalidAndZeroUsage(t *testing.T) {
	for _, tc := range []struct {
		usage string
		known bool
	}{
		{``, false}, {`,"usage":{}`, false}, {`,"usage":{"prompt_tokens":-1,"completion_tokens":3}`, false},
		{`,"usage":{"prompt_tokens":1,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":2}}`, false},
		{`,"usage":{"prompt_tokens":0,"completion_tokens":0}`, true},
	} {
		t.Run(tc.usage, func(t *testing.T) {
			a := &recordedAdmission{}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]%s}`, tc.usage)
			}))
			defer upstream.Close()
			_, err := New(Config{Admission: a, BaseURL: upstream.URL}).GenerateText(context.Background(), "", "", "input")
			if err != nil {
				t.Fatal(err)
			}
			if len(a.results) != 1 || (a.results[0].Usage != nil) != tc.known {
				t.Fatalf("missing/invalid usage treated as zero: %+v", a.results)
			}
		})
	}
}
