package trainingrecipe

import (
	"strings"
	"testing"
)

const validRecipe = `{"framework":"ultralytics","task_type":"yolo_detect","model_spec":"yolo11n","dataset_version_id":"11111111-1111-4111-8111-111111111111","split":{"train":0.8,"val":0.2,"test":0,"seed":0},"hyperparameters":{"epochs":10,"batch":8,"imgsz":640,"optimizer":"auto","seed":0},"resources":{"gpu_count":1,"timeout_seconds":3600}}`

func TestCanonicalRecipe(t *testing.T) {
	r, digest, err := Normalize([]byte(validRecipe))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Pretrained || r.Hyperparameters.LR0 != 0.01 || len(digest) != 64 {
		t.Fatalf("missing defaults or digest: %+v %q", r, digest)
	}
	_, same, err := Normalize([]byte(" \n" + validRecipe))
	if err != nil || same != digest {
		t.Fatalf("non-deterministic digest: %s %v", same, err)
	}
	for _, raw := range []string{
		strings.Replace(validRecipe, `"epochs":10`, `"epochs":301`, 1),
		strings.Replace(validRecipe, `"gpu_count":1`, `"gpu_count":0`, 1),
		strings.Replace(validRecipe, `"val":0.2`, `"val":0.3`, 1),
		strings.Replace(validRecipe, `"optimizer":"auto","seed":0`, `"optimizer":"auto","seed":1`, 1),
		strings.Replace(validRecipe, `"epochs":10`, `"shell":"echo bad","epochs":10`, 1),
		strings.Replace(validRecipe, `"framework":"ultralytics"`, `"framework":"custom"`, 1),
		strings.Replace(validRecipe, `"seed":0`, `"seed":-1`, 1),
		strings.Replace(validRecipe, `"dataset_version_id":"11111111-1111-4111-8111-111111111111"`, `"dataset_version_id":"invalid"`, 1),
		validRecipe + ` {}`, `null`, `{}`, `[]`,
	} {
		if _, _, err := Normalize([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid recipe %s", raw)
		}
	}
}
