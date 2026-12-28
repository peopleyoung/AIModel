package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

func TestDecorateTrainingManifestOmitsDefaultDataYAMLPath(t *testing.T) {
	manifest := &TrainingDatasetManifest{
		Classes: []string{"car"},
		Files: []TrainingManifestFile{
			{RelativePath: "images/train/car.jpg", Split: "train"},
			{RelativePath: "images/val/car.jpg", Split: "val"},
		},
	}
	if err := decorateTrainingManifest(manifest); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(manifest.DataYAML, "path:") {
		t.Fatalf("default data.yaml path should be omitted, got:\n%s", manifest.DataYAML)
	}
}

func TestSplitTrainingManifestKeepsImageAndLabelTogether(t *testing.T) {
	files := []TrainingManifestFile{
		{RelativePath: "images/train/sample.jpg", SHA256: "image"},
		{RelativePath: "labels/train/sample.txt", SHA256: "label"},
		{RelativePath: "images/other.jpg", SHA256: "other-image"},
		{RelativePath: "labels/other.txt", SHA256: "other-label"},
	}
	split, digest := splitTrainingManifest("manifest", trainingrecipe.Split{Train: 0.5, Val: 0.5, Seed: 7}, files)
	if digest == "" || len(split) != len(files) {
		t.Fatalf("invalid split result: %#v %q", split, digest)
	}
	byStem := map[string]string{}
	for _, file := range split {
		stem := "sample"
		if file.RelativePath == "images/other.jpg" || file.RelativePath == "labels/other.txt" {
			stem = "other"
		}
		if prior := byStem[stem]; prior != "" && prior != file.Split {
			t.Fatalf("sample %s split apart: %q and %q", stem, prior, file.Split)
		}
		byStem[stem] = file.Split
	}
}

func TestSplitTrainingManifestWithZeroTestRatioNeverCreatesTest(t *testing.T) {
	files := []TrainingManifestFile{{RelativePath: "images/a.jpg"}, {RelativePath: "labels/a.txt"}, {RelativePath: "images/b.jpg"}, {RelativePath: "labels/b.txt"}}
	result, _ := splitTrainingManifest("manifest", trainingrecipe.Split{Train: 0.5, Val: 0.5, Test: 0, Seed: 2}, files)
	for _, file := range result {
		if file.Split == "test" {
			t.Fatalf("zero test ratio assigned test file: %+v", result)
		}
	}
}
