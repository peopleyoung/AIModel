package modelprobe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func probeConfig(url, api string) llm.Config {
	return llm.Config{BaseURL: url, APIKey: "provider-fixture-key", DefaultModel: "probe-model", Capabilities: llm.Capabilities{API: api, StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 32, ImageInput: true}}
}

func TestMissingDistributionAndCancelledProbeNeverDial(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		code string
	}{{context.Background(), "model_runtime_unavailable"}, {ctx, "model_step_cancelled"}} {
		r := CheckAt(tc.ctx, probeConfig(server.URL, "responses"), t.TempDir())
		if r.OK || r.Code != tc.code || calls.Load() != 0 {
			t.Fatalf("invalid probe dialed: %+v calls=%d", r, calls.Load())
		}
	}
}

// The explicit bundle runs against synthetic HTTP models only; no provider or
// installed CLI credentials are consulted, even when running this integration.
func TestDistributionProtocolsToolsAndImages(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("explicit managed fake-model distribution not supplied")
	}
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			var calls atomic.Int32
			var inputColor string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid model request")
					w.WriteHeader(400)
					return
				}
				raw, _ := json.Marshal(body)
				text := string(raw)
				if body["model"] != "probe-model" || body["stream"] != true || body["store"] != false || r.Header.Get("Authorization") != "Bearer provider-fixture-key" || strings.Contains(text, "provider-fixture-key") {
					t.Error("wrong protocol mapping, persistence, stream or isolated credentials")
				}
				budget := body["max_tokens"]
				if budget == nil {
					budget = body["max_completion_tokens"]
				}
				if api == "responses" {
					budget = body["max_output_tokens"]
					if r.URL.Path != "/responses" {
						t.Error("wrong Responses route")
					}
				} else if r.URL.Path != "/chat/completions" {
					t.Error("wrong Chat route")
				}
				if budget != float64(1024) {
					t.Errorf("configured output budget lost: %v", budget)
				}
				images := imageColors(t, text)
				switch n {
				case 1:
					if len(images) != 0 {
						t.Error("text check unexpectedly contains images")
					}
					match := regexp.MustCompile(`reply with exactly ([a-f0-9]{16})`).FindStringSubmatch(text)
					if len(match) != 2 {
						t.Error("text challenge missing")
						w.WriteHeader(400)
						return
					}
					writeAnswer(w, api, match[1], false)
				case 2, 4:
					tools, _ := body["tools"].([]any)
					if len(tools) != 1 || !strings.Contains(text, "mcp__probe__connection_probe") {
						t.Error("probe leaked business or filesystem tools")
					}
					if n == 4 {
						if len(images) != 1 {
							t.Error("original image missing")
						} else {
							inputColor = images[0]
						}
					}
					writeAnswer(w, api, "", true)
				case 3, 5:
					match := regexp.MustCompile(`Verification code: ([a-f0-9]{16})`).FindStringSubmatch(text)
					if len(match) != 2 {
						t.Error("real MCP result not returned to model")
						w.WriteHeader(400)
						return
					}
					answer := match[1]
					if n == 5 {
						if len(images) != 2 || images[0] != inputColor || images[0] == images[1] {
							t.Errorf("image history lost original or tool image: %v", images)
							w.WriteHeader(400)
							return
						}
						answer += " " + images[0] + " " + images[1]
					}
					writeAnswer(w, api, answer, false)
				default:
					t.Error("probe replayed model calls")
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			ledger := &probeAdmission{}
			config := probeConfig(server.URL, api)
			config.Admission = ledger
			ctx := llm.WithCallScope(context.Background(), llm.CallScope{WorkspaceID: "fixture", Purpose: "connection_test"})
			result := CheckAt(ctx, config, root)
			if !result.OK || result.Stage != "complete" || result.RuntimeVersion != harness.Version || len(result.Checks) != 3 || calls.Load() != 5 || ledger.calls.Load() != 5 || ledger.finished.Load() != 5 {
				t.Fatalf("incomplete official-runtime probe: %+v calls=%d ledger=%d/%d", result, calls.Load(), ledger.calls.Load(), ledger.finished.Load())
			}
		})
	}
}

type probeAdmission struct{ calls, finished atomic.Int32 }

func (p *probeAdmission) Acquire(_ context.Context, c llm.Call) (func(context.Context, llm.CallResult) error, error) {
	if c.Scope.Purpose != "connection_test" || c.Scope.TaskID != "" {
		return nil, fmt.Errorf("wrong scope")
	}
	p.calls.Add(1)
	return func(context.Context, llm.CallResult) error { p.finished.Add(1); return nil }, nil
}

func TestDistributionFailureAndCancellation(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("explicit managed fake-model distribution not supplied")
	}
	for _, status := range []int{400, 401, 404, 413, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("X-Should-Retry", "true")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"message":"private-provider-fixture-key"}}`)
			}))
			defer server.Close()
			result := CheckAt(context.Background(), probeConfig(server.URL, "responses"), root)
			raw, _ := json.Marshal(result)
			if result.OK || result.Stage != "text" || result.Code != statusCode(status) || calls.Load() != 1 || strings.Contains(string(raw), "private") {
				t.Fatalf("unsafe failure or retry: %+v calls=%d", result, calls.Load())
			}
		})
	}
	t.Run("cancel in flight", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			calls.Add(1)
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("upstream request was not cancelled")
			}
		}))
		defer server.Close()
		start := time.Now()
		result := CheckAt(ctx, probeConfig(server.URL, "responses"), root)
		if result.OK || result.Code != "model_step_cancelled" || calls.Load() != 1 || time.Since(start) > 15*time.Second {
			t.Fatalf("probe did not cancel promptly: %+v", result)
		}
	})
}

func TestDistributionBehaviorFailuresAndTextOnlyModel(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("explicit managed fake-model distribution not supplied")
	}
	for _, tc := range []struct {
		name, stage, code string
		failAt, calls     int
	}{
		{"images disabled", "complete", "ok", 0, 3},
		{"tool ignored", "tool_call", "model_tool_call_failed", 2, 2},
		{"continuation rejected", "tool_result", "model_request_rejected", 3, 3},
		{"result ignored", "tool_result", "model_tool_result_failed", 4, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				step := int(calls.Add(1))
				if strings.Contains(string(raw), "data:image/") {
					t.Error("disabled image capability sent image input")
				}
				switch step {
				case 1:
					m := regexp.MustCompile(`reply with exactly ([a-f0-9]{16})`).FindSubmatch(raw)
					if len(m) != 2 {
						t.Error("missing challenge")
						w.WriteHeader(400)
						return
					}
					writeAnswer(w, "responses", string(m[1]), false)
				case 2:
					writeAnswer(w, "responses", "tool ignored", tc.failAt != 2)
				case 3:
					if tc.failAt == 3 {
						w.WriteHeader(400)
						return
					}
					m := regexp.MustCompile(`Verification code: ([a-f0-9]{16})`).FindSubmatch(raw)
					if len(m) != 2 {
						t.Error("missing tool result")
						w.WriteHeader(400)
						return
					}
					answer := string(m[1])
					if tc.failAt == 4 {
						answer = "ignored result"
					}
					writeAnswer(w, "responses", answer, false)
				default:
					t.Error("unexpected replay")
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			config := probeConfig(server.URL, "responses")
			config.Capabilities.ImageInput = false
			result := CheckAt(context.Background(), config, root)
			if result.OK != (tc.failAt == 0) || result.Stage != tc.stage || result.Code != tc.code || calls.Load() != int32(tc.calls) {
				t.Fatalf("invalid behavior verdict: %+v calls=%d", result, calls.Load())
			}
		})
	}
}

func imageColors(t *testing.T, raw string) []string {
	t.Helper()
	matches := regexp.MustCompile(`data:image/png;base64,([A-Za-z0-9+/=]+)`).FindAllStringSubmatch(raw, -1)
	var colors []string
	for _, m := range matches {
		data, err := base64.StdEncoding.DecodeString(m[1])
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := im.At(0, 0).RGBA()
		name := "blue"
		if r > g && r > b {
			name = "red"
		} else if g > r && g > b {
			name = "green"
		}
		colors = append(colors, name)
	}
	return colors
}

func writeAnswer(w http.ResponseWriter, api, answer string, tool bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	if api == "chat_completions" {
		delta := map[string]any{"role": "assistant", "content": answer}
		finish := "stop"
		if tool {
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_probe", "type": "function", "function": map[string]any{"name": "mcp__probe__connection_probe", "arguments": "{}"}}}}
			finish = "tool_calls"
		}
		raw, _ := json.Marshal(map[string]any{"id": "chat_probe", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}})
		fmt.Fprintf(w, "data: %s\n\n", raw)
		fmt.Fprintf(w, "data: {\"id\":\"chat_probe\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"%s\"}]}\n\ndata: [DONE]\n\n", finish)
		return
	}
	item := map[string]any{"type": "message", "id": "msg_probe", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": answer, "annotations": []any{}}}}
	if tool {
		item = map[string]any{"type": "function_call", "id": "fc_probe", "call_id": "call_probe", "name": "mcp__probe__connection_probe", "arguments": "{}", "status": "completed"}
	}
	events := []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "resp_probe", "status": "in_progress"}},
		{"type": "response.output_item.added", "output_index": 0, "item": item},
	}
	if !tool {
		events = append(events, map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": answer})
	}
	events = append(events, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}, map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_probe", "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}})
	for _, e := range events {
		raw, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], raw)
	}
}
