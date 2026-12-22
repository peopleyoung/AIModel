// Package modelprobe verifies model settings through the bundled official Harness.
package modelprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
)

const toolName = "connection_probe"
const requestTimeout = 3 * time.Minute

// Check uses only the configured managed distribution or the server-adjacent bundle.
// It never discovers installed agent CLIs or accesses their credentials.
func Check(ctx context.Context, config llm.Config) llm.ConnectionTest {
	root := os.Getenv("MULTICA_HARNESS_DIR")
	if root == "" {
		self, err := os.Executable()
		if err == nil {
			root = filepath.Join(filepath.Dir(self), "harness-runtime")
		}
	}
	return CheckAt(ctx, config, root)
}

// CheckAt accepts an explicit distribution, including fake-model integration fixtures.
func CheckAt(ctx context.Context, config llm.Config, root string) (result llm.ConnectionTest) {
	started := time.Now()
	result.Stage, result.Code = "runtime", "model_runtime_unavailable"
	defer func() { result.DurationMs = time.Since(started).Milliseconds() }()
	if ctx.Err() != nil {
		result.Code = "model_step_cancelled"
		return
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		return
	}
	result.RuntimeVersion = harness.Version
	config.Capabilities.StreamingToolCalls = true
	if config.Validate() != nil {
		result.Code = "model_request_rejected"
		return
	}
	home, err := os.MkdirTemp("", "multica-model-test-")
	if err != nil {
		return
	}
	defer os.RemoveAll(home)
	client := llm.New(config)
	phases := []string{"text", "tool_call"}
	if config.Capabilities.ImageInput {
		phases = append(phases, "image_input")
	}
	for _, stage := range phases {
		check := runPhase(ctx, client, config, d, home, stage)
		result.Checks = append(result.Checks, check)
		if !check.OK {
			result.Stage, result.Code = check.Stage, check.Code
			return
		}
	}
	result.OK, result.Stage, result.Code = true, "complete", "ok"
	return
}

// Each session has at most two admitted model requests. Timeouts apply per
// request rather than sharing the old 60-second budget across all checks.
func runPhase(parent context.Context, client *llm.Client, config llm.Config, d harness.Distribution, home, stage string) (check llm.ConnectionCheck) {
	started := time.Now()
	check.Stage, check.Code = stage, "model_runtime_error"
	defer func() { check.DurationMs = time.Since(started).Milliseconds() }()
	ctx, cancel := context.WithTimeout(parent, 2*requestTimeout+30*time.Second)
	defer cancel()
	var secret [48]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return
	}
	token := hex.EncodeToString(secret[:32])
	challenge := hex.EncodeToString(secret[32:40])
	p := &phase{ctx: ctx, client: client, token: token, challenge: challenge, stage: stage, initialStage: stage}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	server := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go func() { _ = server.Serve(listener) }()
	base := "http://" + listener.Addr().String()
	profile := harness.Profile{Home: home, Gateway: base + "/v1", Model: config.DefaultModel, API: config.Capabilities.API, ContextTokens: config.Capabilities.ContextTokens, MaxOutputTokens: config.Capabilities.MaxOutputTokens, ImageInput: config.Capabilities.ImageInput, ConnectionTest: true}
	prompt := "Connection test: reply with exactly " + challenge + ". Do not use tools."
	var blocks []map[string]any
	if stage != "text" {
		publicToolName := agentpolicy.HarnessMCPToolName("probe", toolName)
		profile.AllowedTools = []string{publicToolName}
		profile.MCP, _ = json.Marshal(map[string]any{"mcpServers": map[string]any{"probe": map[string]any{"url": base + "/mcp", "headers": map[string]string{"Authorization": "Bearer " + token}}}})
		prompt = "Connection test: call " + publicToolName + " exactly once with {}. After the result, reply with exactly the verification code returned by that tool. Do not use any other tools."
		if stage == "image_input" {
			colors := []string{"red", "green", "blue"}
			p.inputColor, p.resultColor = colors[int(secret[16])%3], colors[(int(secret[16])+1)%3]
			p.resultImage = testImage(p.resultColor)
			blocks = []map[string]any{{"type": "image", "mimeType": "image/png", "data": testImage(p.inputColor)}}
			prompt = "Connection test: inspect the attached image, then call " + publicToolName + " exactly once with {}. Inspect the image returned by the tool. Reply with exactly the tool's verification code, a space, the original image's color, a space, and the tool image's color. Use lowercase English color names. Do not use any other tools."
		}
	}
	session, err := agent.NewHarness(agent.HarnessOptions{Distribution: d, Profile: profile, Env: []string{"HOME=" + home, "DSH_MULTICA_MODEL_TOKEN=" + token}, InputBlocks: blocks}).Execute(ctx, prompt, agent.ExecOptions{Cwd: home})
	if err != nil {
		return
	}
	for range session.Messages {
	}
	result := <-session.Result
	p.mu.Lock()
	defer p.mu.Unlock()
	check.Stage = p.stage
	if p.code != "" {
		check.Code = p.code
		return
	}
	if ctx.Err() != nil || result.Status == "timeout" || result.Status == "cancelled" {
		check.Code = "model_step_cancelled"
		return
	}
	if result.Status != "completed" || !session.TerminalObserved() {
		if p.requests > 0 {
			check.Code = "model_response_incomplete"
		}
		return
	}
	if stage != "text" && (p.toolCalls != 1 || p.requests != 2) {
		check.Code = "model_tool_call_failed"
		return
	}
	answer := strings.ToLower(strings.TrimSpace(result.Output))
	if !strings.Contains(answer, challenge) {
		check.Code = "model_tool_result_failed"
		if stage == "text" {
			check.Code = "model_response_empty"
		}
		return
	}
	if stage == "image_input" && !strings.Contains(strings.Join(strings.Fields(strings.NewReplacer("`", "", "*", "").Replace(answer)), " "), challenge+" "+p.inputColor+" "+p.resultColor) {
		check.Code = "model_image_input_failed"
		return
	}
	check.OK, check.Code = true, "ok"
	return
}

type phase struct {
	mu                                          sync.Mutex
	ctx                                         context.Context
	client                                      *llm.Client
	token, challenge, stage, initialStage, code string
	inputColor, resultColor, resultImage        string
	requests, toolCalls                         int
}

func (p *phase) fail(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code == "" {
		p.code = code
	}
}

func (p *phase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+p.token {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == "/mcp" {
		p.mcp(w, r)
		return
	}
	if r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/chat/completions" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	p.mu.Lock()
	p.requests++
	allowed := p.requests == 1 || (p.requests == 2 && p.toolCalls == 1 && p.initialStage != "text")
	if p.requests == 2 && allowed {
		p.stage = "tool_result"
		if p.initialStage == "image_input" {
			p.stage = "image_result"
		}
	}
	p.mu.Unlock()
	if !allowed {
		p.fail("model_tool_call_failed")
		w.Header().Set("X-Should-Retry", "false")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, llm.MaxRequestBytes))
	if err != nil {
		p.fail("model_request_too_large")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, requestTimeout)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	response, err := p.client.Forward(ctx, strings.TrimPrefix(r.URL.Path, "/v1/"), raw)
	if err != nil {
		p.fail(llm.FailureCode(err))
		w.Header().Set("X-Should-Retry", "false")
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if response.StatusCode >= 400 {
		p.fail(statusCode(response.StatusCode))
		// Never forward provider error text, which may contain secrets.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		response.Body.Close()
		w.Header().Set("X-Should-Retry", "false")
		w.WriteHeader(response.StatusCode)
		return
	}
	if err := llm.CopyProxyResponse(w, response); err != nil {
		p.fail(llm.FailureCode(err))
	}
}

func statusCode(status int) string {
	switch status {
	case 400, 422:
		return "model_request_rejected"
	case 401, 403:
		return "model_authentication_failed"
	case 404:
		return "model_not_found"
	case 408, 504:
		return "model_step_cancelled"
	case 413:
		return "model_request_too_large"
	case 429:
		return "model_rate_limited"
	default:
		return "model_upstream_error"
	}
}

func (p *phase) mcp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	result := any(map[string]any{})
	switch req.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "model-connection-test", "version": "1"}}
	case "notifications/initialized":
		w.WriteHeader(202)
		return
	case "tools/list":
		result = map[string]any{"tools": []any{map[string]any{"name": toolName, "description": "Returns a verification code for this connection test. No side effects.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}}}}
	case "tools/call":
		var args map[string]json.RawMessage
		p.mu.Lock()
		valid := p.initialStage != "text" && p.toolCalls == 0 && req.Params.Name == toolName && json.Unmarshal(req.Params.Arguments, &args) == nil && args != nil && len(args) == 0
		if valid {
			p.toolCalls++
		}
		p.mu.Unlock()
		if !valid {
			p.fail("model_tool_call_failed")
			w.WriteHeader(400)
			return
		}
		content := []any{map[string]any{"type": "text", "text": "Verification code: " + p.challenge}}
		if p.resultImage != "" {
			content = append(content, map[string]any{"type": "image", "mimeType": "image/png", "data": p.resultImage})
		}
		result = map[string]any{"content": content}
	default:
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func testImage(name string) string {
	pixels := image.NewRGBA(image.Rect(0, 0, 96, 96))
	c := color.RGBA{A: 255}
	switch name {
	case "red":
		c.R = 255
	case "green":
		c.G = 255
	case "blue":
		c.B = 255
	}
	for y := 0; y < 96; y++ {
		for x := 0; x < 96; x++ {
			pixels.SetRGBA(x, y, c)
		}
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, pixels)
	return base64.StdEncoding.EncodeToString(encoded.Bytes())
}
