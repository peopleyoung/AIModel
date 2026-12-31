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

func TestCPURecipeNormalizesWithoutChangingLegacyGPUShape(t *testing.T) {
	cpu := strings.Replace(validRecipe, `"gpu_count":1`, `"device_type":"cpu","gpu_count":0`, 1)
	r, digest, err := Normalize([]byte(cpu))
	if err != nil {
		t.Fatal(err)
	}
	if r.Resources.DeviceType != "cpu" || r.Resources.GPUCount != 0 || r.Resources.CPUCount != 4 || len(digest) != 64 {
		t.Fatalf("unexpected CPU resources: %+v", r.Resources)
	}

	legacy, legacyDigest, err := Normalize([]byte(validRecipe))
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Resources.DeviceType != "" || legacy.Resources.CPUCount != 0 || len(legacyDigest) != 64 {
		t.Fatalf("legacy GPU recipe was not normalized to the historical shape: %+v %q", legacy.Resources, legacyDigest)
	}
}

func TestCPURecipeRejectsGPUAllocation(t *testing.T) {
	for _, raw := range []string{
		strings.Replace(validRecipe, `"gpu_count":1`, `"device_type":"cpu","gpu_count":1`, 1),
		strings.Replace(validRecipe, `"gpu_count":1`, `"device_type":"cpu","gpu_count":0,"cpu_count":65`, 1),
		strings.Replace(validRecipe, `"gpu_count":1`, `"device_type":"tpu","gpu_count":0`, 1),
	} {
		if _, _, err := Normalize([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid CPU resource selection %s", raw)
		}
	}
}

func TestResourceBoundsAndDeviceExclusivity(t *testing.T) {
	for _, tc := range []struct {
		resources string
		valid     bool
	}{
		{`"gpu_count":0,"device_type":"cpu","cpu_count":1`, true},
		{`"gpu_count":0,"device_type":"cpu","cpu_count":64`, true},
		{`"gpu_count":0,"device_type":"cpu","cpu_count":0`, false},
		{`"gpu_count":0,"device_type":"cpu","cpu_count":65`, false},
		{`"gpu_count":1,"device_type":"cpu","cpu_count":4`, false},
		{`"gpu_count":1,"device_type":"gpu"`, true},
		{`"gpu_count":8`, true},
		{`"gpu_count":9`, false},
		{`"gpu_count":0,"device_type":"gpu"`, false},
		{`"gpu_count":1,"cpu_count":4`, false},
		{`"gpu_count":1,"device_type":"gpu","cpu_count":4`, false},
	} {
		_, _, err := Normalize([]byte(strings.Replace(validRecipe, `"gpu_count":1`, tc.resources, 1)))
		if (err == nil) != tc.valid {
			t.Errorf("resources %s: valid = %v, want %v", tc.resources, err == nil, tc.valid)
		}
	}
}
