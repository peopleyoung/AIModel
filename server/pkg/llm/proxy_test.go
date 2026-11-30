package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func harnessImageRequest(api string, size int, store bool) []byte {
	prefix := `{"max_tokens":128,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,`
	suffix := `"}}]}],"model":"fixture"`
	if api == "responses" {
		prefix = `{"input":[{"type":"function_call_output","call_id":"image-tool","output":[{"type":"input_image","image_url":"data:image/jpeg;base64,`
		suffix = `"}]}],"max_output_tokens":128,"model":"fixture"`
	}
	if store {
		suffix += `,"store":false`
	}
	suffix += `,"stream":true}`
	return []byte(prefix + strings.Repeat("A", size-len(prefix)-len(suffix)) + suffix)
}

func TestHarnessProxyAdmitsLargeImageHistoryAndSettlesUsage(t *testing.T) {
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			raw := harnessImageRequest(api, 9<<20, true)
			calls := 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				received, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(received, raw) {
					t.Error("image history changed during forwarding", err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if api == "responses" {
					responseEvent(w, "response.completed", map[string]any{"response": map[string]any{"status": "completed", "usage": map[string]any{"input_tokens": 12000, "output_tokens": 20}}})
				} else {
					fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"reviewed\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":12000,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
				}
			}))
			defer provider.Close()
			ledger := &recordedAdmission{}
			caps := fixtureCapabilities()
			caps.API, caps.ContextTokens, caps.ImageInput = api, 1_024_000, true
			client := New(Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps, Admission: ledger})
			route := "chat/completions"
			if api == "responses" {
				route = "responses"
			}
			response, err := client.Forward(context.Background(), route, raw)
			if err != nil {
				t.Fatalf("valid %d-byte image history rejected: %v", len(raw), err)
			}
			if err := CopyProxyResponse(httptest.NewRecorder(), response); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || len(ledger.calls) != 1 || len(ledger.results) != 1 {
				t.Fatalf("upstream=%d reservations=%d settlements=%d", calls, len(ledger.calls), len(ledger.results))
			}
			result := ledger.results[0]
			if result.Outcome != "completed" || result.Usage == nil || *result.Usage != (Usage{InputTokens: 12000, OutputTokens: 20}) {
				t.Fatalf("actual usage not settled: %+v", result)
			}
		})
	}
}

func TestHarnessProxyRequestSizeBoundary(t *testing.T) {
	for _, admitted := range []bool{false, true} {
		for _, tc := range []struct {
			name  string
			size  int
			store bool
			ok    bool
		}{
			{"at-limit", MaxRequestBytes, true, true},
			{"above-limit", MaxRequestBytes + 1, true, false},
			{"normalization-exceeds-limit", MaxRequestBytes, false, false},
		} {
			t.Run(fmt.Sprintf("%s/admission=%t", tc.name, admitted), func(t *testing.T) {
				calls := 0
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					_, _ = io.Copy(io.Discard, r.Body)
					fmt.Fprint(w, "data: [DONE]\n\n")
				}))
				defer provider.Close()
				caps := fixtureCapabilities()
				caps.API = "responses"
				cfg := Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps}
				ledger := &recordedAdmission{}
				if admitted {
					cfg.Admission = ledger
				}
				response, err := New(cfg).Forward(context.Background(), "responses", harnessImageRequest("responses", tc.size, tc.store))
				if response != nil {
					_ = CopyProxyResponse(httptest.NewRecorder(), response)
				}
				if tc.ok {
					if err != nil || calls != 1 {
						t.Fatalf("request at limit rejected: calls=%d error=%v", calls, err)
					}
				} else if !errors.Is(err, ErrRequestTooLarge) || calls != 0 || len(ledger.calls) != 0 {
					t.Fatalf("oversized request not rejected before admission: calls=%d reservations=%d error=%v", calls, len(ledger.calls), err)
				}
			})
		}
	}
}

func TestHarnessProxyPreservesProtocolAndPinsModel(t *testing.T) {
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("bad request")
				}
				route := "/chat/completions"
				if api == "responses" {
					route = "/responses"
				}
				if r.URL.Path != route || r.Header.Get("Authorization") != "Bearer provider-only-key" || body["model"] != "pinned" || body["store"] != false {
					t.Error("wrong route, credential, model or persistence")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Write([]byte("data: test\n\n"))
			}))
			defer upstream.Close()
			caps := Capabilities{API: api, StreamingToolCalls: true, ContextTokens: 8192, MaxOutputTokens: 1024, MaxToolArgumentBytes: 1024, MaxTools: 2}
			client := New(Config{BaseURL: upstream.URL, APIKey: "provider-only-key", DefaultModel: "pinned", Capabilities: caps})
			route, budget := "chat/completions", "max_tokens"
			if api == "responses" {
				route, budget = "responses", "max_output_tokens"
			}
			body := map[string]any{"model": "pinned", budget: 1024, "stream": true, "store": true, "background": false, "tools": []any{map[string]any{"type": "function", "name": "local"}}}
			raw, _ := json.Marshal(body)
			response, err := client.Forward(context.Background(), route, raw)
			if err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			if err = CopyProxyResponse(recorder, response); err != nil || recorder.Body.String() != "data: test\n\n" {
				t.Fatal(err)
			}
			for key, value := range map[string]any{"model": "other", "background": true, "previous_response_id": "foreign", budget: 2048, "tools": []any{map[string]any{"type": "web_search"}}} {
				modified := map[string]any{}
				for k, v := range body {
					modified[k] = v
				}
				modified[key] = value
				raw, _ = json.Marshal(modified)
				if r, err := client.Forward(context.Background(), route, raw); err == nil {
					r.Body.Close()
					t.Errorf("accepted %s", key)
				}
			}
			if calls != 1 {
				t.Errorf("invalid requests reached provider: %d", calls)
			}
		})
	}
}
