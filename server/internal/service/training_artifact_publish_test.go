package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestValidateTrainingArtifactReport(t *testing.T) {
	jobID := dbid.NewV7()
	const splitDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const recipeDigest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const datasetDigest = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const modelDigest = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	job := db.TrainingJob{
		ID:                    jobID,
		Recipe:                []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect"}`),
		RecipeDigest:          recipeDigest,
		DatasetManifestDigest: datasetDigest,
		Result:                []byte(`{"split_manifest_digest":"` + splitDigest + `"}`),
	}
	uploads := []db.TrainingArtifactUpload{
		{ID: dbid.NewV7(), State: "complete", RelativePath: "TRAINING_REPORT.json", Role: "report", ExpectedSize: 100, ExpectedSha256: strings.Repeat("e", 64)},
		{ID: dbid.NewV7(), State: "complete", RelativePath: "model.onnx", Role: "weights", ExpectedSize: 128, ExpectedSha256: modelDigest},
	}
	report := TrainingArtifactReport{
		SchemaVersion:         1,
		JobID:                 jobID.String(),
		Status:                "succeeded",
		RecipeDigest:          recipeDigest,
		DatasetManifestDigest: datasetDigest,
		SplitManifestDigest:   splitDigest,
		ModelSpec:             "yolo11n",
		TaskType:              "yolo_detect",
		CodeSHA256:            strings.Repeat("1", 64),
		EnvironmentSHA256:     strings.Repeat("2", 64),
		Protocol:              "training-worker-v1",
		Device:                "cuda:0",
		Metrics:               map[string]float64{"map50": 0.89},
		Outputs:               []TrainingReportOutput{{RelativePath: "model.onnx", Role: "weights", Size: 128, SHA256: modelDigest}},
	}
	if err := ValidateTrainingArtifactReport(job, report, uploads); err != nil {
		t.Fatalf("valid report rejected: %v", err)
	}
	changed := report
	changed.Outputs = []TrainingReportOutput{{RelativePath: "model.onnx", Role: "weights", Size: 128, SHA256: strings.Repeat("f", 64)}}
	if err := ValidateTrainingArtifactReport(job, changed, uploads); !errors.Is(err, ErrTrainingArtifactInvalid) {
		t.Fatalf("changed output digest error = %v", err)
	}
	changed = report
	changed.SplitManifestDigest = strings.Repeat("3", 64)
	if err := ValidateTrainingArtifactReport(job, changed, uploads); !errors.Is(err, ErrTrainingArtifactInvalid) {
		t.Fatalf("changed input manifest error = %v", err)
	}
}

func TestTrainingEvaluationContextDigestIsDeterministic(t *testing.T) {
	job := db.TrainingJob{DatasetVersionID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, DatasetManifestDigest: strings.Repeat("a", 64), RecipeDigest: strings.Repeat("b", 64)}
	reportA := TrainingArtifactReport{SplitManifestDigest: strings.Repeat("c", 64), ModelSpec: "yolo11s", CodeSHA256: strings.Repeat("d", 64), EnvironmentSHA256: strings.Repeat("e", 64), Protocol: "v1", Device: "cuda:0", Metrics: map[string]float64{"map50": 0.89, "loss": 0.12}}
	reportB := reportA
	reportB.Metrics = map[string]float64{"loss": 0.12, "map50": 0.89}
	first := TrainingEvaluationContextDigest(job, reportA)
	second := TrainingEvaluationContextDigest(job, reportB)
	if first != second || len(first) != 64 || strings.ToLower(first) != first {
		t.Fatalf("unstable evaluation context digest %q %q", first, second)
	}
	reportB.Device = "cuda:1"
	if TrainingEvaluationContextDigest(job, reportB) == first {
		t.Fatal("evaluation device did not affect the context digest")
	}
}
