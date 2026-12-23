package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

func TestTrainingRecipeAdjustmentAllowsOnlyHyperparameters(t *testing.T) {
	base := []byte(`{"framework":"ultralytics","task_type":"yolo_detect","model_spec":"yolo11n","pretrained":true,"dataset_version_id":"00000000-0000-4000-8000-000000000001","split":{"train":0.8,"val":0.2,"test":0,"seed":7},"hyperparameters":{"epochs":10,"batch":8,"imgsz":640,"optimizer":"auto","seed":7},"resources":{"gpu_count":1,"node_selector":{"zone":"a"},"timeout_seconds":3600}}`)
	var adjusted trainingrecipe.Recipe
	if err := json.Unmarshal(base, &adjusted); err != nil {
		t.Fatal(err)
	}
	adjusted.Hyperparameters.Epochs = 20
	adjusted.Resources.GPUCount = 2
	allowed, err := json.Marshal(adjusted)
	if err != nil {
		t.Fatal(err)
	}
	if !trainingRecipeAdjustmentAllowed(base, allowed) {
		t.Fatal("approved hyperparameter and GPU adjustments were rejected")
	}
	adjusted.DatasetVersionID = "00000000-0000-4000-8000-000000000002"
	changedDataset, err := json.Marshal(adjusted)
	if err != nil {
		t.Fatal(err)
	}
	if trainingRecipeAdjustmentAllowed(base, changedDataset) {
		t.Fatal("dataset changes must remain pinned to the proposed version")
	}
}

func TestTrainingRecipeAdjustmentRejectsMalformedRecipe(t *testing.T) {
	if trainingRecipeAdjustmentAllowed([]byte("{"), []byte("{}")) {
		t.Fatal("malformed recipe adjustment was accepted")
	}
}

func TestPublicTrainingResultDropsWorkerCredentials(t *testing.T) {
	public := publicTrainingResult([]byte(`{"warnings":["no_online_worker"],"metrics":{"map50":0.7},"outputs":[],"claim_token":"claim-secret","execution_token":"execution-secret","execution_token_hash":"hash-secret"}`))
	for _, secret := range []string{"claim-secret", "execution-secret", "hash-secret", "claim_token", "execution_token_hash"} {
		if strings.Contains(string(public), secret) {
			t.Fatalf("public training result leaked %q: %s", secret, public)
		}
	}
	var parsed struct {
		Warnings []string           `json:"warnings"`
		Metrics  map[string]float64 `json:"metrics"`
	}
	if err := json.Unmarshal(public, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Warnings) != 1 || parsed.Warnings[0] != "no_online_worker" || parsed.Metrics["map50"] != 0.7 {
		t.Fatalf("public training result lost safe fields: %s", public)
	}
}
