// Package inference defines the pluggable model inference executor boundary
// used by model pre-annotation jobs (D5). By default, HTTPExecutor delegates
// inference to the lightweight local infer-runner sidecar (or an optional
// operator-configured external HTTP inference endpoint) without exposing any
// database credentials or workspace secrets.
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ModelRef identifies one verified model weight artifact in managed asset storage.
type ModelRef struct {
	AssetID          string   `json:"asset_id"`
	VersionID        string   `json:"version_id"`
	Framework        string   `json:"framework,omitempty"`
	Format           string   `json:"format,omitempty"`
	TaskType         string   `json:"task_type,omitempty"`
	WeightsObjectKey string   `json:"weights_object_key"`
	Classes          []string `json:"classes"`
	InputSize        int      `json:"input_size,omitempty"`
}

// ImageRef identifies one image object in managed asset storage to run inference on.
type ImageRef struct {
	ItemID    string `json:"item_id"`
	ObjectKey string `json:"object_key"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// InferOptions controls detection/segmentation post-processing thresholds.
type InferOptions struct {
	ConfidenceThreshold float64 `json:"confidence_threshold"`
	IoUThreshold        float64 `json:"iou_threshold"`
	MaxDetections       int     `json:"max_detections"`
	Device              string  `json:"device,omitempty"` // auto | cpu | cuda
}

// Prediction is one normalized geometry prediction emitted by an inference backend.
type Prediction struct {
	ClassName string      `json:"class_name"`
	ClassID   int         `json:"class_id"`
	Score     float64     `json:"score"`
	Geometry  string      `json:"geometry"`           // bbox | polygon
	BBox      []float64   `json:"bbox,omitempty"`     // [x, y, w, h] pixels
	Polygons  [][]float64 `json:"polygons,omitempty"` // flat [x0,y0,...] rings
}

// ImagePredictions groups all predictions for a single ImageRef.
type ImagePredictions struct {
	ItemID      string       `json:"item_id"`
	Predictions []Prediction `json:"predictions"`
	LatencyMS   float64      `json:"latency_ms,omitempty"`
	Error       string       `json:"error,omitempty"`
}

// BatchResult returns batch inference outputs and runtime diagnostics.
type BatchResult struct {
	Backend string             `json:"backend"`
	Device  string             `json:"device"`
	Results []ImagePredictions `json:"results"`
}

// Executor is the pluggable inference boundary (D5).
type Executor interface {
	Health(ctx context.Context) error
	InferBatch(ctx context.Context, model ModelRef, images []ImageRef, opts InferOptions) (BatchResult, error)
}

// HTTPExecutor talks to the built-in infer-runner sidecar or an external HTTP
// inference service implementing POST /v1/infer-batch and GET /healthz.
type HTTPExecutor struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

// NewHTTPExecutorFromEnv initializes the inference executor from environment:
//   - MODEL_INFERENCE_EXTERNAL_URL (optional external inference service)
//   - MODEL_INFERENCE_RUNNER_URL (default built-in sidecar: http://infer-runner:8090)
//   - MODEL_INFERENCE_API_TOKEN (optional bearer token)
func NewHTTPExecutorFromEnv() *HTTPExecutor {
	base := strings.TrimSpace(os.Getenv("MODEL_INFERENCE_EXTERNAL_URL"))
	if base == "" {
		base = strings.TrimSpace(os.Getenv("MODEL_INFERENCE_RUNNER_URL"))
	}
	if base == "" {
		return nil
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil
	}
	return &HTTPExecutor{
		BaseURL: strings.TrimRight(base, "/"),
		Token:   strings.TrimSpace(os.Getenv("MODEL_INFERENCE_API_TOKEN")),
		Client: &http.Client{
			Timeout: 5 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (e *HTTPExecutor) Health(ctx context.Context) error {
	if e == nil || e.BaseURL == "" {
		return errors.New("inference executor is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.BaseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	if e.Token != "" {
		req.Header.Set("Authorization", "Bearer "+e.Token)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return fmt.Errorf("inference service unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("inference service unhealthy (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (e *HTTPExecutor) InferBatch(ctx context.Context, model ModelRef, images []ImageRef, opts InferOptions) (BatchResult, error) {
	if e == nil || e.BaseURL == "" {
		return BatchResult{}, errors.New("inference executor is not configured (set MODEL_INFERENCE_RUNNER_URL or MODEL_INFERENCE_EXTERNAL_URL)")
	}
	if model.InputSize != 0 && (model.InputSize < 320 || model.InputSize > 1280 || model.InputSize%32 != 0) {
		return BatchResult{}, errors.New("model input_size is invalid")
	}
	// The runner currently decodes yolo_detect and yolo_seg explicitly, while
	// retaining compatibility with previously published detection aliases.
	// Unknown task metadata is passed through to the runner for its safe bbox
	// fallback instead of rejecting an otherwise valid stored model version.
	for _, image := range images {
		if image.ItemID == "" || image.ObjectKey == "" || image.Width < 0 || image.Height < 0 {
			return BatchResult{}, errors.New("inference image reference is invalid")
		}
	}
	payload := map[string]any{
		"model":   model,
		"images":  images,
		"options": opts,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return BatchResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+"/v1/infer-batch", bytes.NewReader(body))
	if err != nil {
		return BatchResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.Token != "" {
		req.Header.Set("Authorization", "Bearer "+e.Token)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return BatchResult{}, fmt.Errorf("inference request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return BatchResult{}, fmt.Errorf("read inference response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return BatchResult{}, fmt.Errorf("inference service error (%d): %s", resp.StatusCode, msg)
	}
	var out BatchResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return BatchResult{}, fmt.Errorf("decode inference response: %w", err)
	}
	return out, nil
}
