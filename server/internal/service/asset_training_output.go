package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (s *AssetTrainingService) trainingOutputDeclaration(ctx context.Context, run db.AssetTrainingRun, spec TrainingSpec, response trainingexec.Response, root *os.Root) (AssetVersionInput, error) {
	in := AssetVersionInput{Label: "run-" + run.ID.String(), SourceSummary: "Managed training run " + run.ID.String(), Metadata: AssetMetadata{Framework: spec.Framework, TaskType: spec.TaskType}}
	if len(response.Outputs) == 0 || len(response.Outputs) > 1000 {
		return in, ErrAssetInvalid
	}
	if (spec.Evaluation == nil) != (response.Evaluation == nil) {
		return in, trainingexec.ErrProtocol
	}
	if response.Evaluation != nil {
		in.Metadata.Metrics = response.Evaluation.Metrics
		in.Metadata.EvaluationContext = trainingHash(trainingJSON([]any{spec.Evaluation, spec.EvaluationSplit, spec.EvaluationProtocol, spec.EvaluationCodeSHA256, spec.EnvironmentSHA256, response.Evaluation.Device}))
	}
	seen := map[string]bool{}
	weights := false
	for _, output := range response.Outputs {
		if seen[output.Path] {
			return in, ErrAssetInvalid
		}
		seen[output.Path] = true
		role := output.Role
		if role == "weights" {
			weights = true
		}
		file := AssetFileInput{RelativePath: output.Path, Role: role, ContentType: "application/octet-stream"}
		if role == "" || ValidateAssetImportFile(file) != nil {
			return in, ErrAssetInvalid
		}
		f, err := trainingSource(root, output.Path)
		if err != nil {
			return in, err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return in, err
		}
		if info.Size() > s.Transfers.Policy.MaxFileBytes {
			f.Close()
			return in, ErrAssetQuota
		}
		digest, n, err := trainingCopy(ctx, io.Discard, io.LimitReader(f, info.Size()+1))
		f.Close()
		if err != nil {
			return in, err
		}
		if n != info.Size() {
			return in, assetstore.ErrIntegrity
		}
		file.SizeBytes = &n
		file.SHA256 = digest
		in.Files = append(in.Files, file)
	}
	if !weights {
		return in, ErrAssetInvalid
	}
	visited := 0
	count := 0
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		visited++
		if visited > 10000 {
			return ErrAssetQuota
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return ErrAssetInvalid
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || !seen[name] {
			return ErrAssetInvalid
		}
		count++
		return nil
	})
	if err != nil {
		return in, err
	}
	if count != len(seen) {
		return in, ErrAssetInvalid
	}
	sort.Slice(in.Files, func(i, j int) bool { return in.Files[i].RelativePath < in.Files[j].RelativePath })
	err = normalizeAssetVersion(&in)
	return in, err
}
func trainingFileID(run pgtype.UUID, name string) pgtype.UUID {
	id := uuid.NewSHA1(uuid.UUID(run.Bytes), []byte(name))
	return pgtype.UUID{Bytes: id, Valid: true}
}
func (s *AssetTrainingService) prepareTrainingOutput(ctx context.Context, run db.AssetTrainingRun, spec TrainingSpec, declaration AssetVersionInput) (db.AssetTrainingRun, error) {
	err := s.transaction(ctx, run.WorkspaceID, run.ActorID, func(q *db.Queries, _ db.Member) error {
		current, err := q.LockAssetTrainingRun(ctx, db.LockAssetTrainingRunParams{WorkspaceID: run.WorkspaceID, ID: run.ID})
		if err != nil {
			return err
		}
		if current.State != "collecting" || current.LeaseToken != run.LeaseToken || !current.LeaseUntil.Time.After(time.Now()) {
			return ErrAssetConflict
		}
		if _, err = s.currentTrainingInputs(ctx, q, current); err != nil {
			return err
		}
		if len(current.OutputDeclaration) > 0 {
			var prior AssetVersionInput
			if json.Unmarshal(current.OutputDeclaration, &prior) != nil || !bytes.Equal(trainingJSON(prior), trainingJSON(declaration)) {
				return assetstore.ErrIntegrity
			}
			v, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: run.WorkspaceID, AssetID: run.OutputAssetID, ID: run.OutputVersionID})
			if err != nil {
				return err
			}
			if v.Revision != 1 || v.PublicationStatus != "draft" {
				return ErrAssetConflict
			}
			run = current
			return nil
		}
		if _, err = q.CreateAsset(ctx, db.CreateAssetParams{ID: run.OutputAssetID, WorkspaceID: run.WorkspaceID, Kind: "model", Name: spec.OutputName, OwnerID: run.ActorID, Tags: []string{}}); err != nil {
			return err
		}
		if _, err = q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{ID: run.OutputVersionID, WorkspaceID: run.WorkspaceID, AssetID: run.OutputAssetID, Label: declaration.Label, Metadata: trainingJSON(declaration.Metadata), SourceSummary: declaration.SourceSummary, CreatedBy: run.ActorID}); err != nil {
			return err
		}
		for _, f := range declaration.Files {
			if err = q.CreateAssetFile(ctx, db.CreateAssetFileParams{ID: trainingFileID(run.ID, f.RelativePath), WorkspaceID: run.WorkspaceID, AssetID: run.OutputAssetID, VersionID: run.OutputVersionID, RelativePath: f.RelativePath, Role: f.Role, SizeBytes: pgtype.Int8{Int64: *f.SizeBytes, Valid: true}, Sha256: assetText(f.SHA256), ContentType: f.ContentType}); err != nil {
				return err
			}
		}
		var inputs []TrainingInput
		_ = json.Unmarshal(run.Inputs, &inputs)
		for _, input := range inputs {
			if input.Role == "evaluation" {
				continue
			}
			version, err := util.ParseUUID(input.VersionID)
			if err != nil {
				return err
			}
			kind := "derived_from"
			if input.Role == "base_model" {
				kind = "fine_tuned_from"
			}
			if err = q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{ID: trainingFileID(run.ID, "relation/"+input.Role), WorkspaceID: run.WorkspaceID, AssetID: run.OutputAssetID, VersionID: run.OutputVersionID, SourceVersionID: version, Kind: kind}); err != nil {
				return err
			}
		}
		if err = (&AssetService{}).audit(ctx, q, run.WorkspaceID, run.OutputAssetID, run.OutputVersionID, run.ActorID, "training_output_registered", 1); err != nil {
			return err
		}
		run, err = q.SetAssetTrainingDeclaration(ctx, db.SetAssetTrainingDeclarationParams{WorkspaceID: run.WorkspaceID, ID: run.ID, LeaseToken: run.LeaseToken, OutputDeclaration: trainingJSON(declaration)})
		return err
	})
	return run, err
}
func (s *AssetTrainingService) collectTraining(ctx context.Context, run db.AssetTrainingRun, spec TrainingSpec, inputs []TrainingInput) error {
	observedAt := run.ExecutorObservedAt
	var response trainingexec.Response
	if json.Unmarshal(run.Result, &response) != nil || trainingexec.ValidateResponse(response) != nil || response.State != "succeeded" {
		return trainingexec.ErrProtocol
	}
	work, err := trainingRoot(filepath.Join(s.Root, run.ID.String()))
	if err != nil {
		return err
	}
	defer work.Close()
	info, err := work.Lstat("outputs")
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrAssetInvalid
	}
	root, err := os.OpenRoot(filepath.Join(s.Root, run.ID.String(), "outputs"))
	if err != nil {
		return err
	}
	defer root.Close()
	declaration, err := s.trainingOutputDeclaration(ctx, run, spec, response, root)
	if err != nil {
		return err
	}
	run, err = s.prepareTrainingOutput(ctx, run, spec, declaration)
	if err != nil {
		return err
	}
	for _, file := range declaration.Files {
		id := trainingFileID(run.ID, file.RelativePath)
		client := trainingFileID(run.ID, "upload/"+file.RelativePath)
		upload, err := s.Transfers.Reserve(ctx, run.WorkspaceID, run.OutputAssetID, run.OutputVersionID, run.ActorID, AssetUploadInput{FileID: id.String(), ClientToken: client.String(), Revision: 1})
		if err != nil {
			return err
		}
		if upload.State == "complete" {
			continue
		}
		if upload.State == "sealing" {
			if _, err = s.Transfers.Complete(ctx, run.WorkspaceID, upload.ID, run.ActorID); err != nil {
				return err
			}
			continue
		}
		_, err = s.Transfers.copyDeclaredUpload(ctx, run.WorkspaceID, upload.ID, run.ActorID, assetstore.ObjectSpec{Size: *file.SizeBytes, SHA256: file.SHA256}, func(context.Context) (io.ReadCloser, error) { return trainingSource(root, file.RelativePath) })
		if err != nil {
			return err
		}
	}
	return s.transaction(ctx, run.WorkspaceID, run.ActorID, func(q *db.Queries, _ db.Member) error {
		current, err := q.LockAssetTrainingRun(ctx, db.LockAssetTrainingRunParams{WorkspaceID: run.WorkspaceID, ID: run.ID})
		if err != nil {
			return err
		}
		if current.State != "collecting" || current.LeaseToken != run.LeaseToken {
			return ErrAssetConflict
		}
		if _, err = s.currentTrainingInputs(ctx, q, current); err != nil {
			return err
		}
		v, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: run.WorkspaceID, AssetID: run.OutputAssetID, ID: run.OutputVersionID})
		if err != nil {
			return err
		}
		if v.Revision != 1 || v.PublicationStatus != "draft" || v.VerificationStatus != "verified" || !v.ManifestDigest.Valid {
			return ErrAssetConflict
		}
		if response.Evaluation != nil {
			var test TrainingInput
			for _, in := range inputs {
				if in.Role == "evaluation" {
					test = in
				}
			}
			version, err := util.ParseUUID(test.VersionID)
			if err != nil {
				return ErrAssetInvalid
			}
			if err = q.CreateAssetEvaluation(ctx, db.CreateAssetEvaluationParams{ID: run.ID, WorkspaceID: run.WorkspaceID, TrainingRunID: run.ID, ModelVersionID: run.OutputVersionID, DatasetVersionID: version, DatasetManifest: test.ManifestDigest, Split: spec.EvaluationSplit, Protocol: spec.EvaluationProtocol, CodeSha256: spec.EvaluationCodeSHA256, EnvironmentSha256: spec.EnvironmentSHA256, Device: response.Evaluation.Device, Metrics: trainingJSON(response.Evaluation.Metrics), ContextDigest: declaration.Metadata.EvaluationContext}); err != nil {
				return err
			}
		}
		current.ExecutorObservedAt = observedAt
		if err = s.saveTraining(ctx, q, current, "succeeded", ""); err != nil {
			return err
		}
		return (&AssetService{}).audit(ctx, q, run.WorkspaceID, run.OutputAssetID, run.OutputVersionID, run.ActorID, "training_completed", 1)
	})
}
