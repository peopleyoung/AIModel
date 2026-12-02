package service

import (
	"testing"
)

func TestDatasetInventoryRejectsTruncatedFilePage(t *testing.T) {
	item := DatasetInventory{
		TrainingInput: TrainingInput{Role: "dataset", Files: make([]TrainingInputFile, 1002)},
		Manifest:      &DatasetReviewManifest{},
		Metadata:      AssetMetadata{TaskType: "classification"},
	}
	issues := map[string]bool{}
	validateDatasetInventory(item, map[string]string{}, func(code, _, _ string) { issues[code] = true })
	if !issues["too_many_files"] {
		t.Fatal("truncated asset file page was not blocked")
	}
}

func TestDatasetInventoryReportsSampleLimitSeparatelyFromLabelMapping(t *testing.T) {
	item := DatasetInventory{
		TrainingInput: TrainingInput{Role: "dataset"},
		Manifest: &DatasetReviewManifest{
			Classes: []string{"defect"},
			Samples: make([]DatasetSample, 1001),
		},
		Metadata: AssetMetadata{TaskType: "classification", Classes: []string{"defect"}},
	}
	issues := map[string]bool{}
	validateDatasetInventory(item, map[string]string{}, func(code, _, _ string) { issues[code] = true })
	if !issues["too_many_samples"] || issues["label_mapping"] {
		t.Fatalf("sample limit reported as label mapping: %v", issues)
	}
}
