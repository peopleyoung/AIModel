package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

const trainingReportMaxBytes = 1 << 20

var ErrTrainingArtifactInvalid = errors.New("training artifact report is invalid")

type TrainingReportOutput struct {
	RelativePath string `json:"relative_path"`
	Role         string `json:"role"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

// TrainingArtifactReport is the canonical Worker report required for model publication.
type TrainingArtifactReport struct {
	SchemaVersion         int                    `json:"schema_version"`
	JobID                 string                 `json:"job_id"`
	Status                string                 `json:"status"`
	RecipeDigest          string                 `json:"recipe_digest"`
	DatasetManifestDigest string                 `json:"dataset_manifest_digest"`
	SplitManifestDigest   string                 `json:"split_manifest_digest"`
	ModelSpec             string                 `json:"model_spec"`
	TaskType              string                 `json:"task_type"`
	CodeSHA256            string                 `json:"code_sha256"`
	EnvironmentSHA256     string                 `json:"environment_sha256"`
	Protocol              string                 `json:"protocol"`
	Device                string                 `json:"device"`
	Metrics               map[string]float64     `json:"metrics"`
	Outputs               []TrainingReportOutput `json:"outputs"`
}

type validatedTrainingArtifacts struct {
	Report TrainingArtifactReport
	Files  []db.TrainingArtifactUpload
}

func (s *TrainingService) validateTrainingArtifacts(ctx context.Context, q *db.Queries, job db.TrainingJob) (validatedTrainingArtifacts, error) {
	if s.Store == nil {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	uploads, err := q.ListTrainingArtifactUploads(ctx, db.ListTrainingArtifactUploadsParams{WorkspaceID: job.WorkspaceID, JobID: job.ID})
	if err != nil {
		return validatedTrainingArtifacts{}, err
	}
	if len(uploads) == 0 {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	current := uploads[:0]
	for _, upload := range uploads {
		if upload.State != "cancelled" && upload.State != "expired" {
			current = append(current, upload)
		}
	}
	uploads = current
	var reportUpload *db.TrainingArtifactUpload
	for i := range uploads {
		u := &uploads[i]
		if u.State != "complete" || u.StoreID != s.Store.ID() || !safeTrainingPath(u.RelativePath) || !trainingDigestValid(u.ExpectedSha256) {
			return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
		}
		if u.RelativePath == "TRAINING_REPORT.json" {
			if reportUpload != nil || u.Role != "report" || u.ExpectedSize <= 0 || u.ExpectedSize > trainingReportMaxBytes {
				return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
			}
			reportUpload = u
		}
	}
	if reportUpload == nil {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	reader, err := s.Store.Open(ctx, reportUpload.ObjectKey, nil)
	if err != nil {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	raw, readErr := io.ReadAll(io.LimitReader(reader, trainingReportMaxBytes+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || int64(len(raw)) != reportUpload.ExpectedSize || len(raw) > trainingReportMaxBytes {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	var report TrainingArtifactReport
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&report) != nil || dec.Decode(new(any)) != io.EOF {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	if ValidateTrainingArtifactReport(job, report, uploads) != nil {
		return validatedTrainingArtifacts{}, ErrTrainingArtifactInvalid
	}
	return validatedTrainingArtifacts{Report: report, Files: uploads}, nil
}

// ValidateTrainingArtifactReport checks the complete immutable output declaration.
func ValidateTrainingArtifactReport(job db.TrainingJob, report TrainingArtifactReport, uploads []db.TrainingArtifactUpload) error {
	var recipe CanonicalTrainingRecipe
	if json.Unmarshal(job.Recipe, &recipe) != nil || report.SchemaVersion != 1 || report.Status != "succeeded" || report.JobID != job.ID.String() || report.RecipeDigest != job.RecipeDigest || report.DatasetManifestDigest != job.DatasetManifestDigest || report.ModelSpec != recipe.ModelSpec || report.TaskType != recipe.TaskType || !trainingDigestValid(report.SplitManifestDigest) || !trainingDigestValid(report.CodeSHA256) || !trainingDigestValid(report.EnvironmentSHA256) || len(report.Protocol) == 0 || len(report.Protocol) > 100 || len(report.Device) == 0 || len(report.Device) > 120 || len(report.Metrics) == 0 || len(uploads) < 2 {
		return ErrTrainingArtifactInvalid
	}
	var result struct {
		SplitManifestDigest string `json:"split_manifest_digest"`
	}
	if json.Unmarshal(job.Result, &result) != nil || result.SplitManifestDigest != report.SplitManifestDigest {
		return ErrTrainingArtifactInvalid
	}
	var reportUpload *db.TrainingArtifactUpload
	for i := range uploads {
		upload := &uploads[i]
		if upload.State != "complete" || !safeTrainingPath(upload.RelativePath) || !trainingDigestValid(upload.ExpectedSha256) {
			return ErrTrainingArtifactInvalid
		}
		if upload.RelativePath == "TRAINING_REPORT.json" {
			if reportUpload != nil || upload.Role != "report" {
				return ErrTrainingArtifactInvalid
			}
			reportUpload = upload
		}
	}
	if reportUpload == nil {
		return ErrTrainingArtifactInvalid
	}
	for name, value := range report.Metrics {
		if name == "" || len(name) > 120 || math.IsNaN(value) || math.IsInf(value, 0) {
			return ErrTrainingArtifactInvalid
		}
	}
	declared := make(map[string]TrainingReportOutput, len(report.Outputs))
	for _, output := range report.Outputs {
		if !safeTrainingPath(output.RelativePath) || output.RelativePath == "TRAINING_REPORT.json" || output.Role == "" || len(output.Role) > 100 || output.Size < 0 || !trainingDigestValid(output.SHA256) {
			return ErrTrainingArtifactInvalid
		}
		if _, exists := declared[output.RelativePath]; exists {
			return ErrTrainingArtifactInvalid
		}
		declared[output.RelativePath] = output
	}
	if len(declared) != len(uploads)-1 {
		return ErrTrainingArtifactInvalid
	}
	modelFound := false
	for _, upload := range uploads {
		if upload.ID == reportUpload.ID {
			continue
		}
		output, ok := declared[upload.RelativePath]
		if !ok || output.Role != upload.Role || output.Size != upload.ExpectedSize || output.SHA256 != upload.ExpectedSha256 {
			return ErrTrainingArtifactInvalid
		}
		if output.Role == "weights" && strings.EqualFold(path.Ext(output.RelativePath), ".onnx") {
			modelFound = true
		}
	}
	if !modelFound {
		return ErrTrainingArtifactInvalid
	}
	return nil
}

type trainingEvaluationContext struct {
	DatasetVersionID    string `json:"dataset_version_id"`
	DatasetManifest     string `json:"dataset_manifest"`
	SplitManifestDigest string `json:"split_manifest_digest"`
	RecipeDigest        string `json:"recipe_digest"`
	ModelSpec           string `json:"model_spec"`
	CodeSHA256          string `json:"code_sha256"`
	EnvironmentSHA256   string `json:"environment_sha256"`
	Protocol            string `json:"protocol"`
	Device              string `json:"device"`
	MetricsDigest       string `json:"metrics_digest"`
}

// TrainingEvaluationContextDigest returns the deterministic V1 evaluation context digest.
func TrainingEvaluationContextDigest(job db.TrainingJob, report TrainingArtifactReport) string {
	metricsDigest := trainingrecipe.Digest(trainingJSON(report.Metrics))
	context := trainingEvaluationContext{
		DatasetVersionID:    job.DatasetVersionID.String(),
		DatasetManifest:     job.DatasetManifestDigest,
		SplitManifestDigest: report.SplitManifestDigest,
		RecipeDigest:        job.RecipeDigest,
		ModelSpec:           report.ModelSpec,
		CodeSHA256:          report.CodeSHA256,
		EnvironmentSHA256:   report.EnvironmentSHA256,
		Protocol:            report.Protocol,
		Device:              report.Device,
		MetricsDigest:       metricsDigest,
	}
	return trainingrecipe.Digest(trainingJSON(context))
}

func (s *TrainingService) publishTrainingArtifacts(ctx context.Context, q *db.Queries, job *db.TrainingJob, validated validatedTrainingArtifacts) error {
	report := validated.Report
	var recipe CanonicalTrainingRecipe
	if err := json.Unmarshal(job.Recipe, &recipe); err != nil {
		return ErrTrainingArtifactInvalid
	}
	dataset, err := q.GetTrainingDatasetVersion(ctx, db.GetTrainingDatasetVersionParams{WorkspaceID: job.WorkspaceID, ID: job.DatasetVersionID})
	if err != nil {
		return err
	}
	var datasetMetadata AssetMetadata
	if json.Unmarshal(dataset.Metadata, &datasetMetadata) != nil {
		return ErrTrainingArtifactInvalid
	}
	if datasetMetadata.SampleCount == nil || *datasetMetadata.SampleCount < 0 {
		files, err := q.ListTrainingDatasetFiles(ctx, db.ListTrainingDatasetFilesParams{WorkspaceID: job.WorkspaceID, AssetID: job.DatasetAssetID, VersionID: job.DatasetVersionID})
		if err != nil {
			return err
		}
		count := int64(len(files))
		datasetMetadata.SampleCount = &count
	}
	contextDigest := TrainingEvaluationContextDigest(*job, report)
	if !trainingDigestValid(contextDigest) {
		return ErrTrainingArtifactInvalid
	}
	split := fmt.Sprintf("train=%s,val=%s,test=%s", strconv.FormatFloat(recipe.Split.Train, 'f', -1, 64), strconv.FormatFloat(recipe.Split.Val, 'f', -1, 64), strconv.FormatFloat(recipe.Split.Test, 'f', -1, 64))
	datasetMetadata.Format = "onnx"
	datasetMetadata.Framework = recipe.Framework
	datasetMetadata.TaskType = recipe.TaskType
	datasetMetadata.InputSize = recipe.Hyperparameters.Imgsz
	datasetMetadata.BaseModel = recipe.ModelSpec
	datasetMetadata.Split = split
	datasetMetadata.Metrics = report.Metrics
	datasetMetadata.EvaluationContext = contextDigest
	assetID := dbid.NewV7()
	versionID := dbid.NewV7()
	name := strings.TrimSpace(job.Title)
	if name == "" {
		name = "Trained " + recipe.ModelSpec
	}
	asset, err := q.CreateAsset(ctx, db.CreateAssetParams{ID: assetID, WorkspaceID: job.WorkspaceID, Kind: "model", Name: RedactTrainingText(name), Description: "Model produced by a controlled training job.", ProjectID: job.ProjectID, OwnerID: job.CreatedBy, Tags: []string{"trained"}})
	if err != nil {
		return err
	}
	version, err := q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{ID: versionID, WorkspaceID: job.WorkspaceID, AssetID: asset.ID, Label: "training-" + job.ID.String()[:8], Metadata: trainingJSON(datasetMetadata), SourceSummary: "Training job " + job.ID.String(), CreatedBy: job.CreatedBy})
	if err != nil {
		return err
	}
	for _, upload := range validated.Files {
		contentType := "application/octet-stream"
		if strings.EqualFold(path.Ext(upload.RelativePath), ".json") {
			contentType = "application/json"
		}
		if err = q.CreateAssetFile(ctx, db.CreateAssetFileParams{ID: upload.FileID, WorkspaceID: job.WorkspaceID, AssetID: asset.ID, VersionID: version.ID, RelativePath: upload.RelativePath, Role: upload.Role, SizeBytes: pgtype.Int8{Int64: upload.ExpectedSize, Valid: true}, Sha256: pgtype.Text{String: upload.ExpectedSha256, Valid: true}, ContentType: contentType}); err != nil {
			return err
		}
		if _, err = q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{ID: dbid.NewV7(), WorkspaceID: job.WorkspaceID, AssetID: asset.ID, VersionID: version.ID, FileID: upload.FileID, StoreID: upload.StoreID, ObjectKey: upload.ObjectKey, SizeBytes: upload.ExpectedSize, Sha256: upload.ExpectedSha256}); err != nil {
			return err
		}
		if err = q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{WorkspaceID: job.WorkspaceID, ID: upload.FileID, SizeBytes: pgtype.Int8{Int64: upload.ExpectedSize, Valid: true}, Sha256: pgtype.Text{String: upload.ExpectedSha256, Valid: true}}); err != nil {
			return err
		}
	}
	if err = q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{ID: dbid.NewV7(), WorkspaceID: job.WorkspaceID, AssetID: asset.ID, VersionID: version.ID, SourceVersionID: job.DatasetVersionID, Kind: "derived_from"}); err != nil {
		return err
	}
	if job.BaseModelVersionID.Valid {
		if err = q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{ID: dbid.NewV7(), WorkspaceID: job.WorkspaceID, AssetID: asset.ID, VersionID: version.ID, SourceVersionID: job.BaseModelVersionID, Kind: "fine_tuned_from"}); err != nil {
			return err
		}
	}
	if job.IssueID.Valid {
		if err = q.InsertAssetIssueLocation(ctx, db.InsertAssetIssueLocationParams{
			ID:          dbid.NewV7(),
			WorkspaceID: job.WorkspaceID,
			AssetID:     asset.ID,
			VersionID:   version.ID,
			ReferenceID: job.IssueID,
			Description: "output:training",
		}); err != nil {
			return err
		}
	}
	verified, err := RefreshAssetManifest(ctx, q, version)
	if err != nil || verified.VerificationStatus != "verified" || !verified.ManifestDigest.Valid {
		return ErrTrainingArtifactInvalid
	}
	if _, err = q.MarkAssetVersionPublishedWithReview(ctx, db.MarkAssetVersionPublishedWithReviewParams{WorkspaceID: job.WorkspaceID, AssetID: asset.ID, ID: version.ID, ManifestDigest: verified.ManifestDigest, ReviewStatus: "pending"}); err != nil {
		return err
	}
	if err = q.CreateAssetEvaluation(ctx, db.CreateAssetEvaluationParams{ID: job.ID, WorkspaceID: job.WorkspaceID, TrainingRunID: job.ID, ModelVersionID: version.ID, DatasetVersionID: job.DatasetVersionID, DatasetManifest: job.DatasetManifestDigest, Split: map[bool]string{true: "test", false: "val"}[recipe.Split.Test > 0], Protocol: report.Protocol, CodeSha256: report.CodeSHA256, EnvironmentSha256: report.EnvironmentSHA256, Device: RedactTrainingText(report.Device), Metrics: trainingJSON(report.Metrics), ContextDigest: contextDigest}); err != nil {
		return err
	}
	for _, action := range []string{"training_completed", "training_artifacts_verified", "model_published"} {
		if err = q.CreateAssetAudit(ctx, db.CreateAssetAuditParams{ID: dbid.NewV7(), WorkspaceID: job.WorkspaceID, AssetID: asset.ID, VersionID: version.ID, ActorID: job.CreatedBy, Action: action, Revision: pgtype.Int8{Int64: verified.Revision + 1, Valid: true}}); err != nil {
			return err
		}
	}
	if err = q.TouchAsset(ctx, db.TouchAssetParams{WorkspaceID: job.WorkspaceID, ID: asset.ID}); err != nil {
		return err
	}
	job.OutputAssetID = asset.ID
	job.OutputVersionID = version.ID
	var result map[string]any
	if json.Unmarshal(job.Result, &result) != nil || result == nil {
		result = map[string]any{}
	}
	result["artifacts_complete"] = true
	result["evaluation_context"] = contextDigest
	result["metrics"] = report.Metrics
	result["outputs"] = report.Outputs
	result["report"] = report
	job.Result = trainingJSON(result)
	return nil
}

func scheduleTrainingUploadCleanup(ctx context.Context, q *db.Queries, now time.Time, uploads []db.TrainingArtifactUpload) error {
	for _, upload := range uploads {
		if err := q.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: upload.ID, WorkspaceID: upload.WorkspaceID, StoreID: upload.StoreID, ObjectKey: upload.ObjectKey, BackendUploadID: upload.BackendUploadID, NotBefore: trainingTime(now.Add(30 * 24 * time.Hour))}); err != nil {
			return err
		}
	}
	return nil
}
