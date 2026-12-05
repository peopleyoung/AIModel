package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	openai "github.com/openai/openai-go/v3"
)

const embeddingResponseLimit = 4 << 20

var ErrInvalidEmbedding = errors.New("model returned invalid embeddings")

// Embed returns one vector per input in input order. A nonzero dimension pins
// the vector space established by the first batch of a run.
func (c *Client) Embed(ctx context.Context, input []string, dimension int) ([][]float64, error) {
	if !c.Enabled() {
		return nil, ErrNotConfigured
	}
	if c.configErr != nil {
		return nil, c.configErr
	}
	if len(input) == 0 || len(input) > 64 || dimension < 0 {
		return nil, errors.New("invalid embedding batch")
	}
	for _, value := range input {
		if strings.TrimSpace(value) == "" {
			return nil, errors.New("embedding input is empty")
		}
	}
	body, err := json.Marshal(map[string]any{"model": c.defaultModel, "input": input})
	if err != nil {
		return nil, err
	}
	if len(body) > MaxRequestBytes {
		return nil, ErrRequestTooLarge
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.proxyBase, "/")+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if c.proxyKey != "" {
		request.Header.Set("Authorization", "Bearer "+c.proxyKey)
	}
	response, err := c.proxyHTTP.Do(request)
	if err != nil {
		if response != nil {
			response.Body.Close()
		}
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &openai.Error{StatusCode: response.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, embeddingResponseLimit+1))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data []struct {
			Index     *int       `json:"index"`
			Embedding []*float64 `json:"embedding"`
		} `json:"data"`
	}
	if len(raw) > embeddingResponseLimit || json.Unmarshal(raw, &payload) != nil || len(payload.Data) != len(input) {
		return nil, ErrInvalidEmbedding
	}
	vectors := make([][]float64, len(input))
	for _, item := range payload.Data {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(input) || vectors[*item.Index] != nil {
			return nil, ErrInvalidEmbedding
		}
		if dimension == 0 {
			dimension = len(item.Embedding)
		}
		if dimension == 0 || len(item.Embedding) != dimension {
			return nil, ErrInvalidEmbedding
		}
		vector := make([]float64, dimension)
		for i, value := range item.Embedding {
			if value == nil || math.IsInf(*value, 0) || math.IsNaN(*value) {
				return nil, ErrInvalidEmbedding
			}
			vector[i] = *value
		}
		vectors[*item.Index] = vector
	}
	return vectors, nil
}
