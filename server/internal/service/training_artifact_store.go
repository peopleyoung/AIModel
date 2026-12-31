package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type TrainingArtifactSpec struct {
	RelativePath string `json:"relative_path"`
	Role         string `json:"role"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	PartSize     int64  `json:"part_size"`
}
type TrainingArtifactSession struct {
	ID             pgtype.UUID        `json:"id"`
	RelativePath   string             `json:"relative_path"`
	Role           string             `json:"role"`
	PartSize       int64              `json:"part_size"`
	PartCount      int32              `json:"part_count"`
	CompletedParts []int32            `json:"completed_parts"`
	ExpiresAt      pgtype.Timestamptz `json:"expires_at"`
}

// ParseTrainingByteRange parses a single standard HTTP byte range.
func ParseTrainingByteRange(raw string, size int64) (assetstore.ByteRange, bool) {
	if size <= 0 || !strings.HasPrefix(raw, "bytes=") || strings.Contains(raw[len("bytes="):], ",") {
		return assetstore.ByteRange{}, false
	}
	bounds := strings.Split(strings.TrimPrefix(raw, "bytes="), "-")
	if len(bounds) != 2 || (bounds[0] == "" && bounds[1] == "") {
		return assetstore.ByteRange{}, false
	}
	if bounds[0] == "" {
		suffix, err := strconv.ParseInt(bounds[1], 10, 64)
		if err != nil || suffix <= 0 {
			return assetstore.ByteRange{}, false
		}
		length := min(suffix, size)
		return assetstore.ByteRange{Offset: size - length, Length: length}, true
	}
	start, err := strconv.ParseInt(bounds[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return assetstore.ByteRange{}, false
	}
	end := size - 1
	if bounds[1] != "" {
		end, err = strconv.ParseInt(bounds[1], 10, 64)
		if err != nil || end < start {
			return assetstore.ByteRange{}, false
		}
		end = min(end, size-1)
	}
	return assetstore.ByteRange{Offset: start, Length: end - start + 1}, true
}

func (s *TrainingService) BeginArtifactUpload(ctx context.Context, ws pgtype.UUID, c TrainingClaim, spec TrainingArtifactSpec) (TrainingArtifactSession, error) {
	var out TrainingArtifactSession
	if s.Store == nil || !safeTrainingPath(spec.RelativePath) || len(spec.Role) == 0 || len(spec.Role) > 100 || spec.Size < 0 || !trainingDigestValid(spec.SHA256) {
		return out, ErrTrainingInvalid
	}
	if spec.PartSize < assetstore.MinPartSize {
		spec.PartSize = 16 << 20
	}
	if spec.PartSize > assetstore.MaxPartSize {
		return out, ErrTrainingInvalid
	}
	count := (spec.Size + spec.PartSize - 1) / spec.PartSize
	if count == 0 {
		count = 1
	}
	if count > assetstore.MaxParts {
		return out, ErrTrainingInvalid
	}
	var saved db.TrainingArtifactUpload
	var orphanUpload db.TrainingArtifactUpload
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		j, e := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
		if e != nil {
			return e
		}
		if e = s.validateClaim(j, c); e != nil {
			return e
		}
		if j.Status != "running" && j.Status != "uploading" {
			return ErrTrainingConflict
		}
		rows, e := q.ListTrainingArtifactUploads(ctx, db.ListTrainingArtifactUploadsParams{WorkspaceID: ws, JobID: j.ID})
		if e != nil {
			return e
		}
		for _, u := range rows {
			if u.RelativePath == spec.RelativePath {
				if u.State == "cancelled" || u.State == "expired" {
					continue
				}
				if u.Role != spec.Role || u.ExpectedSize != spec.Size || u.ExpectedSha256 != spec.SHA256 {
					return ErrTrainingConflict
				}
				saved = u
				return nil
			}
		}
		uploadID := dbid.NewV7()
		key := fmt.Sprintf("training/%s/%s/%s/%x", ws.String(), j.ID.String(), uploadID.String(), sha256.Sum256([]byte(spec.RelativePath)))
		upload, e := s.Store.Start(ctx, key)
		if e != nil {
			return e
		}
		orphanUpload = db.TrainingArtifactUpload{ID: uploadID, WorkspaceID: ws, StoreID: s.Store.ID(), ObjectKey: key, BackendUploadID: upload.ID}
		saved, e = q.CreateTrainingArtifactUpload(ctx, db.CreateTrainingArtifactUploadParams{ID: uploadID, WorkspaceID: ws, JobID: j.ID, FileID: dbid.NewV7(), RelativePath: spec.RelativePath, Role: spec.Role, StoreID: s.Store.ID(), ObjectKey: key, ExpectedSize: spec.Size, ExpectedSha256: spec.SHA256, PartSize: spec.PartSize, PartCount: int32(count), ExpiresAt: trainingTime(s.now().Add(24 * time.Hour))})
		if e != nil {
			return e
		}
		saved.BackendUploadID = upload.ID
		saved.State = "uploading"
		saved, e = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: ws, ID: saved.ID, State: saved.State, BackendUploadID: upload.ID})
		if e != nil {
			return e
		}
		if j.Status == "running" {
			j.Status = "uploading"
			j.Version++
			j, e = saveTrainingJob(ctx, q, j)
			if e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		if orphanUpload.BackendUploadID != "" {
			rows, lookupErr := s.Queries.ListTrainingArtifactUploads(ctx, db.ListTrainingArtifactUploadsParams{WorkspaceID: ws, JobID: c.JobID})
			if lookupErr == nil {
				for _, existing := range rows {
					if existing.RelativePath != spec.RelativePath {
						continue
					}
					if existing.State == "cancelled" || existing.State == "expired" {
						continue
					}
					if existing.Role != spec.Role || existing.ExpectedSize != spec.Size || existing.ExpectedSha256 != spec.SHA256 {
						e = ErrTrainingConflict
						break
					}
					saved = existing
					e = nil
					break
				}
			}
			if saved.ID.Valid && saved.ID != orphanUpload.ID {
				if cleanupErr := s.scheduleTrainingCleanup(ctx, ws, orphanUpload); cleanupErr != nil {
					return out, errors.Join(e, cleanupErr)
				}
			} else if e != nil {
				if cleanupErr := s.scheduleTrainingCleanup(ctx, ws, orphanUpload); cleanupErr != nil {
					return out, errors.Join(e, cleanupErr)
				}
			}
		}
	}
	if e != nil {
		return out, e
	}
	parts, e := s.Queries.ListTrainingArtifactParts(ctx, db.ListTrainingArtifactPartsParams{WorkspaceID: ws, UploadID: saved.ID})
	if e != nil {
		return out, e
	}
	done := []int32{}
	for _, p := range parts {
		if p.State == "complete" {
			done = append(done, p.PartNumber)
		}
	}
	return TrainingArtifactSession{ID: saved.ID, RelativePath: saved.RelativePath, Role: saved.Role, PartSize: saved.PartSize, PartCount: saved.PartCount, CompletedParts: done, ExpiresAt: saved.ExpiresAt}, nil
}

func (s *TrainingService) WriteArtifactPart(ctx context.Context, ws pgtype.UUID, c TrainingClaim, uploadID pgtype.UUID, number int32, size int64, digest, contentRange string, body io.Reader) (db.TrainingArtifactUploadPart, error) {
	var out db.TrainingArtifactUploadPart
	if s.Store == nil || number < 1 || size < 0 || !trainingDigestValid(digest) || body == nil {
		return out, ErrTrainingInvalid
	}
	u, e := s.Queries.GetTrainingArtifactUpload(ctx, db.GetTrainingArtifactUploadParams{WorkspaceID: ws, ID: uploadID})
	if e != nil {
		return out, e
	}
	if u.JobID != c.JobID || u.State != "uploading" || !u.ExpiresAt.Time.After(s.now()) || number > u.PartCount {
		return out, ErrTrainingConflict
	}
	if e = s.validateArtifactClaim(ctx, ws, c); e != nil {
		return out, e
	}
	expected, expectedRange, validPart := trainingArtifactPartRange(u.ExpectedSize, u.PartSize, u.PartCount, number)
	if !validPart || size != expected {
		return out, ErrTrainingInvalid
	}
	if contentRange != expectedRange {
		return out, ErrTrainingInvalid
	}
	e = s.transaction(ctx, ws, func(q *db.Queries) error {
		job, err := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
		if err != nil {
			return err
		}
		if err = s.validateClaim(job, c); err != nil {
			return err
		}
		lockedUpload, err := q.LockTrainingArtifactUpload(ctx, db.LockTrainingArtifactUploadParams{WorkspaceID: ws, ID: uploadID})
		if err != nil {
			return err
		}
		if lockedUpload.JobID != job.ID || lockedUpload.State != "uploading" || !lockedUpload.ExpiresAt.Time.After(s.now()) {
			return ErrTrainingConflict
		}
		existing, err := q.ListTrainingArtifactParts(ctx, db.ListTrainingArtifactPartsParams{WorkspaceID: ws, UploadID: uploadID})
		if err != nil {
			return err
		}
		for _, p := range existing {
			if p.PartNumber == number && (p.Sha256 != digest || p.SizeBytes != size) {
				return ErrTrainingConflict
			}
		}
		part, err := s.Store.PutPart(ctx, assetstore.Upload{StoreID: lockedUpload.StoreID, Key: lockedUpload.ObjectKey, ID: lockedUpload.BackendUploadID}, number, assetstore.ObjectSpec{Size: size, SHA256: digest}, body)
		if err != nil {
			return err
		}
		out, err = q.SaveTrainingArtifactPart(ctx, db.SaveTrainingArtifactPartParams{ID: dbid.NewV7(), WorkspaceID: ws, UploadID: uploadID, PartNumber: number, SizeBytes: size, Sha256: digest, Etag: part.ETag, State: "complete"})
		return err
	})
	return out, e
}

func trainingArtifactPartRange(totalSize, partSize int64, partCount, number int32) (int64, string, bool) {
	if totalSize < 0 || partSize < 1 || partCount < 1 || number < 1 || number > partCount {
		return 0, "", false
	}
	start := int64(number-1) * partSize
	expected := partSize
	if number == partCount {
		expected = totalSize - start
	}
	if expected < 0 || (totalSize == 0 && (number != 1 || partCount != 1)) || (totalSize > 0 && expected == 0) {
		return 0, "", false
	}
	if totalSize == 0 {
		return 0, "bytes */0", true
	}
	return expected, fmt.Sprintf("bytes %d-%d/%d", start, start+expected-1, totalSize), true
}

func (s *TrainingService) validateArtifactClaim(ctx context.Context, ws pgtype.UUID, c TrainingClaim) error {
	j, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
	if e != nil {
		return e
	}
	return s.validateClaim(j, c)
}

func (s *TrainingService) CompleteArtifacts(ctx context.Context, ws pgtype.UUID, c TrainingClaim, uploadID pgtype.UUID) (assetstore.Receipt, error) {
	var receipt assetstore.Receipt
	alreadyComplete := false
	if s.Store == nil {
		return receipt, ErrTrainingInvalid
	}
	var upload db.TrainingArtifactUpload
	var parts []assetstore.Part
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		j, e := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
		if e != nil {
			return e
		}
		if e = s.validateClaim(j, c); e != nil {
			return e
		}
		upload, e = q.LockTrainingArtifactUpload(ctx, db.LockTrainingArtifactUploadParams{WorkspaceID: ws, ID: uploadID})
		if e != nil {
			return e
		}
		if upload.JobID != j.ID {
			return ErrTrainingConflict
		}
		if upload.State == "complete" {
			alreadyComplete = true
			receipt = assetstore.Receipt{StoreID: upload.StoreID, Key: upload.ObjectKey, ObjectSpec: assetstore.ObjectSpec{Size: upload.ExpectedSize, SHA256: upload.ExpectedSha256}}
			return nil
		}
		if upload.State != "uploading" || !upload.ExpiresAt.Time.After(s.now()) {
			return ErrTrainingConflict
		}
		saved, e := q.ListTrainingArtifactParts(ctx, db.ListTrainingArtifactPartsParams{WorkspaceID: ws, UploadID: uploadID})
		if e != nil {
			return e
		}
		if len(saved) != int(upload.PartCount) {
			return ErrTrainingConflict
		}
		parts = make([]assetstore.Part, len(saved))
		for i, p := range saved {
			if p.PartNumber != int32(i+1) || p.State != "complete" {
				return ErrTrainingConflict
			}
			parts[i] = assetstore.Part{Number: p.PartNumber, Size: p.SizeBytes, SHA256: p.Sha256, ETag: p.Etag}
		}
		upload.State = "sealing"
		_, e = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: ws, ID: upload.ID, State: upload.State, BackendUploadID: upload.BackendUploadID})
		return e
	})
	if e != nil {
		return receipt, e
	}
	if alreadyComplete {
		return receipt, nil
	}
	receipt, e = s.Store.Seal(ctx, assetstore.Upload{StoreID: upload.StoreID, Key: upload.ObjectKey, ID: upload.BackendUploadID}, parts, assetstore.ObjectSpec{Size: upload.ExpectedSize, SHA256: upload.ExpectedSha256})
	if e != nil {
		cleanupErr := s.transaction(ctx, ws, func(q *db.Queries) error {
			if _, lockErr := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID}); lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
				return lockErr
			}
			u, lockErr := q.LockTrainingArtifactUpload(ctx, db.LockTrainingArtifactUploadParams{WorkspaceID: ws, ID: uploadID})
			if lockErr != nil {
				return lockErr
			}
			if u.State == "sealing" {
				u.State = "cancelled"
				if _, lockErr = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: ws, ID: u.ID, State: u.State, BackendUploadID: u.BackendUploadID}); lockErr != nil {
					return lockErr
				}
			}
			return q.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: u.ID, WorkspaceID: ws, StoreID: u.StoreID, ObjectKey: u.ObjectKey, BackendUploadID: u.BackendUploadID, NotBefore: trainingTime(s.now().Add(30 * 24 * time.Hour))})
		})
		if cleanupErr != nil {
			e = errors.Join(e, cleanupErr)
		}
		return receipt, e
	}
	e = s.transaction(ctx, ws, func(q *db.Queries) error {
		j, err := q.LockTrainingJob(ctx, db.LockTrainingJobParams{WorkspaceID: ws, ID: c.JobID})
		if err != nil {
			return err
		}
		if err = s.validateClaim(j, c); err != nil {
			return err
		}
		u, err := q.LockTrainingArtifactUpload(ctx, db.LockTrainingArtifactUploadParams{WorkspaceID: ws, ID: uploadID})
		if err != nil {
			return err
		}
		if u.JobID != j.ID || u.State != "sealing" {
			return ErrTrainingConflict
		}
		u.State = "complete"
		u.CompletedAt = trainingTime(s.now())
		_, err = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: ws, ID: u.ID, State: u.State, BackendUploadID: u.BackendUploadID, CompletedAt: u.CompletedAt})
		if err != nil {
			return err
		}
		return nil
	})
	return receipt, e
}

func (s *TrainingService) scheduleTrainingCleanup(ctx context.Context, ws pgtype.UUID, u db.TrainingArtifactUpload) error {
	if s.TxStarter == nil {
		return errors.New("training cleanup unavailable")
	}
	tx, e := s.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	if e = q.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: u.ID, WorkspaceID: ws, StoreID: u.StoreID, ObjectKey: u.ObjectKey, BackendUploadID: u.BackendUploadID, NotBefore: trainingTime(s.now().Add(30 * 24 * time.Hour))}); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func jsonUnmarshalTraining(raw []byte, out any) error { return json.Unmarshal(raw, out) }

func (s *TrainingService) OpenDatasetFile(ctx context.Context, ws, jobID, fileID pgtype.UUID, token string, span *assetstore.ByteRange) (io.ReadCloser, int64, error) {
	if s.Store == nil {
		return nil, 0, ErrTrainingInvalid
	}
	j, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: jobID})
	if e != nil {
		return nil, 0, e
	}
	if subtle.ConstantTimeCompare([]byte(j.ExecutionTokenHash), []byte(trainingTokenHash(token))) != 1 || !j.ExecutionTokenExpiresAt.Valid || !j.ExecutionTokenExpiresAt.Time.After(s.now()) || !trainingActive(j.Status) {
		return nil, 0, ErrTrainingUnauthorized
	}
	file, e := s.Queries.GetActiveTrainingDatasetFile(ctx, db.GetActiveTrainingDatasetFileParams{WorkspaceID: ws, AssetID: j.DatasetAssetID, VersionID: j.DatasetVersionID, ID: fileID})
	if e != nil {
		return nil, 0, e
	}
	if file.StoreID != s.Store.ID() {
		return nil, 0, ErrTrainingDatasetIneligible
	}
	body, e := s.Store.Open(ctx, file.ObjectKey, span)
	return body, file.SizeBytes.Int64, e
}

func (s *TrainingService) DatasetManifest(ctx context.Context, ws, jobID pgtype.UUID, token string) (TrainingDatasetManifest, error) {
	if s.Store == nil {
		return TrainingDatasetManifest{}, ErrTrainingInvalid
	}
	j, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: jobID})
	if e != nil {
		return TrainingDatasetManifest{}, e
	}
	if subtle.ConstantTimeCompare([]byte(j.ExecutionTokenHash), []byte(trainingTokenHash(token))) != 1 || !j.ExecutionTokenExpiresAt.Valid || !j.ExecutionTokenExpiresAt.Time.After(s.now()) || !trainingActive(j.Status) {
		return TrainingDatasetManifest{}, ErrTrainingUnauthorized
	}
	v, e := s.Queries.GetTrainingDatasetVersion(ctx, db.GetTrainingDatasetVersionParams{WorkspaceID: ws, ID: j.DatasetVersionID})
	if e != nil {
		return TrainingDatasetManifest{}, e
	}
	files, e := s.Queries.ListTrainingDatasetFiles(ctx, db.ListTrainingDatasetFilesParams{WorkspaceID: ws, AssetID: j.DatasetAssetID, VersionID: j.DatasetVersionID})
	if e != nil {
		return TrainingDatasetManifest{}, e
	}
	receipts, e := s.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: j.DatasetAssetID, VersionID: j.DatasetVersionID})
	if e != nil {
		return TrainingDatasetManifest{}, e
	}
	var metadata AssetMetadata
	_ = json.Unmarshal(v.Metadata, &metadata)
	var recipe CanonicalTrainingRecipe
	if json.Unmarshal(j.Recipe, &recipe) != nil {
		return TrainingDatasetManifest{}, ErrTrainingArtifactInvalid
	}
	out := TrainingDatasetManifest{AssetID: j.DatasetAssetID, VersionID: j.DatasetVersionID, ManifestDigest: j.DatasetManifestDigest, Classes: metadata.Classes, Files: []TrainingManifestFile{}}
	for _, f := range files {
		for _, r := range receipts {
			if r.FileID == f.ID && r.StoreID == s.Store.ID() {
				candidate := TrainingManifestFile{FileID: f.ID, RelativePath: path.Clean(f.RelativePath), Size: f.SizeBytes.Int64, SHA256: f.Sha256.String, Role: f.Role, StoreID: r.StoreID, ObjectKey: r.ObjectKey}
				if isYOLOTrainingFile(candidate) {
					out.Files = append(out.Files, candidate)
				}
			}
		}
	}
	out.Files, out.SplitManifestDigest = splitTrainingManifest(out.ManifestDigest, recipe.Split, out.Files)
	if err := decorateTrainingManifest(&out); err != nil {
		return TrainingDatasetManifest{}, err
	}
	var result struct {
		SplitManifestDigest string `json:"split_manifest_digest"`
	}
	if json.Unmarshal(j.Result, &result) != nil || result.SplitManifestDigest != out.SplitManifestDigest {
		return TrainingDatasetManifest{}, ErrTrainingArtifactInvalid
	}
	return out, nil
}

var _ = pgx.ErrNoRows
