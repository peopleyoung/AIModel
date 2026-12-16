package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestHarnessDistributionRestrictedMCP(t *testing.T) {
	const submitToolName = "pa_submit_draft"
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	var submits, steps atomic.Int32
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		result := any(map[string]any{})
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "test", "version": "1"}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": submitToolName, "description": "Submit annotation draft results.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"status": map[string]any{"type": "string"}, "boxes": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}}}}}}
		case "tools/call":
			var call struct {
				Name string `json:"name"`
			}
			json.Unmarshal(req.Params, &call)
			if call.Name != submitToolName {
				t.Error("wrong MCP tool")
			}
			submits.Add(1)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "committed"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer mcp.Close()
	name := "mcp__multica__" + submitToolName
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if len(body.Tools) != 1 || body.Tools[0].Function.Name != name {
			t.Errorf("restricted profile tools: %+v", body.Tools)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if steps.Add(1) == 1 {
			messages, _ := json.Marshal(body.Messages)
			if !strings.Contains(string(messages), "data:image/png;base64,") {
				t.Error("original pixels missing from model input")
			}
			raw, _ := json.Marshal(map[string]any{"id": "test", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "submit-1", "type": "function", "function": map[string]any{"name": name, "arguments": `{"status":"no_detection","boxes":[]}`}}}}}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
			fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		} else {
			fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer model.Close()
	config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"multica": map[string]any{"url": mcp.URL}}})
	pixels := image.NewRGBA(image.Rect(0, 0, 1, 1))
	pixels.Set(0, 0, color.RGBA{R: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, pixels); err != nil {
		t.Fatal(err)
	}
	options := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: t.TempDir(), Gateway: model.URL, Model: "fake-model", ContextTokens: 32768, MaxOutputTokens: 1024, ImageInput: true, Preannotation: true, AllowedTools: []string{name}, MCP: config}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake"}, InputBlocks: []map[string]any{{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(encoded.Bytes())}}}
	session, err := NewHarness(options).Execute(context.Background(), "Inspect this image.", ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || submits.Load() != 1 || steps.Load() != 2 {
		t.Fatalf("%+v submits=%d steps=%d", result, submits.Load(), steps.Load())
	}
}
