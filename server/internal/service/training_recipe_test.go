package service

import (
	"errors"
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

func TestNormalizeTrainingDatasetTaskType(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "detection", want: "yolo_detect", ok: true},
		{input: "  DeTeCtIoN  ", want: "yolo_detect", ok: true},
		{input: "segmentation", want: "yolo_seg", ok: true},
		{input: " SEGMENTATION ", want: "yolo_seg", ok: true},
		{input: "yolo_detect", want: "yolo_detect", ok: true},
		{input: "YOLO_SEG", want: "yolo_seg", ok: true},
		{input: " \t ", ok: false},
		{input: "object_detection", ok: false},
		{input: "classification", ok: false},
	}
	for _, test := range tests {
		got, ok := NormalizeTrainingTaskType(test.input)
		if got != test.want || ok != test.ok {
			t.Errorf("NormalizeTrainingTaskType(%q) = %q, %t, want %q, %t", test.input, got, ok, test.want, test.ok)
		}
	}
}

func TestTrainingDatasetPreflightReasonsAreDetailedAndDoNotEchoUnknownTaskType(t *testing.T) {
	reasons := trainingDatasetPreflightReasons(trainingDatasetEligibility{
		PublicationStatus:  "draft",
		VerificationStatus: "pending",
		ReviewStatus:       "pending",
		ManifestDigestOK:   false,
		HasClasses:         false,
		TaskType:           "private-project-label",
	}, "yolo_detect")
	wantCodes := []string{"not_published", "not_verified", "not_approved", "manifest_missing", "classes_missing", "task_type_mismatch"}
	if len(reasons) != len(wantCodes) {
		t.Fatalf("preflight reasons = %#v, want codes %v", reasons, wantCodes)
	}
	for index, want := range wantCodes {
		if reasons[index].Code != want {
			t.Errorf("reason %d code = %q, want %q", index, reasons[index].Code, want)
		}
		if strings.Contains(reasons[index].Message, "private-project-label") {
			t.Errorf("reason exposed unknown task type: %q", reasons[index].Message)
		}
	}
	blankTaskType := trainingDatasetPreflightReasons(trainingDatasetEligibility{
		PublicationStatus:  "published",
		VerificationStatus: "verified",
		ReviewStatus:       "approved",
		ManifestDigestOK:   true,
		HasClasses:         true,
		TaskType:           " \t ",
	}, "yolo_detect")
	if len(blankTaskType) != 0 {
		t.Fatalf("whitespace-only dataset task type produced blocking reasons: %#v", blankTaskType)
	}

	validAlias := trainingDatasetPreflightReasons(trainingDatasetEligibility{
		PublicationStatus:  "published",
		VerificationStatus: "verified",
		ReviewStatus:       "approved",
		ManifestDigestOK:   true,
		HasClasses:         true,
		TaskType:           " Detection ",
	}, "yolo_detect")
	if len(validAlias) != 0 {
		t.Fatalf("recognized detection alias produced blocking reasons: %#v", validAlias)
	}
}

func TestTrainingDatasetIneligibleReasonsDeduplicateAndCountFiles(t *testing.T) {
	err := trainingDatasetIneligible([]TrainingPreflightReason{
		{Code: "not_published", Message: "数据集版本尚未发布"},
		{Code: "object_receipt_missing", Message: "数据文件缺少有效的托管存储收据", Count: 1},
		{Code: "object_receipt_missing", Message: "数据文件缺少有效的托管存储收据", Count: 1},
	})
	var ineligible *TrainingDatasetIneligibleError
	if !errors.As(err, &ineligible) {
		t.Fatalf("trainingDatasetIneligible returned %T, want detailed error", err)
	}
	if len(ineligible.Reasons) != 2 {
		t.Fatalf("reasons = %+v, want two unique codes", ineligible.Reasons)
	}
	if ineligible.Reasons[1].Code != "object_receipt_missing" || ineligible.Reasons[1].Count != 2 {
		t.Fatalf("file reason = %+v, want deduplicated count 2", ineligible.Reasons[1])
	}
}

func TestTrainingDatasetIneligiblePayload(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantReasons []TrainingPreflightReason
	}{
		{
			name: "reasons include count",
			err: &TrainingDatasetIneligibleError{Reasons: []TrainingPreflightReason{
				{Code: "object_receipt_missing", Message: "数据文件缺少有效的托管存储收据", Count: 3},
			}},
			wantReasons: []TrainingPreflightReason{
				{Code: "object_receipt_missing", Message: "数据文件缺少有效的托管存储收据", Count: 3},
			},
		},
		{
			name: "empty reasons use legacy payload",
			err:  &TrainingDatasetIneligibleError{},
		},
		{
			name: "bare sentinel uses legacy payload",
			err:  ErrTrainingDatasetIneligible,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload, ok := TrainingDatasetIneligiblePayload(test.err)
			if !ok {
				t.Fatal("TrainingDatasetIneligiblePayload did not recognize ineligible error")
			}
			if payload["error"] != ErrTrainingDatasetIneligible.Error() || payload["code"] != "dataset_ineligible" {
				t.Fatalf("legacy payload = %#v", payload)
			}
			if len(test.wantReasons) == 0 {
				if _, hasReasons := payload["reasons"]; hasReasons {
					t.Fatalf("legacy payload unexpectedly includes reasons: %#v", payload)
				}
				return
			}
			gotReasons, ok := payload["reasons"].([]TrainingPreflightReason)
			if !ok {
				t.Fatalf("reasons have type %T, want []TrainingPreflightReason", payload["reasons"])
			}
			if len(gotReasons) != len(test.wantReasons) || gotReasons[0] != test.wantReasons[0] {
				t.Fatalf("reasons = %#v, want %#v", gotReasons, test.wantReasons)
			}
		})
	}
}
