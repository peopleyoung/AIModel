package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

func TestDecorateTrainingManifestOmitsDefaultDataYAMLPath(t *testing.T) {
	manifest := &TrainingDatasetManifest{
		Classes: []string{"car"},
		Files: []TrainingManifestFile{
			{RelativePath: "images/train/car.jpg", Role: "image", Split: "train"},
			{RelativePath: "images/val/car.jpg", Role: "image", Split: "val"},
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
		{RelativePath: "images/train/sample.jpg", Role: "image", SHA256: "image"},
		{RelativePath: "labels/train/sample.txt", Role: "label", SHA256: "label"},
		{RelativePath: "images/other.jpg", Role: "image", SHA256: "other-image"},
		{RelativePath: "labels/other.txt", Role: "label", SHA256: "other-label"},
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
	files := []TrainingManifestFile{{RelativePath: "images/a.jpg", Role: "image"}, {RelativePath: "labels/a.txt", Role: "label"}, {RelativePath: "images/b.jpg", Role: "image"}, {RelativePath: "labels/b.txt", Role: "label"}}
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
		HasYOLOLayout:      true,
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
		HasYOLOLayout:      true,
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
		HasYOLOLayout:      true,
		TaskType:           " Detection ",
	}, "yolo_detect")
	if len(validAlias) != 0 {
		t.Fatalf("recognized detection alias produced blocking reasons: %#v", validAlias)
	}
}

func TestTrainingDatasetFormatAndLayoutEligibilityGate(t *testing.T) {
	tests := []struct {
		name     string
		dataset  trainingDatasetEligibility
		wantCode string
	}{
		{
			name:     "COCO format is blocked even with YOLO-looking paths",
			dataset:  trainingDatasetEligibility{Format: "  COCO ", HasYOLOLayout: true},
			wantCode: "format_not_yolo",
		},
		{
			name:     "missing images or labels layout is blocked",
			dataset:  trainingDatasetEligibility{Format: "yolo", HasYOLOLayout: false},
			wantCode: "format_not_yolo",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reasons := trainingDatasetPreflightReasons(test.dataset, "yolo_detect")
			found := false
			for _, reason := range reasons {
				if reason.Code == test.wantCode && strings.Contains(reason.Message, "派生 YOLO") {
					found = true
				}
			}
			if !found {
				t.Fatalf("reasons = %#v, want %s with derive guidance", reasons, test.wantCode)
			}
			err := trainingDatasetIneligible(reasons)
			payload, ok := TrainingDatasetIneligiblePayload(err)
			if !ok || payload["code"] != "dataset_ineligible" {
				t.Fatalf("ineligible payload = %#v, recognized=%t", payload, ok)
			}
		})
	}
}

func TestTrainingDatasetListEligibilityMarksCOCOIneligible(t *testing.T) {
	item := trainingDatasetViewForFiles(db.Asset{Name: "dataset"}, db.AssetVersion{
		PublicationStatus: "published", VerificationStatus: "verified", ReviewStatus: "approved",
		ManifestDigest: pgtype.Text{String: strings.Repeat("a", 64), Valid: true},
	}, AssetMetadata{Format: " COCO ", Classes: []string{"car"}}, []db.AssetFile{
		{RelativePath: "a.jpg", Role: "image"}, {RelativePath: "annotations/coco.json", Role: "label"},
	})
	if item.Eligible || item.Format != "coco" || !reflect.DeepEqual(item.BlockingReasons, []string{"format_not_yolo"}) {
		t.Fatalf("dataset list view did not expose COCO gate: %+v", item)
	}
}

func TestTrainingManifestFiltersNonYOLOFilesAndRejectsEmptyValidationSplit(t *testing.T) {
	files := []TrainingManifestFile{
		{RelativePath: "images/train/a.jpg", Role: "image", Split: "train"},
		{RelativePath: "labels/train/a.txt", Role: "label", Split: "train"},
		{RelativePath: "annotations/coco.json", Role: "annotation", Split: "train"},
		{RelativePath: "images/val/orphan.jpg", Role: "image", Split: "val"},
		{RelativePath: "labels/train/orphan.txt", Role: "label", Split: "train"},
	}
	split, _ := splitTrainingManifest("manifest", trainingrecipe.Split{Train: 0.8, Val: 0.2, Seed: 2}, files)
	for _, file := range split {
		if !isYOLOTrainingFile(file) {
			t.Errorf("non-YOLO file entered split manifest: %+v", file)
		}
	}

	emptyVal := &TrainingDatasetManifest{Classes: []string{"car"}, Files: []TrainingManifestFile{
		{RelativePath: "images/train/a.jpg", Role: "image", Split: "train"},
		{RelativePath: "labels/train/a.txt", Role: "label", Split: "train"},
	}}
	err := decorateTrainingManifest(emptyVal)
	var ineligible *TrainingDatasetIneligibleError
	if !errors.As(err, &ineligible) || len(ineligible.Reasons) != 1 || ineligible.Reasons[0].Code != "split_empty" {
		t.Fatalf("empty validation split error = %#v, want split_empty", err)
	}
}

func TestYOLOTrainingFileRejectsImageWithoutStem(t *testing.T) {
	if isYOLOTrainingFile(TrainingManifestFile{RelativePath: "images/.jpg", Role: "image"}) {
		t.Fatal("hidden image path with no stem must not enter a YOLO manifest")
	}
}

func TestBuildTrainingYOLODerivativeDetectionSegmentationAndNegativeLabels(t *testing.T) {
	doc := annotation.CocoDoc{
		Images:      []annotation.CocoImage{{ID: 1, FileName: "a.jpg", Width: 100, Height: 50}, {ID: 2, FileName: "negative.jpg", Width: 100, Height: 50}},
		Categories:  []annotation.CocoCategory{{ID: 90, Name: "zebra"}, {ID: 10, Name: "ant"}},
		Annotations: []annotation.CocoAnnotation{{ID: 1, ImageID: 1, CategoryID: 90, BBox: []float64{10, 5, 20, 10}, Segmentation: annotation.CocoSegmentation{Kind: "polygon", Polygons: [][]float64{{10, 5, 40, 5, 40, 25, 10, 25}}}}},
	}
	docBefore := annotation.CocoDoc{Images: append([]annotation.CocoImage(nil), doc.Images...), Categories: append([]annotation.CocoCategory(nil), doc.Categories...), Annotations: append([]annotation.CocoAnnotation(nil), doc.Annotations...)}

	detectionMetadata, detectionLabels, err := buildTrainingYOLODerivative(AssetMetadata{Format: " COCO ", TaskType: "detection"}, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if detectionMetadata.Format != "yolo" || detectionMetadata.Framework != "ultralytics" || detectionMetadata.TaskType != "yolo_detect" || detectionMetadata.SampleCount == nil || *detectionMetadata.SampleCount != 2 {
		t.Fatalf("detection metadata = %+v", detectionMetadata)
	}
	if !reflect.DeepEqual(detectionMetadata.Classes, []string{"ant", "zebra"}) || len(detectionLabels) != 2 {
		t.Fatalf("detection labels/metadata = %+v / %+v", detectionLabels, detectionMetadata)
	}
	if !strings.HasPrefix(string(detectionLabels[0].Data), "1 ") || len(detectionLabels[1].Data) != 0 {
		t.Fatalf("detection category index or negative label is wrong: %+v", detectionLabels)
	}

	segmentationMetadata, segmentationLabels, err := buildTrainingYOLODerivative(AssetMetadata{Format: "coco", TaskType: "segmentation"}, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if segmentationMetadata.TaskType != "yolo_seg" || !strings.HasPrefix(string(segmentationLabels[0].Data), "1 ") || len(segmentationLabels[1].Data) != 0 {
		t.Fatalf("segmentation output = metadata %+v labels %+v", segmentationMetadata, segmentationLabels)
	}
	if !reflect.DeepEqual(doc, docBefore) {
		t.Fatal("COCO source document was mutated while deriving YOLO labels")
	}
}

func TestValidateYOLODerivationSourceInheritsOnlyAvailableStates(t *testing.T) {
	source := db.AssetVersion{PublicationStatus: "published", VerificationStatus: "verified", ReviewStatus: "approved"}
	if err := validateYOLODerivationSource(source); err != nil {
		t.Fatalf("approved COCO source rejected: %v", err)
	}
	source.ReviewStatus = "pending"
	err := validateYOLODerivationSource(source)
	var ineligible *TrainingDatasetIneligibleError
	if !errors.As(err, &ineligible) || ineligible.Reasons[0].Code != "source_version_unavailable" {
		t.Fatalf("unapproved source error = %v", err)
	}
}

func TestRedactTrainingTextPreservesContainerViewAndHidesOtherVarLibPaths(t *testing.T) {
	got := RedactTrainingText("missing path '/var/lib/aimodel/training/view/images/val' and /var/lib/private/cache/item")
	if !strings.Contains(got, "<view>/images/val") || strings.Contains(got, "/var/lib/aimodel/training/view") || strings.Contains(got, "/var/lib/private") {
		t.Fatalf("unexpected redaction result %q", got)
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
