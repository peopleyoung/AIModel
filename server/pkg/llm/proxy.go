package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Forward preserves the selected deployment's standard protocol. It performs
// one admitted HTTP attempt; provider conversion and retries belong to DSH.
func (c *Client) Forward(ctx context.Context, route string, raw []byte) (*http.Response, error) {
	caps, err := c.NativeCapabilities()
	if err != nil {
		return nil, err
	}
	wanted := "chat/completions"
	if caps.API == "responses" {
		wanted = "responses"
	}
	if route != wanted {
		return nil, errors.New("model protocol does not match the deployment")
	}
	var body map[string]json.RawMessage
	if len(raw) > MaxRequestBytes {
		return nil, ErrRequestTooLarge
	}
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return nil, errors.New("invalid model request")
	}
	var model string
	if json.Unmarshal(body["model"], &model) != nil || model != c.defaultModel {
		return nil, errors.New("model does not match the run deployment")
	}
	var output int64
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if value, ok := body[field]; ok {
			var n int64
			if json.Unmarshal(value, &n) != nil || n <= 0 || n > caps.MaxOutputTokens {
				return nil, errors.New("invalid model output budget")
			}
			output = max(output, n)
		}
	}
	if output == 0 {
		return nil, errors.New("model request requires an output budget")
	}
	// Stored provider conversations and remote tools would bypass the local
	// official history and product tool authorization.
	for _, field := range []string{"previous_response_id", "conversation"} {
		if _, ok := body[field]; ok {
			return nil, errors.New("stateful provider requests are unsupported")
		}
	}
	if value, ok := body["background"]; ok && string(value) != "false" {
		return nil, errors.New("background requests are unsupported")
	}
	// Persisted conversations are owned by the local JSONL backend.
	body["store"] = json.RawMessage("false")
	raw, err = json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxRequestBytes {
		return nil, ErrRequestTooLarge
	}
	var tools []map[string]json.RawMessage
	if value, ok := body["tools"]; ok {
		if json.Unmarshal(value, &tools) != nil || len(tools) > caps.MaxTools {
			return nil, errors.New("invalid model tool inventory")
		}
		for _, tool := range tools {
			var kind string
			if json.Unmarshal(tool["type"], &kind) != nil || kind != "function" {
				return nil, errors.New("only local function tools are supported")
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.proxyBase, "/")+"/"+route, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.proxyKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.proxyKey)
	}
	return c.proxyHTTP.Do(req)
}

// CopyProxyResponse forwards bounded chunks immediately without retaining model
// history. Closing the admitted body settles usage even after downstream loss.
func CopyProxyResponse(w http.ResponseWriter, response *http.Response) error {
	defer response.Body.Close()
	for _, key := range []string{"Content-Type", "Retry-After", "X-Should-Retry"} {
		if value := response.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	buffer := make([]byte, 32<<10)
	for {
		n, err := response.Body.Read(buffer)
		if n > 0 {
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return writeErr
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
