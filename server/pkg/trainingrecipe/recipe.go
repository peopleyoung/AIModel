// Package trainingrecipe defines the shared, closed training recipe contract.
package trainingrecipe

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

//go:embed schema.json
var schemaJSON []byte

var ErrInvalid = errors.New("invalid training recipe")
var compiled = func() *remotemcp.CompiledToolSchema {
	s, err := remotemcp.CompileToolSchema(schemaJSON)
	if err != nil {
		panic(err)
	}
	return s
}()

type Split struct {
	Train float64 `json:"train"`
	Val   float64 `json:"val"`
	Test  float64 `json:"test"`
	Seed  int64   `json:"seed"`
}

type Hyperparameters struct {
	Epochs       int32           `json:"epochs"`
	Batch        int32           `json:"batch"`
	Imgsz        int32           `json:"imgsz"`
	Optimizer    string          `json:"optimizer"`
	LR0          float64         `json:"lr0"`
	LRF          float64         `json:"lrf"`
	Momentum     float64         `json:"momentum"`
	WeightDecay  float64         `json:"weight_decay"`
	WarmupEpochs int32           `json:"warmup_epochs"`
	Patience     int32           `json:"patience"`
	Workers      int32           `json:"workers"`
	Seed         int64           `json:"seed"`
	AMP          bool            `json:"amp"`
	Cache        json.RawMessage `json:"cache"`
	Freeze       int32           `json:"freeze"`
	Dropout      float64         `json:"dropout"`
}

type Resources struct {
	DeviceType     string            `json:"device_type,omitempty"`
	GPUCount       int32             `json:"gpu_count"`
	CPUCount       int32             `json:"cpu_count,omitempty"`
	NodeSelector   map[string]string `json:"node_selector"`
	TimeoutSeconds int64             `json:"timeout_seconds"`
}

type Recipe struct {
	Framework          string          `json:"framework"`
	TaskType           string          `json:"task_type"`
	ModelSpec          string          `json:"model_spec"`
	Pretrained         bool            `json:"pretrained"`
	PretrainedDigest   string          `json:"pretrained_digest,omitempty"`
	DatasetVersionID   string          `json:"dataset_version_id"`
	BaseModelVersionID *string         `json:"base_model_version_id,omitempty"`
	Split              Split           `json:"split"`
	Hyperparameters    Hyperparameters `json:"hyperparameters"`
	Resources          Resources       `json:"resources"`
}

// Schema returns a fresh object so callers cannot mutate the canonical schema.
func Schema() map[string]any {
	var out map[string]any
	_ = json.Unmarshal(schemaJSON, &out)
	return out
}

func Digest(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

func Normalize(raw []byte) (Recipe, string, error) {
	var r Recipe
	if len(raw) > 96<<10 || compiled.ValidateArguments(raw) != nil {
		return r, "", ErrInvalid
	}
	r.Pretrained = true
	r.Hyperparameters = Hyperparameters{LR0: .01, LRF: .01, Momentum: .937, WeightDecay: .0005, WarmupEpochs: 3, Patience: 50, Workers: 4, AMP: true, Cache: json.RawMessage(`false`)}
	r.Resources.NodeSelector = map[string]string{}
	if json.Unmarshal(raw, &r) != nil {
		return Recipe{}, "", ErrInvalid
	}
	if id, e := uuid.Parse(r.DatasetVersionID); e != nil || id == uuid.Nil {
		return Recipe{}, "", ErrInvalid
	}
	if r.BaseModelVersionID != nil {
		if id, e := uuid.Parse(*r.BaseModelVersionID); e != nil || id == uuid.Nil {
			return Recipe{}, "", ErrInvalid
		}
	}
	if math.Abs(r.Split.Train+r.Split.Val+r.Split.Test-1) > 1e-9 || r.Split.Seed != r.Hyperparameters.Seed {
		return Recipe{}, "", ErrInvalid
	}
	deviceType := strings.ToLower(strings.TrimSpace(r.Resources.DeviceType))
	if deviceType == "" {
		deviceType = "gpu"
	}
	switch deviceType {
	case "gpu":
		if r.Resources.GPUCount < 1 || r.Resources.GPUCount > 8 || r.Resources.CPUCount != 0 {
			return Recipe{}, "", ErrInvalid
		}
		// Keep the historical GPU recipe shape and digest stable.
		r.Resources.DeviceType = ""
	case "cpu":
		if r.Resources.GPUCount != 0 {
			return Recipe{}, "", ErrInvalid
		}
		if r.Resources.CPUCount == 0 {
			r.Resources.CPUCount = 4
		}
		if r.Resources.CPUCount < 1 || r.Resources.CPUCount > 64 {
			return Recipe{}, "", ErrInvalid
		}
		r.Resources.DeviceType = "cpu"
	default:
		return Recipe{}, "", ErrInvalid
	}
	if len(r.Resources.NodeSelector) > 32 {
		return Recipe{}, "", ErrInvalid
	}
	for k, v := range r.Resources.NodeSelector {
		if len(k) == 0 || len(k) > 120 || len(v) > 256 {
			return Recipe{}, "", ErrInvalid
		}
	}
	canonical, e := json.Marshal(r)
	if e != nil {
		return Recipe{}, "", ErrInvalid
	}
	return r, Digest(canonical), nil
}
