package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inference"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/pkg/annotation"
	"github.com/multica-ai/multica/server/pkg/dataprocess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	DataJobTypeMerge            = "merge"
	DataJobTypeAugment          = "augment"
	DataJobTypeExtractFrames    = "extract_frames"
	DataJobTypeClean            = "clean"
	DataJobTypeModelPreannotate = "model_preannotate"

	DataJobStatusProposed  = "proposed"
	DataJobStatusQueued    = "queued"
	DataJobStatusRunning   = "running"
	DataJobStatusSucceeded = "succeeded"
	DataJobStatusFailed    = "failed"
	DataJobStatusCancelled = "cancelled"
	DataJobStatusDismissed = "dismissed"
)

// DataProcessingService executes asynchronous dataset processing and model
// pre-annotation jobs with bounded concurrency inside the main backend container (D2).
type DataProcessingService struct {
	Queries         *db.Queries
	TxStarter       txStarter
	AssetTransfers  *AssetTransferService
	AttachmentStore storage.Storage
	Inference       inference.Executor
	Bus             *events.Bus
	LocalRoots      []string
	WorkerCount     int

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	wakeCh  chan struct{}
}

type txStarter interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func NewDataProcessingService(
	q *db.Queries,
	tx txStarter,
	transfers *AssetTransferService,
	attStore storage.Storage,
	infer inference.Executor,
	bus *events.Bus,
) *DataProcessingService {
	workers := 2
	if raw := strings.TrimSpace(os.Getenv("DATA_PROCESS_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 8 {
			workers = n
		}
	}
	return &DataProcessingService{
		Queries:         q,
		TxStarter:       tx,
		AssetTransfers:  transfers,
		AttachmentStore: attStore,
		Inference:       infer,
		Bus:             bus,
		LocalRoots:      dataprocess.ParseLocalRoots(os.Getenv("DATA_IMPORT_LOCAL_ROOTS")),
		WorkerCount:     workers,
		cancels:         make(map[string]context.CancelFunc),
		wakeCh:          make(chan struct{}, 16),
	}
}

// Start marks any orphaned running jobs from a previous crash as failed and spawns
// bounded background worker goroutines until ctx is cancelled.
func (s *DataProcessingService) Start(ctx context.Context) {
	if s == nil || s.Queries == nil {
		return
	}
	if err := s.Queries.FailOrphanRunningDatasetProcessingJobs(ctx); err != nil {
		slog.Warn("data_processing: failed to clear orphan running jobs", "error", err)
	}
	n := s.WorkerCount
	if n <= 0 {
		n = 2
	}
	for i := 0; i < n; i++ {
		go s.workerLoop(ctx, i+1)
	}
}

// Wake notifies idle workers immediately when a job transitions into queued.
func (s *DataProcessingService) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// CancelRunning cancels an actively running job's context if owned by this node.
func (s *DataProcessingService) CancelRunning(jobID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancels[jobID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *DataProcessingService) registerCancel(jobID string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.cancels[jobID] = cancel
	s.mu.Unlock()
}

func (s *DataProcessingService) unregisterCancel(jobID string) {
	s.mu.Lock()
	delete(s.cancels, jobID)
	s.mu.Unlock()
}

func (s *DataProcessingService) workerLoop(ctx context.Context, workerID int) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		job, err := s.Queries.ClaimNextDatasetProcessingJob(ctx)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				slog.Error("data_processing: claim next job failed", "worker", workerID, "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-s.wakeCh:
			case <-ticker.C:
			}
			continue
		}
		s.executeJob(ctx, job)
	}
}

func (s *DataProcessingService) broadcastJob(job db.DatasetProcessingJob) {
	if s == nil || s.Bus == nil {
		return
	}
	wsID := uuidToStr(job.WorkspaceID)
	s.Bus.Publish(events.Event{
		Type:          protocol.EventDataJobUpdated,
		WorkspaceID:   wsID,
		ActorType:     "system",
		ChatSessionID: uuidToStr(job.ChatSessionID),
		Payload:       FormatDatasetProcessingJob(job),
	})
}

func (s *DataProcessingService) reportProgress(ctx context.Context, job db.DatasetProcessingJob, current, total int, stage string) {
	_ = s.Queries.UpdateDatasetProcessingJobProgress(ctx, db.UpdateDatasetProcessingJobProgressParams{
		WorkspaceID:     job.WorkspaceID,
		ID:              job.ID,
		ProgressCurrent: int32(current),
		ProgressTotal:   int32(total),
		ProgressStage:   stage,
	})
	job.ProgressCurrent = int32(current)
	job.ProgressTotal = int32(total)
	job.ProgressStage = stage
	s.broadcastJob(job)
}

func (s *DataProcessingService) executeJob(parentCtx context.Context, job db.DatasetProcessingJob) {
	jobID := uuidToStr(job.ID)
	jobCtx, cancel := context.WithTimeout(parentCtx, 45*time.Minute)
	s.registerCancel(jobID, cancel)
	defer func() {
		s.unregisterCancel(jobID)
		cancel()
	}()

	s.broadcastJob(job)
	var (
		resAssetID   pgtype.UUID
		resVersionID pgtype.UUID
		totalCount   int
		reportObj    any
		execErr      error
	)
	switch job.JobType {
	case DataJobTypeMerge:
		resAssetID, resVersionID, totalCount, reportObj, execErr = s.runMergeJob(jobCtx, job)
	case DataJobTypeAugment:
		resAssetID, resVersionID, totalCount, reportObj, execErr = s.runAugmentJob(jobCtx, job)
	case DataJobTypeExtractFrames:
		resAssetID, resVersionID, totalCount, reportObj, execErr = s.runExtractFramesJob(jobCtx, job)
	case DataJobTypeClean:
		resAssetID, resVersionID, totalCount, reportObj, execErr = s.runCleanJob(jobCtx, job)
	case DataJobTypeModelPreannotate:
		totalCount, reportObj, execErr = s.runModelPreannotateJob(jobCtx, job)
	default:
		execErr = fmt.Errorf("unsupported job_type %q", job.JobType)
	}

	if errors.Is(jobCtx.Err(), context.Canceled) {
		if latest, err := s.Queries.GetDatasetProcessingJob(context.Background(), db.GetDatasetProcessingJobParams{
			WorkspaceID: job.WorkspaceID, ID: job.ID,
		}); err == nil {
			s.broadcastJob(latest)
		}
		return
	}

	reportJSON, _ := json.Marshal(reportObj)
	if len(reportJSON) == 0 || string(reportJSON) == "null" {
		reportJSON = []byte("{}")
	}

	if execErr != nil {
		slog.Error("data_processing: job failed", "job_id", jobID, "job_type", job.JobType, "error", execErr)
		failed, err := s.Queries.FailDatasetProcessingJob(context.Background(), db.FailDatasetProcessingJobParams{
			WorkspaceID:  job.WorkspaceID,
			ID:           job.ID,
			ErrorMessage: execErr.Error(),
			Report:       reportJSON,
		})
		if err == nil {
			s.broadcastJob(failed)
		}
		return
	}

	completed, err := s.Queries.CompleteDatasetProcessingJob(context.Background(), db.CompleteDatasetProcessingJobParams{
		WorkspaceID:     job.WorkspaceID,
		ID:              job.ID,
		ResultAssetID:   resAssetID,
		ResultVersionID: resVersionID,
		ProgressCurrent: int32(totalCount),
		ProgressTotal:   int32(totalCount),
		Report:          reportJSON,
	})
	if err == nil {
		s.broadcastJob(completed)
		if resAssetID.Valid && s.Bus != nil {
			assetPayload := map[string]any{
				"asset_id":   uuidToStr(resAssetID),
				"version_id": uuidToStr(resVersionID),
				"action":     "data_job_" + job.JobType,
			}
			if job.IssueID.Valid {
				assetPayload["issue_id"] = uuidToStr(job.IssueID)
			}
			s.Bus.Publish(events.Event{
				Type:        protocol.EventAssetChanged,
				WorkspaceID: uuidToStr(job.WorkspaceID),
				ActorType:   "system",
				Payload:     assetPayload,
			})
		}
	}
}

// FormatDatasetProcessingJob formats a DB row for REST and WebSocket JSON payloads.
func FormatDatasetProcessingJob(row db.DatasetProcessingJob) map[string]any {
	decodeRaw := func(raw []byte) any {
		if len(raw) == 0 {
			return map[string]any{}
		}
		var out any
		if json.Unmarshal(raw, &out) == nil {
			return out
		}
		return map[string]any{}
	}
	res := map[string]any{
		"id":                      uuidToStr(row.ID),
		"workspace_id":            uuidToStr(row.WorkspaceID),
		"job_type":                row.JobType,
		"status":                  row.Status,
		"title":                   row.Title,
		"source_refs":             decodeRaw(row.SourceRefs),
		"params":                  decodeRaw(row.Params),
		"preview_summary":         decodeRaw(row.PreviewSummary),
		"suggested_name":          row.SuggestedName,
		"suggested_version_label": row.SuggestedVersionLabel,
		"progress_current":        row.ProgressCurrent,
		"progress_total":          row.ProgressTotal,
		"progress_stage":          row.ProgressStage,
		"report":                  decodeRaw(row.Report),
		"error_message":           row.ErrorMessage,
		"created_by":              uuidToStr(row.CreatedBy),
		"created_by_type":         row.CreatedByType,
		"created_at":              row.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":              row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
	if row.ProjectID.Valid {
		res["project_id"] = uuidToStr(row.ProjectID)
	}
	if row.ChatSessionID.Valid {
		res["chat_session_id"] = uuidToStr(row.ChatSessionID)
	}
	if row.IssueID.Valid {
		res["issue_id"] = uuidToStr(row.IssueID)
	}
	if row.TargetAssetID.Valid {
		res["target_asset_id"] = uuidToStr(row.TargetAssetID)
	}
	if row.TargetAnnotationTaskID.Valid {
		res["target_annotation_task_id"] = uuidToStr(row.TargetAnnotationTaskID)
	}
	if row.ResultAssetID.Valid {
		res["result_asset_id"] = uuidToStr(row.ResultAssetID)
	}
	if row.ResultVersionID.Valid {
		res["result_version_id"] = uuidToStr(row.ResultVersionID)
	}
	if row.ConfirmedBy.Valid {
		res["confirmed_by"] = uuidToStr(row.ConfirmedBy)
	}
	if row.ConfirmedAt.Valid {
		res["confirmed_at"] = row.ConfirmedAt.Time.UTC().Format(time.RFC3339)
	}
	if row.StartedAt.Valid {
		res["started_at"] = row.StartedAt.Time.UTC().Format(time.RFC3339)
	}
	if row.FinishedAt.Valid {
		res["finished_at"] = row.FinishedAt.Time.UTC().Format(time.RFC3339)
	}
	return res
}

func uuidToStr(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func parseUUIDStrict(s string) (pgtype.UUID, error) {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: u, Valid: true}, nil
}

// ---------------------------------------------------------------------------
// Shared managed-asset helpers (read COCO, zero-copy & new-file publishing)
// ---------------------------------------------------------------------------

type versionFileEntry struct {
	row db.ListAssetVersionFilesWithReceiptsRow
}

func isImageAssetFile(row db.ListAssetVersionFilesWithReceiptsRow) bool {
	if row.Role == "annotations" || row.Role == "masks" || row.Role == "docs" || row.Role == "receipt" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(row.ContentType), "image/") {
		return true
	}
	return dataprocess.IsAllowedImagePath(row.RelativePath)
}

func isCocoFile(row db.ListAssetVersionFilesWithReceiptsRow) bool {
	p := strings.ToLower(row.RelativePath)
	return (row.Role == "annotations" || strings.HasSuffix(p, ".json")) &&
		(strings.Contains(p, "coco") || strings.Contains(p, "instances_default"))
}

func (s *DataProcessingService) readManagedObject(ctx context.Context, objectKey string, maxBytes int64) ([]byte, error) {
	rc, err := s.AssetTransfers.OpenBytes(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if maxBytes > 0 {
		return io.ReadAll(io.LimitReader(rc, maxBytes))
	}
	return io.ReadAll(rc)
}

func (s *DataProcessingService) loadVersionCocoDoc(ctx context.Context, files []db.ListAssetVersionFilesWithReceiptsRow) (*annotation.CocoDoc, error) {
	for _, f := range files {
		if !isCocoFile(f) || !f.ObjectKey.Valid {
			continue
		}
		raw, err := s.readManagedObject(ctx, f.ObjectKey.String, 128<<20)
		if err != nil {
			return nil, err
		}
		doc, err := annotation.ParseCocoDoc(raw)
		if err != nil {
			return nil, fmt.Errorf("parse coco %s: %w", f.RelativePath, err)
		}
		return &doc, nil
	}
	return nil, nil
}

type stagedObject struct {
	fileID      pgtype.UUID
	cleanupID   pgtype.UUID
	relPath     string
	role        string
	contentType string
	storeID     string
	objectKey   string
	size        int64
	sha256      string
	width       int32
	height      int32
}

type linkedReceiptFile struct {
	relPath     string
	role        string
	contentType string
	storeID     string
	objectKey   string
	size        int64
	sha256      string
	width       int32
	height      int32
}

func (s *DataProcessingService) stageNewObject(
	ctx context.Context,
	ws pgtype.UUID,
	jobID string,
	relPath, role, contentType string,
	data []byte,
	width, height int,
) (stagedObject, error) {
	if s.AssetTransfers == nil || s.AssetTransfers.Bytes == nil {
		return stagedObject{}, ErrAssetStorageDisabled
	}
	fileID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	cleanupID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	key := fmt.Sprintf("ws/%s/dataprocess/%s/%s%s", uuidToStr(ws), jobID, uuidToStr(fileID), strings.ToLower(path.Ext(relPath)))

	// Register cleanup intent before writing bytes so any failure/cancel never leaks orphans.
	if err := s.Queries.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{
		ID:          cleanupID,
		WorkspaceID: ws,
		StoreID:     s.AssetTransfers.Bytes.ID(),
		ObjectKey:   key,
		NotBefore:   pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}); err != nil {
		return stagedObject{}, fmt.Errorf("schedule cleanup intent: %w", err)
	}
	receipt, err := s.AssetTransfers.StoreBytes(ctx, key, data)
	if err != nil {
		return stagedObject{}, fmt.Errorf("store object %s: %w", relPath, err)
	}
	return stagedObject{
		fileID:      fileID,
		cleanupID:   cleanupID,
		relPath:     relPath,
		role:        role,
		contentType: contentType,
		storeID:     receipt.StoreID,
		objectKey:   receipt.Key,
		size:        receipt.Size,
		sha256:      receipt.SHA256,
		width:       int32(width),
		height:      int32(height),
	}, nil
}

type publishDatasetVersionInput struct {
	WorkspaceID    pgtype.UUID
	ProjectID      pgtype.UUID
	IssueID        pgtype.UUID
	ActorID        pgtype.UUID
	TargetAssetID  pgtype.UUID // if invalid, creates a new dataset asset
	AssetName      string
	AssetDesc      string
	VersionLabel   string
	SourceSummary  string
	ReviewStatus   string // pending | approved
	Metadata       map[string]any
	SourceVersions []pgtype.UUID
	LinkedFiles    []linkedReceiptFile
	StagedFiles    []stagedObject
}

func normalizeDataProcessingReviewStatus(status string) string {
	if status == "approved" {
		return "approved"
	}
	return "pending"
}

func (s *DataProcessingService) publishDatasetVersion(ctx context.Context, in publishDatasetVersionInput) (pgtype.UUID, pgtype.UUID, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)

	assetID := in.TargetAssetID
	if !assetID.Valid {
		name := strings.TrimSpace(in.AssetName)
		if name == "" {
			name = "Processed Dataset " + time.Now().UTC().Format("20060102-1504")
		}
		assetID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := q.CreateAsset(ctx, db.CreateAssetParams{
			ID:          assetID,
			WorkspaceID: in.WorkspaceID,
			Kind:        "dataset",
			Name:        name,
			Description: in.AssetDesc,
			ProjectID:   in.ProjectID,
			OwnerID:     in.ActorID,
			Tags:        []string{"processed"},
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create dataset asset: %w", err)
		}
	}

	label := strings.TrimSpace(in.VersionLabel)
	if label == "" {
		label = "v-" + time.Now().UTC().Format("20060102-150405")
	}
	metaRaw, _ := json.Marshal(in.Metadata)
	if len(metaRaw) == 0 {
		metaRaw = []byte("{}")
	}
	versionID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	createdVersion, err := q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
		ID:            versionID,
		WorkspaceID:   in.WorkspaceID,
		AssetID:       assetID,
		Label:         label,
		Metadata:      metaRaw,
		SourceSummary: in.SourceSummary,
		CreatedBy:     in.ActorID,
	})
	if err != nil {
		// Retry once with unique suffix if label collided.
		label = fmt.Sprintf("%s-%s", label, uuid.New().String()[:6])
		createdVersion, err = q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
			ID:            versionID,
			WorkspaceID:   in.WorkspaceID,
			AssetID:       assetID,
			Label:         label,
			Metadata:      metaRaw,
			SourceSummary: in.SourceSummary,
			CreatedBy:     in.ActorID,
		})
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create asset version: %w", err)
		}
	}

	// Zero-copy linked files (reusing existing verified objects).
	for _, lf := range in.LinkedFiles {
		fid := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if err := q.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID:           fid,
			WorkspaceID:  in.WorkspaceID,
			AssetID:      assetID,
			VersionID:    versionID,
			RelativePath: lf.relPath,
			Role:         lf.role,
			SizeBytes:    pgtype.Int8{Int64: lf.size, Valid: true},
			Sha256:       pgtype.Text{String: lf.sha256, Valid: true},
			ContentType:  lf.contentType,
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create linked file %s: %w", lf.relPath, err)
		}
		if _, err := q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: in.WorkspaceID,
			AssetID:     assetID,
			VersionID:   versionID,
			FileID:      fid,
			StoreID:     lf.storeID,
			ObjectKey:   lf.objectKey,
			SizeBytes:   lf.size,
			Sha256:      lf.sha256,
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create linked receipt %s: %w", lf.relPath, err)
		}
		if err := q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
			WorkspaceID: in.WorkspaceID,
			ID:          fid,
			SizeBytes:   pgtype.Int8{Int64: lf.size, Valid: true},
			Sha256:      pgtype.Text{String: lf.sha256, Valid: true},
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("verify linked file %s: %w", lf.relPath, err)
		}
	}

	// Newly staged files + settle cleanup intents in the same transaction.
	cleanupIDs := make([]pgtype.UUID, 0, len(in.StagedFiles))
	for _, sf := range in.StagedFiles {
		if err := q.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID:           sf.fileID,
			WorkspaceID:  in.WorkspaceID,
			AssetID:      assetID,
			VersionID:    versionID,
			RelativePath: sf.relPath,
			Role:         sf.role,
			SizeBytes:    pgtype.Int8{Int64: sf.size, Valid: true},
			Sha256:       pgtype.Text{String: sf.sha256, Valid: true},
			ContentType:  sf.contentType,
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create staged file %s: %w", sf.relPath, err)
		}
		if _, err := q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: in.WorkspaceID,
			AssetID:     assetID,
			VersionID:   versionID,
			FileID:      sf.fileID,
			StoreID:     sf.storeID,
			ObjectKey:   sf.objectKey,
			SizeBytes:   sf.size,
			Sha256:      sf.sha256,
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create staged receipt %s: %w", sf.relPath, err)
		}
		if err := q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
			WorkspaceID: in.WorkspaceID,
			ID:          sf.fileID,
			SizeBytes:   pgtype.Int8{Int64: sf.size, Valid: true},
			Sha256:      pgtype.Text{String: sf.sha256, Valid: true},
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("verify staged file %s: %w", sf.relPath, err)
		}
		cleanupIDs = append(cleanupIDs, sf.cleanupID)
	}

	if len(cleanupIDs) > 0 {
		settled, err := q.CompleteAssetCleanupIntents(ctx, db.CompleteAssetCleanupIntentsParams{
			WorkspaceID: in.WorkspaceID,
			Ids:         cleanupIDs,
		})
		if err != nil || settled != int64(len(cleanupIDs)) {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("failed to settle cleanup intents (%d/%d): %w", settled, len(cleanupIDs), err)
		}
	}

	// Record derived_from lineage for every source version.
	seenSrc := map[string]bool{}
	for _, sv := range in.SourceVersions {
		if !sv.Valid {
			continue
		}
		k := uuidToStr(sv)
		if seenSrc[k] {
			continue
		}
		seenSrc[k] = true
		if err := q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{
			ID:              pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:     in.WorkspaceID,
			AssetID:         assetID,
			VersionID:       versionID,
			SourceVersionID: sv,
			Kind:            "derived_from",
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("create lineage relation: %w", err)
		}
	}

	verified, err := RefreshAssetManifest(ctx, q, createdVersion)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("refresh manifest: %w", err)
	}
	reviewStatus := normalizeDataProcessingReviewStatus(in.ReviewStatus)
	if _, err := q.MarkAssetVersionPublishedWithReview(ctx, db.MarkAssetVersionPublishedWithReviewParams{
		WorkspaceID:    in.WorkspaceID,
		AssetID:        assetID,
		ID:             versionID,
		ManifestDigest: verified.ManifestDigest,
		ReviewStatus:   reviewStatus,
	}); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("mark published: %w", err)
	}
	if in.IssueID.Valid {
		if err := q.InsertAssetIssueLocation(ctx, db.InsertAssetIssueLocationParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: in.WorkspaceID,
			AssetID:     assetID,
			VersionID:   versionID,
			ReferenceID: in.IssueID,
			Description: "output:data_processing",
		}); err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, fmt.Errorf("insert output issue location: %w", err)
		}
	}

	_ = q.TouchAsset(ctx, db.TouchAssetParams{WorkspaceID: in.WorkspaceID, ID: assetID})
	_ = q.CreateAssetAudit(ctx, db.CreateAssetAuditParams{
		ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID: in.WorkspaceID,
		AssetID:     assetID,
		VersionID:   versionID,
		ActorID:     in.ActorID,
		Action:      "publish",
		Revision:    pgtype.Int8{Int64: verified.Revision + 1, Valid: true},
	})

	if err := tx.Commit(ctx); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	return assetID, versionID, nil
}

// ---------------------------------------------------------------------------
// 1. Dataset Merge
// ---------------------------------------------------------------------------

type SourceVersionRef struct {
	AssetID   string `json:"asset_id"`
	VersionID string `json:"version_id"`
	Alias     string `json:"alias,omitempty"`
}

func (s *DataProcessingService) PreviewMerge(ctx context.Context, ws pgtype.UUID, sources []SourceVersionRef, opts dataprocess.MergeOptions) (dataprocess.MergePlanResult, []db.ListAssetVersionFilesWithReceiptsRow, error) {
	if len(sources) < 2 {
		return dataprocess.MergePlanResult{}, nil, errors.New("at least 2 source dataset versions are required")
	}
	dsList := make([]dataprocess.MergeSourceDataset, 0, len(sources))
	allFiles := make([]db.ListAssetVersionFilesWithReceiptsRow, 0)
	for i, ref := range sources {
		aID, err := parseUUIDStrict(ref.AssetID)
		if err != nil {
			return dataprocess.MergePlanResult{}, nil, fmt.Errorf("invalid sources[%d].asset_id", i)
		}
		vID, err := parseUUIDStrict(ref.VersionID)
		if err != nil {
			return dataprocess.MergePlanResult{}, nil, fmt.Errorf("invalid sources[%d].version_id", i)
		}
		asset, err := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: aID})
		if err != nil || asset.Kind != "dataset" {
			return dataprocess.MergePlanResult{}, nil, fmt.Errorf("dataset asset %s not found", ref.AssetID)
		}
		files, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
			WorkspaceID: ws, AssetID: aID, VersionID: vID,
		})
		if err != nil {
			return dataprocess.MergePlanResult{}, nil, err
		}
		allFiles = append(allFiles, files...)
		alias := ref.Alias
		if strings.TrimSpace(alias) == "" {
			alias = asset.Name
		}
		imgs := make([]dataprocess.MergeSourceImage, 0, len(files))
		for _, f := range files {
			if !isImageAssetFile(f) || !f.ObjectKey.Valid {
				continue
			}
			imgs = append(imgs, dataprocess.MergeSourceImage{
				SourceIdx:    i,
				SourceAlias:  alias,
				FileID:       uuidToStr(f.ID),
				RelativePath: f.RelativePath,
				SHA256:       f.ReceiptSha256.String,
				SizeBytes:    f.ReceiptSizeBytes.Int64,
				Width:        int(f.MediaWidth.Int32),
				Height:       int(f.MediaHeight.Int32),
				ContentType:  f.ContentType,
			})
		}
		cocoDoc, _ := s.loadVersionCocoDoc(ctx, files)
		dsList = append(dsList, dataprocess.MergeSourceDataset{
			AssetID:   ref.AssetID,
			VersionID: ref.VersionID,
			Alias:     alias,
			Images:    imgs,
			Coco:      cocoDoc,
		})
	}
	plan, err := dataprocess.PlanDatasetMerge(dsList, opts)
	return plan, allFiles, err
}

func (s *DataProcessingService) runMergeJob(ctx context.Context, job db.DatasetProcessingJob) (pgtype.UUID, pgtype.UUID, int, any, error) {
	var srcPayload struct {
		Sources []SourceVersionRef `json:"sources"`
	}
	if err := json.Unmarshal(job.SourceRefs, &srcPayload); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("invalid merge source_refs: %w", err)
	}
	var opts dataprocess.MergeOptions
	_ = json.Unmarshal(job.Params, &opts)

	s.reportProgress(ctx, job, 0, 100, "planning_merge")
	plan, allFiles, err := s.PreviewMerge(ctx, job.WorkspaceID, srcPayload.Sources, opts)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	fileByID := make(map[string]db.ListAssetVersionFilesWithReceiptsRow, len(allFiles))
	for _, f := range allFiles {
		fileByID[uuidToStr(f.ID)] = f
	}

	s.reportProgress(ctx, job, 30, 100, "linking_images")
	linked := make([]linkedReceiptFile, 0, len(plan.Images))
	for _, img := range plan.Images {
		f, ok := fileByID[img.SourceFileID]
		if !ok || !f.ObjectKey.Valid {
			continue
		}
		linked = append(linked, linkedReceiptFile{
			relPath:     img.FinalPath,
			role:        f.Role,
			contentType: f.ContentType,
			storeID:     f.StoreID.String,
			objectKey:   f.ObjectKey.String,
			size:        f.ReceiptSizeBytes.Int64,
			sha256:      f.ReceiptSha256.String,
			width:       f.MediaWidth.Int32,
			height:      f.MediaHeight.Int32,
		})
	}

	var staged []stagedObject
	if plan.Coco != nil {
		s.reportProgress(ctx, job, 65, 100, "writing_coco")
		cocoRaw, err := json.MarshalIndent(plan.Coco, "", "  ")
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("marshal merged coco: %w", err)
		}
		so, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "annotations/instances_default.json", "annotations", "application/json", cocoRaw, 0, 0)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
		}
		staged = append(staged, so)
	}

	report := map[string]any{
		"total_source_images": plan.TotalSourceImages,
		"output_images":       plan.OutputImages,
		"deduped_images":      plan.DedupedImages,
		"path_conflicts":      plan.PathConflicts,
		"merged_categories":   plan.MergedCategories,
		"total_annotations":   plan.TotalAnnotations,
		"unannotated_sources": plan.UnannotatedSources,
		"dedup_samples":       plan.DedupSamples,
	}
	reportRaw, _ := json.MarshalIndent(report, "", "  ")
	if repObj, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "reports/MERGE_REPORT.json", "docs", "application/json", reportRaw, 0, 0); err == nil {
		staged = append(staged, repObj)
	}

	srcVersionIDs := make([]pgtype.UUID, 0, len(srcPayload.Sources))
	for _, ref := range srcPayload.Sources {
		if id, err := parseUUIDStrict(ref.VersionID); err == nil {
			srcVersionIDs = append(srcVersionIDs, id)
		}
	}

	s.reportProgress(ctx, job, 90, 100, "publishing_version")
	actor := job.ConfirmedBy
	if !actor.Valid {
		actor = job.CreatedBy
	}
	assetID, versionID, err := s.publishDatasetVersion(ctx, publishDatasetVersionInput{
		WorkspaceID:   job.WorkspaceID,
		ProjectID:     job.ProjectID,
		IssueID:       job.IssueID,
		ActorID:       actor,
		TargetAssetID: job.TargetAssetID,
		AssetName:     job.SuggestedName,
		AssetDesc:     fmt.Sprintf("合并自 %d 个数据集版本，共 %d 张图片", len(srcPayload.Sources), plan.OutputImages),
		VersionLabel:  job.SuggestedVersionLabel,
		SourceSummary: fmt.Sprintf("dataset_merge (%d sources -> %d images, %d deduped)", len(srcPayload.Sources), plan.OutputImages, plan.DedupedImages),
		ReviewStatus:  "pending",
		Metadata: map[string]any{
			"format":      "coco",
			"source_job":  uuidToStr(job.ID),
			"job_type":    DataJobTypeMerge,
			"image_count": plan.OutputImages,
			"classes":     plan.MergedCategories,
		},
		SourceVersions: srcVersionIDs,
		LinkedFiles:    linked,
		StagedFiles:    staged,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, report, err
	}
	return assetID, versionID, plan.OutputImages, report, nil
}

// ---------------------------------------------------------------------------
// 2. Data Augmentation (Lossless Orthogonal + Photometric, Multiplier Cap)
// ---------------------------------------------------------------------------

func (s *DataProcessingService) runAugmentJob(ctx context.Context, job db.DatasetProcessingJob) (pgtype.UUID, pgtype.UUID, int, any, error) {
	var srcRef struct {
		AssetID   string `json:"asset_id"`
		VersionID string `json:"version_id"`
	}
	if err := json.Unmarshal(job.SourceRefs, &srcRef); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("invalid augment source_refs: %w", err)
	}
	srcAssetID, err := parseUUIDStrict(srcRef.AssetID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, errors.New("invalid source asset_id")
	}
	srcVersionID, err := parseUUIDStrict(srcRef.VersionID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, errors.New("invalid source version_id")
	}
	srcVersion, err := s.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{
		WorkspaceID: job.WorkspaceID, AssetID: srcAssetID, ID: srcVersionID,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("source version not found: %w", err)
	}

	files, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
		WorkspaceID: job.WorkspaceID, AssetID: srcAssetID, VersionID: srcVersionID,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	images := make([]db.ListAssetVersionFilesWithReceiptsRow, 0, len(files))
	fileByRel := make(map[string]db.ListAssetVersionFilesWithReceiptsRow, len(files))
	for _, f := range files {
		fileByRel[annotation.CleanRelativePath(f.RelativePath)] = f
		if isImageAssetFile(f) && f.ObjectKey.Valid {
			images = append(images, f)
		}
	}

	var rawParams dataprocess.AugmentParams
	_ = json.Unmarshal(job.Params, &rawParams)
	params, err := dataprocess.NormalizeAugmentParams(rawParams, len(images))
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}

	hashes := make([]string, len(images))
	for i, img := range images {
		hashes[i] = img.ReceiptSha256.String
		if hashes[i] == "" {
			hashes[i] = img.RelativePath
		}
	}
	plan := dataprocess.PlanAugmentations(params, hashes)
	cocoDoc, _ := s.loadVersionCocoDoc(ctx, files)

	// Index original COCO images & annotations by clean relative path.
	origCocoImgByPath := map[string]annotation.CocoImage{}
	origAnnsByImgID := map[int][]annotation.CocoAnnotation{}
	if cocoDoc != nil {
		for _, ci := range cocoDoc.Images {
			origCocoImgByPath[annotation.CleanRelativePath(ci.FileName)] = ci
		}
		origAnnsByImgID = annotation.GroupAnnotationsByImage(*cocoDoc)
	}

	var outCoco *annotation.CocoDoc
	if cocoDoc != nil {
		outCoco = &annotation.CocoDoc{
			Info: annotation.CocoInfo{
				Description: fmt.Sprintf("Augmented %.2fx from %s", params.Multiplier, srcVersion.Label),
				Version:     "1.0",
			},
			Categories:  slices.Clone(cocoDoc.Categories),
			Images:      make([]annotation.CocoImage, 0, len(images)+len(plan)),
			Annotations: make([]annotation.CocoAnnotation, 0, len(cocoDoc.Annotations)*2),
		}
	}

	linked := make([]linkedReceiptFile, 0, len(images))
	staged := make([]stagedObject, 0, len(plan)+4)
	nextCocoImgID := 1
	nextCocoAnnID := 1

	// Step A: include originals via zero-copy receipt reuse when requested.
	if params.IncludeOriginals {
		for _, f := range images {
			linked = append(linked, linkedReceiptFile{
				relPath:     f.RelativePath,
				role:        f.Role,
				contentType: f.ContentType,
				storeID:     f.StoreID.String,
				objectKey:   f.ObjectKey.String,
				size:        f.ReceiptSizeBytes.Int64,
				sha256:      f.ReceiptSha256.String,
				width:       f.MediaWidth.Int32,
				height:      f.MediaHeight.Int32,
			})
			if outCoco != nil {
				clean := annotation.CleanRelativePath(f.RelativePath)
				ci, hasCI := origCocoImgByPath[clean]
				w, h := int(f.MediaWidth.Int32), int(f.MediaHeight.Int32)
				if hasCI && ci.Width > 0 {
					w, h = ci.Width, ci.Height
				}
				newImgID := nextCocoImgID
				nextCocoImgID++
				outCoco.Images = append(outCoco.Images, annotation.CocoImage{
					ID: newImgID, FileName: f.RelativePath, Width: w, Height: h,
				})
				if hasCI {
					for _, ann := range origAnnsByImgID[ci.ID] {
						cp := ann
						cp.ID = nextCocoAnnID
						nextCocoAnnID++
						cp.ImageID = newImgID
						outCoco.Annotations = append(outCoco.Annotations, cp)
					}
				}
			}
		}
		// Copy original png_ref mask files zero-copy as well if present.
		for _, f := range files {
			if f.Role == "masks" && f.ObjectKey.Valid {
				linked = append(linked, linkedReceiptFile{
					relPath:     f.RelativePath,
					role:        f.Role,
					contentType: f.ContentType,
					storeID:     f.StoreID.String,
					objectKey:   f.ObjectKey.String,
					size:        f.ReceiptSizeBytes.Int64,
					sha256:      f.ReceiptSha256.String,
				})
			}
		}
	}

	// Step B: generate augmented variants and synchronously transform annotations.
	// Group plan by source index so each source image is read & decoded only once.
	variantsBySrc := make(map[int][]dataprocess.PlannedVariant)
	for _, pv := range plan {
		variantsBySrc[pv.SourceIndex] = append(variantsBySrc[pv.SourceIndex], pv)
	}

	totalSteps := len(plan)
	doneSteps := 0
	var totalOutputBytes int64
	opHistogram := map[string]int{}
	s.reportProgress(ctx, job, 0, totalSteps, "augmenting_images")

	for srcIdx, srcFile := range images {
		pvs := variantsBySrc[srcIdx]
		if len(pvs) == 0 {
			continue
		}
		if ctx.Err() != nil {
			return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, ctx.Err()
		}
		rawImg, err := s.readManagedObject(ctx, srcFile.ObjectKey.String, 100<<20)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, fmt.Errorf("read image %s: %w", srcFile.RelativePath, err)
		}
		decoded, _, err := image.Decode(bytes.NewReader(rawImg))
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, fmt.Errorf("decode image %s: %w", srcFile.RelativePath, err)
		}
		origW, origH := decoded.Bounds().Dx(), decoded.Bounds().Dy()
		cleanOrigPath := annotation.CleanRelativePath(srcFile.RelativePath)
		origCI, hasOrigCI := origCocoImgByPath[cleanOrigPath]

		for _, pv := range pvs {
			if ctx.Err() != nil {
				return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, ctx.Err()
			}
			for _, st := range pv.Steps {
				opHistogram[string(st.Op)]++
			}
			augImg := dataprocess.ApplyAugmentSteps(decoded, pv.Steps)
			newRel := dataprocess.AugmentedRelativePath(srcFile.RelativePath, pv.Tag, pv.VariantIdx)
			encoded, ct, err := dataprocess.EncodeImage(augImg, path.Ext(newRel), params.JPEGQuality)
			if err != nil {
				return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, fmt.Errorf("encode %s: %w", newRel, err)
			}
			totalOutputBytes += int64(len(encoded))
			if totalOutputBytes > dataprocess.MaxOutputBytes {
				return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, errors.New("augmented dataset exceeded 10 GiB single-job output limit")
			}
			nw, nh := augImg.Rect.Dx(), augImg.Rect.Dy()
			so, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), newRel, srcFile.Role, ct, encoded, nw, nh)
			if err != nil {
				return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, err
			}
			staged = append(staged, so)

			if outCoco != nil {
				newImgID := nextCocoImgID
				nextCocoImgID++
				outCoco.Images = append(outCoco.Images, annotation.CocoImage{
					ID: newImgID, FileName: newRel, Width: nw, Height: nh,
				})
				if hasOrigCI {
					for _, ann := range origAnnsByImgID[origCI.ID] {
						tAnn, err := dataprocess.TransformCocoAnnotation(ann, origW, origH, pv.Steps)
						if err != nil {
							return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, err
						}
						// If png_ref mask exists and geometric transform ran, transform mask PNG too.
						if tAnn.Segmentation.Kind == "png_ref" && tAnn.Segmentation.ObjectKey != "" {
							hasGeom := false
							for _, st := range pv.Steps {
								if dataprocess.IsGeometricOp(st.Op) {
									hasGeom = true
									break
								}
							}
							if hasGeom {
								if rawMask, err := s.readManagedObject(ctx, tAnn.Segmentation.ObjectKey, 50<<20); err == nil {
									if rotMask, mw, mh, err := dataprocess.TransformGrayMaskPNG(rawMask, pv.Steps); err == nil {
										maskRel := fmt.Sprintf("masks/aug_%d_%d.png", newImgID, nextCocoAnnID)
										if maskObj, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), maskRel, "masks", "image/png", rotMask, mw, mh); err == nil {
											staged = append(staged, maskObj)
											tAnn.Segmentation.ObjectKey = maskObj.objectKey
											tAnn.Segmentation.SHA256 = maskObj.sha256
										}
									}
								}
							}
						}
						tAnn.ID = nextCocoAnnID
						nextCocoAnnID++
						tAnn.ImageID = newImgID
						outCoco.Annotations = append(outCoco.Annotations, tAnn)
					}
				}
			}

			doneSteps++
			if doneSteps%10 == 0 || doneSteps == totalSteps {
				s.reportProgress(ctx, job, doneSteps, totalSteps, "augmenting_images")
			}
		}
	}

	if outCoco != nil {
		cocoRaw, err := json.MarshalIndent(outCoco, "", "  ")
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, err
		}
		so, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "annotations/instances_default.json", "annotations", "application/json", cocoRaw, 0, 0)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, doneSteps, nil, err
		}
		staged = append(staged, so)
	}

	totalOutImages := len(linked)
	if params.IncludeOriginals {
		totalOutImages = len(images) + len(plan)
	} else {
		totalOutImages = len(plan)
	}
	report := map[string]any{
		"source_images":        len(images),
		"generated_variants":   len(plan),
		"output_images":        totalOutImages,
		"effective_multiplier": math.Round((float64(totalOutImages)/float64(len(images)))*100) / 100,
		"include_originals":    params.IncludeOriginals,
		"source_was_annotated": outCoco != nil,
		"source_review_status": srcVersion.ReviewStatus,
		"output_annotations": func() int {
			if outCoco != nil {
				return len(outCoco.Annotations)
			}
			return 0
		}(),
		"operator_histogram":     opHistogram,
		"output_bytes_generated": totalOutputBytes,
	}
	repRaw, _ := json.MarshalIndent(report, "", "  ")
	if repObj, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "reports/AUGMENT_REPORT.json", "docs", "application/json", repRaw, 0, 0); err == nil {
		staged = append(staged, repObj)
	}

	reviewStatus := "pending"
	if srcVersion.ReviewStatus == "approved" && !params.RequireReReview {
		reviewStatus = "approved"
	}
	actor := job.ConfirmedBy
	if !actor.Valid {
		actor = job.CreatedBy
	}
	targetAssetID := job.TargetAssetID
	if !targetAssetID.Valid && strings.TrimSpace(job.SuggestedName) == "" {
		targetAssetID = srcAssetID
	}
	meta := map[string]any{
		"source_job":       uuidToStr(job.ID),
		"job_type":         DataJobTypeAugment,
		"multiplier":       params.Multiplier,
		"image_count":      totalOutImages,
		"augmented_from":   srcVersion.Label,
		"derived_approved": reviewStatus == "approved",
	}
	if outCoco != nil {
		meta["format"] = "coco"
		classes := make([]string, 0, len(outCoco.Categories))
		for _, c := range outCoco.Categories {
			classes = append(classes, c.Name)
		}
		meta["classes"] = classes
	}
	assetID, versionID, err := s.publishDatasetVersion(ctx, publishDatasetVersionInput{
		WorkspaceID:    job.WorkspaceID,
		ProjectID:      job.ProjectID,
		IssueID:        job.IssueID,
		ActorID:        actor,
		TargetAssetID:  targetAssetID,
		AssetName:      job.SuggestedName,
		AssetDesc:      fmt.Sprintf("数据增强 %.1fx，共 %d 张图片", params.Multiplier, totalOutImages),
		VersionLabel:   job.SuggestedVersionLabel,
		SourceSummary:  fmt.Sprintf("augment %.2fx (%d -> %d images)", params.Multiplier, len(images), totalOutImages),
		ReviewStatus:   reviewStatus,
		Metadata:       meta,
		SourceVersions: []pgtype.UUID{srcVersionID},
		LinkedFiles:    linked,
		StagedFiles:    staged,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, doneSteps, report, err
	}
	return assetID, versionID, totalOutImages, report, nil
}

// ---------------------------------------------------------------------------
// 3. Video Frame Extraction (Attachment / Managed Asset / Local Directory)
// ---------------------------------------------------------------------------

type VideoSourceRef struct {
	Kind         string `json:"kind"` // attachment | asset_file | local_path
	AttachmentID string `json:"attachment_id,omitempty"`
	AssetID      string `json:"asset_id,omitempty"`
	VersionID    string `json:"version_id,omitempty"`
	FileID       string `json:"file_id,omitempty"`
	RootIndex    int    `json:"root_index,omitempty"`
	RelativePath string `json:"relative_path,omitempty"`
}

// MaterializeVideoSource resolves a video source to a local readable file path
// plus an optional cleanup callback for temporary copies.
func (s *DataProcessingService) MaterializeVideoSource(ctx context.Context, ws pgtype.UUID, ref VideoSourceRef) (localPath string, displayName string, cleanup func(), err error) {
	cleanup = func() {}
	switch ref.Kind {
	case "local_path":
		resolved, info, err := dataprocess.ResolveSafeLocalPath(s.LocalRoots, ref.RootIndex, ref.RelativePath)
		if err != nil {
			return "", "", cleanup, err
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return "", "", cleanup, errors.New("local video path must point to a regular file")
		}
		if !dataprocess.IsAllowedVideoPath(resolved) {
			return "", "", cleanup, errors.New("unsupported video file extension")
		}
		return resolved, filepath.Base(resolved), cleanup, nil

	case "attachment":
		if s.AttachmentStore == nil {
			return "", "", cleanup, errors.New("attachment storage is not configured")
		}
		attID, err := parseUUIDStrict(ref.AttachmentID)
		if err != nil {
			return "", "", cleanup, errors.New("invalid attachment_id")
		}
		att, err := s.Queries.GetAttachment(ctx, db.GetAttachmentParams{ID: attID, WorkspaceID: ws})
		if err != nil {
			return "", "", cleanup, errors.New("video attachment not found in workspace")
		}
		key := s.AttachmentStore.KeyFromURL(att.Url)
		rc, err := s.AttachmentStore.GetReader(ctx, key)
		if err != nil {
			return "", "", cleanup, fmt.Errorf("read video attachment: %w", err)
		}
		defer rc.Close()
		tmpDir, err := os.MkdirTemp("", "dataprocess-video-*")
		if err != nil {
			return "", "", cleanup, err
		}
		ext := filepath.Ext(att.Filename)
		if ext == "" {
			ext = ".mp4"
		}
		dst := filepath.Join(tmpDir, "source"+ext)
		f, err := os.Create(dst)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", "", cleanup, err
		}
		if _, err := io.Copy(f, rc); err != nil {
			f.Close()
			_ = os.RemoveAll(tmpDir)
			return "", "", cleanup, err
		}
		f.Close()
		return dst, att.Filename, func() { _ = os.RemoveAll(tmpDir) }, nil

	case "asset_file":
		aID, err := parseUUIDStrict(ref.AssetID)
		if err != nil {
			return "", "", cleanup, errors.New("invalid asset_id")
		}
		vID, err := parseUUIDStrict(ref.VersionID)
		if err != nil {
			return "", "", cleanup, errors.New("invalid version_id")
		}
		files, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
			WorkspaceID: ws, AssetID: aID, VersionID: vID,
		})
		if err != nil {
			return "", "", cleanup, err
		}
		var target *db.ListAssetVersionFilesWithReceiptsRow
		for i := range files {
			f := &files[i]
			if !f.ObjectKey.Valid {
				continue
			}
			if (ref.FileID != "" && uuidToStr(f.ID) == ref.FileID) ||
				(ref.RelativePath != "" && f.RelativePath == ref.RelativePath) ||
				(ref.FileID == "" && ref.RelativePath == "" && dataprocess.IsAllowedVideoPath(f.RelativePath)) {
				target = f
				break
			}
		}
		if target == nil {
			return "", "", cleanup, errors.New("video file not found in asset version")
		}
		rc, err := s.AssetTransfers.OpenBytes(ctx, target.ObjectKey.String)
		if err != nil {
			return "", "", cleanup, err
		}
		defer rc.Close()
		tmpDir, err := os.MkdirTemp("", "dataprocess-assetvid-*")
		if err != nil {
			return "", "", cleanup, err
		}
		ext := filepath.Ext(target.RelativePath)
		if ext == "" {
			ext = ".mp4"
		}
		dst := filepath.Join(tmpDir, "source"+ext)
		f, err := os.Create(dst)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return "", "", cleanup, err
		}
		if _, err := io.Copy(f, rc); err != nil {
			f.Close()
			_ = os.RemoveAll(tmpDir)
			return "", "", cleanup, err
		}
		f.Close()
		return dst, filepath.Base(target.RelativePath), func() { _ = os.RemoveAll(tmpDir) }, nil

	default:
		return "", "", cleanup, fmt.Errorf("unsupported video source kind %q", ref.Kind)
	}
}

func (s *DataProcessingService) runExtractFramesJob(ctx context.Context, job db.DatasetProcessingJob) (pgtype.UUID, pgtype.UUID, int, any, error) {
	var ref VideoSourceRef
	if err := json.Unmarshal(job.SourceRefs, &ref); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("invalid video source_refs: %w", err)
	}
	var rawParams dataprocess.ExtractFramesParams
	_ = json.Unmarshal(job.Params, &rawParams)
	params, err := dataprocess.NormalizeExtractFramesParams(rawParams)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}

	s.reportProgress(ctx, job, 5, 100, "preparing_video")
	videoPath, displayName, cleanupVideo, err := s.MaterializeVideoSource(ctx, job.WorkspaceID, ref)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	defer cleanupVideo()

	probe, err := dataprocess.ProbeVideo(ctx, videoPath, &params)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}

	outDir, err := os.MkdirTemp("", "dataprocess-frames-*")
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	defer os.RemoveAll(outDir)

	s.reportProgress(ctx, job, 20, 100, "extracting_frames")
	frames, err := dataprocess.ExtractVideoFrames(ctx, videoPath, outDir, probe, params)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	if len(frames) == 0 {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, errors.New("ffmpeg extracted 0 frames with the specified parameters")
	}

	staged := make([]stagedObject, 0, len(frames)+1)
	var prevHash uint64
	hasPrev := false
	dedupSkipped := 0
	ct := "image/jpeg"
	if params.OutputFormat == "png" {
		ct = "image/png"
	}

	for i, fr := range frames {
		if ctx.Err() != nil {
			return pgtype.UUID{}, pgtype.UUID{}, len(staged), nil, ctx.Err()
		}
		raw, err := os.ReadFile(fr.LocalPath)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, len(staged), nil, err
		}
		metrics := dataprocess.InspectImageBytes(raw)
		if metrics.Corrupt {
			continue
		}
		if params.DedupAdjacent && hasPrev && dataprocess.HammingDistance64(prevHash, metrics.DHash) <= params.AdjacentMaxHam {
			dedupSkipped++
			continue
		}
		prevHash = metrics.DHash
		hasPrev = true

		rel := path.Join("frames", fr.FileName)
		so, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), rel, "data", ct, raw, metrics.Width, metrics.Height)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, len(staged), nil, err
		}
		staged = append(staged, so)
		if (i+1)%10 == 0 || i+1 == len(frames) {
			pct := 20 + int(float64(i+1)/float64(len(frames))*70)
			s.reportProgress(ctx, job, pct, 100, "uploading_frames")
		}
	}

	frameCount := len(staged)
	report := map[string]any{
		"source_video":           displayName,
		"source_kind":            ref.Kind,
		"probe":                  probe,
		"extracted_raw_frames":   len(frames),
		"adjacent_dedup_skipped": dedupSkipped,
		"output_frames":          frameCount,
		"mode":                   params.Mode,
	}
	repRaw, _ := json.MarshalIndent(report, "", "  ")
	if repObj, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "reports/EXTRACT_REPORT.json", "docs", "application/json", repRaw, 0, 0); err == nil {
		staged = append(staged, repObj)
	}

	actor := job.ConfirmedBy
	if !actor.Valid {
		actor = job.CreatedBy
	}
	var srcVersions []pgtype.UUID
	if ref.VersionID != "" {
		if sv, err := parseUUIDStrict(ref.VersionID); err == nil {
			srcVersions = append(srcVersions, sv)
		}
	}
	assetName := job.SuggestedName
	if strings.TrimSpace(assetName) == "" {
		assetName = strings.TrimSuffix(displayName, filepath.Ext(displayName)) + " 抽帧数据集"
	}
	assetID, versionID, err := s.publishDatasetVersion(ctx, publishDatasetVersionInput{
		WorkspaceID:   job.WorkspaceID,
		ProjectID:     job.ProjectID,
		IssueID:       job.IssueID,
		ActorID:       actor,
		TargetAssetID: job.TargetAssetID,
		AssetName:     assetName,
		AssetDesc:     fmt.Sprintf("从视频 %s 抽取 %d 帧图像", displayName, frameCount),
		VersionLabel:  job.SuggestedVersionLabel,
		SourceSummary: fmt.Sprintf("video_extract (%s, %d frames)", params.Mode, frameCount),
		ReviewStatus:  "pending",
		Metadata: map[string]any{
			"source_job":   uuidToStr(job.ID),
			"job_type":     DataJobTypeExtractFrames,
			"source_video": displayName,
			"image_count":  frameCount,
		},
		SourceVersions: srcVersions,
		StagedFiles:    staged,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, frameCount, report, err
	}
	return assetID, versionID, frameCount, report, nil
}

// ---------------------------------------------------------------------------
// 4. Dataset Quality Analysis & Cleaning / Deduplication
// ---------------------------------------------------------------------------

type CleanParams struct {
	RemoveCorrupt         bool    `json:"remove_corrupt"`
	MinWidth              int     `json:"min_width"`
	MinHeight             int     `json:"min_height"`
	DedupExact            bool    `json:"dedup_exact"`
	DedupNear             bool    `json:"dedup_near"`
	NearMaxHamming        int     `json:"near_max_hamming"`
	RemoveBlur            bool    `json:"remove_blur"`
	BlurVarianceMin       float64 `json:"blur_variance_min"`
	RemoveExposureOutlier bool    `json:"remove_exposure_outlier"`
	MinBrightness         float64 `json:"min_brightness"`
	MaxBrightness         float64 `json:"max_brightness"`
	RemoveUnannotated     bool    `json:"remove_unannotated"`
	ClampOutOfBoundsBBox  bool    `json:"clamp_out_of_bounds_bbox"`
}

func normalizeCleanParams(in CleanParams) CleanParams {
	p := in
	if p.MinWidth <= 0 {
		p.MinWidth = 32
	}
	if p.MinHeight <= 0 {
		p.MinHeight = 32
	}
	if p.NearMaxHamming <= 0 {
		p.NearMaxHamming = 4
	}
	if p.BlurVarianceMin <= 0 {
		p.BlurVarianceMin = 40
	}
	if p.MinBrightness <= 0 {
		p.MinBrightness = 15
	}
	if p.MaxBrightness <= 0 {
		p.MaxBrightness = 240
	}
	return p
}

type QualityIssueItem struct {
	FileID         string   `json:"file_id"`
	RelativePath   string   `json:"relative_path"`
	Reasons        []string `json:"reasons"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	BlurVariance   float64  `json:"blur_variance"`
	MeanBrightness float64  `json:"mean_brightness"`
}

type DatasetQualityReport struct {
	AssetID              string             `json:"asset_id"`
	VersionID            string             `json:"version_id"`
	TotalImages          int                `json:"total_images"`
	CorruptCount         int                `json:"corrupt_count"`
	SmallCount           int                `json:"small_count"`
	BlurCount            int                `json:"blur_count"`
	ExposureOutlierCount int                `json:"exposure_outlier_count"`
	ExactDupCount        int                `json:"exact_dup_count"`
	NearDupGroupCount    int                `json:"near_dup_group_count"`
	NearDupCount         int                `json:"near_dup_count"`
	UnannotatedCount     int                `json:"unannotated_count"`
	OutOfBoundsAnnCount  int                `json:"out_of_bounds_ann_count"`
	RecommendedRemovals  int                `json:"recommended_removals"`
	SampleIssues         []QualityIssueItem `json:"sample_issues"`
	keptFileIDs          map[string]bool
	removalReasons       map[string][]string
}

// AnalyzeDatasetVersion performs a read-only quality and deduplication audit on a dataset version.
func (s *DataProcessingService) AnalyzeDatasetVersion(ctx context.Context, ws, assetID, versionID pgtype.UUID, rawParams CleanParams) (DatasetQualityReport, error) {
	p := normalizeCleanParams(rawParams)
	files, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
		WorkspaceID: ws, AssetID: assetID, VersionID: versionID,
	})
	if err != nil {
		return DatasetQualityReport{}, err
	}
	images := make([]db.ListAssetVersionFilesWithReceiptsRow, 0, len(files))
	for _, f := range files {
		if isImageAssetFile(f) && f.ObjectKey.Valid {
			images = append(images, f)
		}
	}
	cocoDoc, _ := s.loadVersionCocoDoc(ctx, files)
	annCountByPath := map[string]int{}
	oobCount := 0
	if cocoDoc != nil {
		imgByID := map[int]annotation.CocoImage{}
		for _, ci := range cocoDoc.Images {
			imgByID[ci.ID] = ci
		}
		for _, a := range cocoDoc.Annotations {
			ci, ok := imgByID[a.ImageID]
			if !ok {
				continue
			}
			clean := annotation.CleanRelativePath(ci.FileName)
			annCountByPath[clean]++
			if len(a.BBox) == 4 && ci.Width > 0 && ci.Height > 0 {
				if a.BBox[0] < 0 || a.BBox[1] < 0 || a.BBox[0]+a.BBox[2] > float64(ci.Width)+0.5 || a.BBox[1]+a.BBox[3] > float64(ci.Height)+0.5 {
					oobCount++
				}
			}
		}
	}

	rep := DatasetQualityReport{
		AssetID:             uuidToStr(assetID),
		VersionID:           uuidToStr(versionID),
		TotalImages:         len(images),
		OutOfBoundsAnnCount: oobCount,
		keptFileIDs:         make(map[string]bool, len(images)),
		removalReasons:      make(map[string][]string),
	}

	metricsList := make([]dataprocess.ImageQualityMetrics, len(images))
	validIdx := make([]int, 0, len(images))
	validHashes := make([]uint64, 0, len(images))
	seenSHA := map[string]int{}

	for i, f := range images {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		raw, err := s.readManagedObject(ctx, f.ObjectKey.String, 50<<20)
		var m dataprocess.ImageQualityMetrics
		if err != nil {
			m = dataprocess.ImageQualityMetrics{Corrupt: true, Error: err.Error(), SHA256: f.ReceiptSha256.String}
		} else {
			m = dataprocess.InspectImageBytes(raw)
		}
		metricsList[i] = m
		fid := uuidToStr(f.ID)
		var reasons []string

		if m.Corrupt {
			rep.CorruptCount++
			if p.RemoveCorrupt {
				reasons = append(reasons, "corrupt")
			}
		} else {
			if m.Width < p.MinWidth || m.Height < p.MinHeight {
				rep.SmallCount++
				reasons = append(reasons, fmt.Sprintf("too_small(%dx%d)", m.Width, m.Height))
			}
			if m.BlurVariance < p.BlurVarianceMin {
				rep.BlurCount++
				if p.RemoveBlur {
					reasons = append(reasons, fmt.Sprintf("blur(var=%.1f)", m.BlurVariance))
				}
			}
			if m.MeanBrightness < p.MinBrightness || m.MeanBrightness > p.MaxBrightness {
				rep.ExposureOutlierCount++
				if p.RemoveExposureOutlier {
					reasons = append(reasons, fmt.Sprintf("exposure(mean=%.1f)", m.MeanBrightness))
				}
			}
			if prev, dup := seenSHA[m.SHA256]; dup {
				rep.ExactDupCount++
				if p.DedupExact {
					reasons = append(reasons, fmt.Sprintf("exact_dup_of(%s)", images[prev].RelativePath))
				}
			} else {
				seenSHA[m.SHA256] = i
				validIdx = append(validIdx, i)
				validHashes = append(validHashes, m.DHash)
			}
		}

		if cocoDoc != nil {
			clean := annotation.CleanRelativePath(f.RelativePath)
			if annCountByPath[clean] == 0 {
				rep.UnannotatedCount++
				if p.RemoveUnannotated {
					reasons = append(reasons, "unannotated")
				}
			}
		}
		if len(reasons) > 0 {
			rep.removalReasons[fid] = reasons
		}
	}

	// Near-duplicate clustering via 64-bit dHash on non-corrupt, exact-unique images.
	clusters := dataprocess.ClusterNearDuplicates(validHashes, p.NearMaxHamming)
	rep.NearDupGroupCount = len(clusters)
	for _, cluster := range clusters {
		// Pick the sharpest (highest blur variance) representative; break ties by largest area.
		bestPos := cluster[0]
		for _, pos := range cluster[1:] {
			mi := metricsList[validIdx[pos]]
			mb := metricsList[validIdx[bestPos]]
			if mi.BlurVariance > mb.BlurVariance || (mi.BlurVariance == mb.BlurVariance && mi.Width*mi.Height > mb.Width*mb.Height) {
				bestPos = pos
			}
		}
		bestImg := images[validIdx[bestPos]]
		for _, pos := range cluster {
			if pos == bestPos {
				continue
			}
			rep.NearDupCount++
			if p.DedupNear {
				fid := uuidToStr(images[validIdx[pos]].ID)
				rep.removalReasons[fid] = append(rep.removalReasons[fid], fmt.Sprintf("near_dup_of(%s)", bestImg.RelativePath))
			}
		}
	}

	for i, f := range images {
		fid := uuidToStr(f.ID)
		if reasons := rep.removalReasons[fid]; len(reasons) > 0 {
			rep.RecommendedRemovals++
			if len(rep.SampleIssues) < 50 {
				m := metricsList[i]
				rep.SampleIssues = append(rep.SampleIssues, QualityIssueItem{
					FileID:         fid,
					RelativePath:   f.RelativePath,
					Reasons:        reasons,
					Width:          m.Width,
					Height:         m.Height,
					BlurVariance:   m.BlurVariance,
					MeanBrightness: m.MeanBrightness,
				})
			}
		} else {
			rep.keptFileIDs[fid] = true
		}
	}
	return rep, nil
}

func (s *DataProcessingService) runCleanJob(ctx context.Context, job db.DatasetProcessingJob) (pgtype.UUID, pgtype.UUID, int, any, error) {
	var srcRef struct {
		AssetID   string `json:"asset_id"`
		VersionID string `json:"version_id"`
	}
	if err := json.Unmarshal(job.SourceRefs, &srcRef); err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, fmt.Errorf("invalid clean source_refs: %w", err)
	}
	srcAssetID, err := parseUUIDStrict(srcRef.AssetID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, errors.New("invalid source asset_id")
	}
	srcVersionID, err := parseUUIDStrict(srcRef.VersionID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, errors.New("invalid source version_id")
	}
	var rawParams CleanParams
	_ = json.Unmarshal(job.Params, &rawParams)
	params := normalizeCleanParams(rawParams)

	s.reportProgress(ctx, job, 10, 100, "analyzing_dataset")
	analysis, err := s.AnalyzeDatasetVersion(ctx, job.WorkspaceID, srcAssetID, srcVersionID, params)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, nil, err
	}
	if len(analysis.keptFileIDs) == 0 {
		return pgtype.UUID{}, pgtype.UUID{}, 0, analysis, errors.New("cleaning rules would remove all images from the dataset; relax thresholds")
	}

	s.reportProgress(ctx, job, 60, 100, "filtering_files")
	files, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
		WorkspaceID: job.WorkspaceID, AssetID: srcAssetID, VersionID: srcVersionID,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, 0, analysis, err
	}
	linked := make([]linkedReceiptFile, 0, len(analysis.keptFileIDs))
	keptPaths := map[string]bool{}
	for _, f := range files {
		if !f.ObjectKey.Valid {
			continue
		}
		if isImageAssetFile(f) {
			if !analysis.keptFileIDs[uuidToStr(f.ID)] {
				continue
			}
			keptPaths[annotation.CleanRelativePath(f.RelativePath)] = true
			linked = append(linked, linkedReceiptFile{
				relPath:     f.RelativePath,
				role:        f.Role,
				contentType: f.ContentType,
				storeID:     f.StoreID.String,
				objectKey:   f.ObjectKey.String,
				size:        f.ReceiptSizeBytes.Int64,
				sha256:      f.ReceiptSha256.String,
				width:       f.MediaWidth.Int32,
				height:      f.MediaHeight.Int32,
			})
		} else if f.Role == "masks" {
			linked = append(linked, linkedReceiptFile{
				relPath:     f.RelativePath,
				role:        f.Role,
				contentType: f.ContentType,
				storeID:     f.StoreID.String,
				objectKey:   f.ObjectKey.String,
				size:        f.ReceiptSizeBytes.Int64,
				sha256:      f.ReceiptSha256.String,
			})
		}
	}

	var staged []stagedObject
	cocoDoc, _ := s.loadVersionCocoDoc(ctx, files)
	if cocoDoc != nil {
		cleaned := annotation.CocoDoc{
			Info:        cocoDoc.Info,
			Categories:  slices.Clone(cocoDoc.Categories),
			Images:      make([]annotation.CocoImage, 0, len(keptPaths)),
			Annotations: make([]annotation.CocoAnnotation, 0, len(cocoDoc.Annotations)),
		}
		oldToNewImgID := map[int]int{}
		imgDims := map[int][2]int{}
		for _, ci := range cocoDoc.Images {
			if !keptPaths[annotation.CleanRelativePath(ci.FileName)] {
				continue
			}
			nid := len(cleaned.Images) + 1
			oldToNewImgID[ci.ID] = nid
			imgDims[nid] = [2]int{ci.Width, ci.Height}
			cp := ci
			cp.ID = nid
			cleaned.Images = append(cleaned.Images, cp)
		}
		for _, a := range cocoDoc.Annotations {
			nid, ok := oldToNewImgID[a.ImageID]
			if !ok {
				continue
			}
			cp := a
			cp.ID = len(cleaned.Annotations) + 1
			cp.ImageID = nid
			if params.ClampOutOfBoundsBBox && len(cp.BBox) == 4 {
				dims := imgDims[nid]
				if dims[0] > 0 && dims[1] > 0 {
					x := math.Max(0, math.Min(cp.BBox[0], float64(dims[0])))
					y := math.Max(0, math.Min(cp.BBox[1], float64(dims[1])))
					bw := math.Max(0, math.Min(cp.BBox[2], float64(dims[0])-x))
					bh := math.Max(0, math.Min(cp.BBox[3], float64(dims[1])-y))
					cp.BBox = []float64{math.Round(x*100) / 100, math.Round(y*100) / 100, math.Round(bw*100) / 100, math.Round(bh*100) / 100}
				}
			}
			cleaned.Annotations = append(cleaned.Annotations, cp)
		}
		cocoRaw, err := json.MarshalIndent(cleaned, "", "  ")
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, 0, analysis, err
		}
		so, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "annotations/instances_default.json", "annotations", "application/json", cocoRaw, 0, 0)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, 0, analysis, err
		}
		staged = append(staged, so)
	}

	repRaw, _ := json.MarshalIndent(analysis, "", "  ")
	if repObj, err := s.stageNewObject(ctx, job.WorkspaceID, uuidToStr(job.ID), "reports/CLEANING_REPORT.json", "docs", "application/json", repRaw, 0, 0); err == nil {
		staged = append(staged, repObj)
	}

	s.reportProgress(ctx, job, 90, 100, "publishing_version")
	actor := job.ConfirmedBy
	if !actor.Valid {
		actor = job.CreatedBy
	}
	targetAssetID := job.TargetAssetID
	if !targetAssetID.Valid && strings.TrimSpace(job.SuggestedName) == "" {
		targetAssetID = srcAssetID
	}
	keptCount := len(analysis.keptFileIDs)
	assetID, versionID, err := s.publishDatasetVersion(ctx, publishDatasetVersionInput{
		WorkspaceID:   job.WorkspaceID,
		ProjectID:     job.ProjectID,
		IssueID:       job.IssueID,
		ActorID:       actor,
		TargetAssetID: targetAssetID,
		AssetName:     job.SuggestedName,
		AssetDesc:     fmt.Sprintf("清洗去重后保留 %d/%d 张图片", keptCount, analysis.TotalImages),
		VersionLabel:  job.SuggestedVersionLabel,
		SourceSummary: fmt.Sprintf("dataset_clean (%d -> %d images, removed %d)", analysis.TotalImages, keptCount, analysis.RecommendedRemovals),
		ReviewStatus:  "pending",
		Metadata: map[string]any{
			"source_job":  uuidToStr(job.ID),
			"job_type":    DataJobTypeClean,
			"image_count": keptCount,
			"removed":     analysis.RecommendedRemovals,
		},
		SourceVersions: []pgtype.UUID{srcVersionID},
		LinkedFiles:    linked,
		StagedFiles:    staged,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, keptCount, analysis, err
	}
	return assetID, versionID, keptCount, analysis, nil
}

// ---------------------------------------------------------------------------
// 5. Model Matching & Batch Inference Pre-annotation
// ---------------------------------------------------------------------------

type ModelPreannotateParams struct {
	SelectionMode       string            `json:"selection_mode"` // best_matching | explicit
	ModelAssetID        string            `json:"model_asset_id,omitempty"`
	ModelVersionID      string            `json:"model_version_id,omitempty"`
	MetricKey           string            `json:"metric_key,omitempty"`
	AllowSuperset       bool              `json:"allow_superset"`
	AllowPartialLabels  bool              `json:"allow_partial_labels,omitempty"`
	LabelMapping        map[string]string `json:"label_mapping,omitempty"`
	ConfidenceThreshold float64           `json:"confidence_threshold"`
	IoUThreshold        float64           `json:"iou_threshold"`
	MaxDetections       int               `json:"max_detections"`
	Scope               string            `json:"scope"` // unannotated_only | all_without_human_marks | specific_items
	ItemIDs             []string          `json:"item_ids,omitempty"`
	OverwriteExisting   bool              `json:"overwrite_existing_ai_draft"`
}

func normalizeModelPreannotateParams(in ModelPreannotateParams) ModelPreannotateParams {
	p := in
	if p.SelectionMode != dataprocess.ModelSelectionExplicit {
		p.SelectionMode = dataprocess.ModelSelectionBestMatching
	}
	if p.ConfidenceThreshold <= 0 || p.ConfidenceThreshold >= 1 {
		p.ConfidenceThreshold = 0.25
	}
	if p.IoUThreshold <= 0 || p.IoUThreshold >= 1 {
		p.IoUThreshold = 0.45
	}
	if p.MaxDetections <= 0 || p.MaxDetections > 500 {
		p.MaxDetections = 100
	}
	switch p.Scope {
	case "all_without_human_marks", "specific_items":
	default:
		p.Scope = "unannotated_only"
	}
	return p
}

func extractMetricsMap(raw json.RawMessage) map[string]float64 {
	if len(raw) == 0 {
		return nil
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil
	}
	out := map[string]float64{}
	for k, v := range generic {
		switch tv := v.(type) {
		case float64:
			if !math.IsNaN(tv) && !math.IsInf(tv, 0) {
				out[k] = tv
			}
		case map[string]any:
			for nk, nv := range tv {
				if f, ok := nv.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
					out[nk] = f
				}
			}
		}
	}
	return out
}

func extractModelMetadata(raw []byte) (framework, taskType, format string, inputSize int, classes []string, metrics map[string]float64) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	if s, ok := m["framework"].(string); ok {
		framework = s
	}
	if s, ok := m["task_type"].(string); ok {
		taskType = s
	}
	if s, ok := m["format"].(string); ok {
		format = s
	}
	if value, ok := m["input_size"].(float64); ok && value >= 1 && value <= 8192 && value == math.Trunc(value) {
		inputSize = int(value)
	}
	if rawCls, ok := m["classes"].([]any); ok {
		for _, item := range rawCls {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				classes = append(classes, strings.TrimSpace(s))
			}
		}
	}
	if len(classes) == 0 {
		if rawLbl, ok := m["labels"].([]any); ok {
			for _, item := range rawLbl {
				switch tv := item.(type) {
				case string:
					if strings.TrimSpace(tv) != "" {
						classes = append(classes, strings.TrimSpace(tv))
					}
				case map[string]any:
					if name, ok := tv["name"].(string); ok && strings.TrimSpace(name) != "" {
						classes = append(classes, strings.TrimSpace(name))
					}
				}
			}
		}
	}
	if rawMetrics, ok := m["metrics"]; ok {
		b, _ := json.Marshal(rawMetrics)
		metrics = extractMetricsMap(b)
	}
	return
}

// FindMatchingModelsForTask discovers all published & verified model versions in the
// workspace, joins their latest evaluations and weights receipts, and ranks them
// against the annotation task's label specification.
func (s *DataProcessingService) FindMatchingModelsForTask(ctx context.Context, ws, taskID pgtype.UUID, opts dataprocess.ModelMatchOptions) (dataprocess.ModelSelectionReport, db.AnnotationTask, error) {
	task, err := s.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		return dataprocess.ModelSelectionReport{}, db.AnnotationTask{}, fmt.Errorf("annotation task not found: %w", err)
	}
	var spec annotation.SpecPayload
	if err := json.Unmarshal(task.SpecSnapshot, &spec); err != nil {
		return dataprocess.ModelSelectionReport{}, task, fmt.Errorf("invalid task spec_snapshot: %w", err)
	}

	var filterAsset, filterVersion pgtype.UUID
	if opts.SelectionMode == dataprocess.ModelSelectionExplicit {
		if opts.ModelAssetID != "" {
			if id, err := parseUUIDStrict(opts.ModelAssetID); err == nil {
				filterAsset = id
			}
		}
		if opts.ModelVersionID != "" {
			if id, err := parseUUIDStrict(opts.ModelVersionID); err == nil {
				filterVersion = id
			}
		}
	}

	rows, err := s.Queries.ListPublishedVerifiedModelVersions(ctx, db.ListPublishedVerifiedModelVersionsParams{
		WorkspaceID: ws,
		AssetID:     filterAsset,
		VersionID:   filterVersion,
	})
	if err != nil {
		return dataprocess.ModelSelectionReport{}, task, err
	}

	versionIDs := make([]pgtype.UUID, 0, len(rows))
	for _, r := range rows {
		versionIDs = append(versionIDs, r.VersionID)
	}
	evalByVersion := map[string]db.AssetEvaluation{}
	if len(versionIDs) > 0 {
		evals, err := s.Queries.ListWorkspaceAssetEvaluationsForModels(ctx, db.ListWorkspaceAssetEvaluationsForModelsParams{
			WorkspaceID:     ws,
			ModelVersionIds: versionIDs,
		})
		if err == nil {
			for _, ev := range evals {
				vid := uuidToStr(ev.ModelVersionID)
				if _, exists := evalByVersion[vid]; !exists {
					evalByVersion[vid] = ev
				}
			}
		}
	}

	candidates := make([]dataprocess.ModelCandidate, 0, len(rows))
	for _, r := range rows {
		fw, tt, fm, inputSize, classes, metaMetrics := extractModelMetadata(r.VersionMetadata)
		files, _ := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
			WorkspaceID: ws, AssetID: r.AssetID, VersionID: r.VersionID,
		})
		hasWeights := false
		weightsRel := ""
		weightsKey := ""
		for _, f := range files {
			if !f.ObjectKey.Valid {
				continue
			}
			ext := strings.ToLower(path.Ext(f.RelativePath))
			if f.Role == "weights" || ext == ".onnx" || ext == ".pt" || ext == ".pth" {
				hasWeights = true
				weightsRel = f.RelativePath
				weightsKey = f.ObjectKey.String
				if ext == ".onnx" {
					break // prefer ONNX if multiple weights exist
				}
			}
		}
		vid := uuidToStr(r.VersionID)
		pubAt := r.VersionCreatedAt.Time
		if r.VersionPublishedAt.Valid {
			pubAt = r.VersionPublishedAt.Time
		}
		cand := dataprocess.ModelCandidate{
			AssetID:          uuidToStr(r.AssetID),
			AssetName:        r.AssetName,
			VersionID:        vid,
			VersionLabel:     r.VersionLabel,
			Framework:        fw,
			TaskType:         tt,
			Format:           fm,
			InputSize:        inputSize,
			Classes:          classes,
			ReviewStatus:     r.VersionReviewStatus,
			PublishedAt:      pubAt,
			HasWeights:       hasWeights,
			WeightsRelPath:   weightsRel,
			WeightsObjectKey: weightsKey,
			MetadataMetrics:  metaMetrics,
		}
		if ev, ok := evalByVersion[vid]; ok {
			cand.EvaluationID = uuidToStr(ev.ID)
			cand.EvaluationSplit = ev.Split
			cand.EvalMetrics = extractMetricsMap(ev.Metrics)
		}
		candidates = append(candidates, cand)
	}

	report := dataprocess.SelectMatchingModels(spec, candidates, opts)
	return report, task, nil
}

func (s *DataProcessingService) runModelPreannotateJob(ctx context.Context, job db.DatasetProcessingJob) (int, any, error) {
	if s.Inference == nil {
		return 0, nil, errors.New("model inference service is not configured (set MODEL_INFERENCE_RUNNER_URL or MODEL_INFERENCE_EXTERNAL_URL)")
	}
	if !job.TargetAnnotationTaskID.Valid {
		return 0, nil, errors.New("target_annotation_task_id is required for model_preannotate jobs")
	}
	var rawParams ModelPreannotateParams
	_ = json.Unmarshal(job.Params, &rawParams)
	params := normalizeModelPreannotateParams(rawParams)

	s.reportProgress(ctx, job, 0, 100, "selecting_model")
	matchReport, task, err := s.FindMatchingModelsForTask(ctx, job.WorkspaceID, job.TargetAnnotationTaskID, dataprocess.ModelMatchOptions{
		SelectionMode:      params.SelectionMode,
		ModelAssetID:       params.ModelAssetID,
		ModelVersionID:     params.ModelVersionID,
		MetricKey:          params.MetricKey,
		AllowSuperset:      params.AllowSuperset,
		AllowPartialLabels: params.AllowPartialLabels,
		LabelMapping:       params.LabelMapping,
	})
	if err != nil {
		return 0, nil, err
	}
	if matchReport.Selected == nil {
		return 0, matchReport, errors.New("no compatible published model version matches this annotation task's labels and geometry")
	}
	selected := *matchReport.Selected

	if err := s.Inference.Health(ctx); err != nil {
		return 0, matchReport, fmt.Errorf("inference runner health check failed: %w", err)
	}

	var spec annotation.SpecPayload
	_ = json.Unmarshal(task.SpecSnapshot, &spec)

	items, err := s.Queries.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{
		WorkspaceID: job.WorkspaceID,
		TaskID:      task.ID,
	})
	if err != nil {
		return 0, matchReport, err
	}
	versionFiles, err := s.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
		WorkspaceID: job.WorkspaceID,
		AssetID:     task.AssetID,
		VersionID:   task.VersionID,
	})
	if err != nil {
		return 0, matchReport, err
	}
	objKeyByFileID := make(map[string]string, len(versionFiles))
	for _, f := range versionFiles {
		if f.ObjectKey.Valid {
			objKeyByFileID[uuidToStr(f.ID)] = f.ObjectKey.String
		}
	}

	specificSet := map[string]bool{}
	for _, id := range params.ItemIDs {
		specificSet[id] = true
	}

	targetItems := make([]db.AnnotationTaskItem, 0, len(items))
	skippedHuman := 0
	skippedExistingDraft := 0
	for _, it := range items {
		// Hard guardrail: NEVER overwrite items that already have human marks or approved status.
		if it.Status == "approved" || it.Status == "submitted" {
			skippedHuman++
			continue
		}
		var existingMarks []any
		if json.Unmarshal(it.Marks, &existingMarks) == nil && len(existingMarks) > 0 {
			skippedHuman++
			continue
		}
		if params.Scope == "unannotated_only" && it.Status != "unannotated" {
			skippedHuman++
			continue
		}
		if params.Scope == "specific_items" && !specificSet[uuidToStr(it.ID)] {
			continue
		}
		if !params.OverwriteExisting {
			var existingDraft []any
			if json.Unmarshal(it.AiDraft, &existingDraft) == nil && len(existingDraft) > 0 {
				skippedExistingDraft++
				continue
			}
		}
		if objKeyByFileID[uuidToStr(it.AssetFileID)] == "" {
			continue
		}
		targetItems = append(targetItems, it)
	}

	if len(targetItems) == 0 {
		rep := map[string]any{
			"selected_model":         selected,
			"processed_items":        0,
			"total_predictions":      0,
			"skipped_human_items":    skippedHuman,
			"skipped_existing_draft": skippedExistingDraft,
		}
		return 0, rep, nil
	}

	modelRef := inference.ModelRef{
		AssetID:          selected.Candidate.AssetID,
		VersionID:        selected.Candidate.VersionID,
		Framework:        selected.Candidate.Framework,
		Format:           selected.Candidate.Format,
		TaskType:         selected.Candidate.TaskType,
		WeightsObjectKey: selected.Candidate.WeightsObjectKey,
		Classes:          selected.Candidate.Classes,
		InputSize:        selected.Candidate.InputSize,
	}
	inferOpts := inference.InferOptions{
		ConfidenceThreshold: params.ConfidenceThreshold,
		IoUThreshold:        params.IoUThreshold,
		MaxDetections:       params.MaxDetections,
		Device:              "auto",
	}

	// Build normalized class lookup -> task label ID.
	normMapping := make(map[string]string, len(selected.LabelMapping))
	for k, v := range selected.LabelMapping {
		normMapping[strings.ToLower(strings.TrimSpace(k))] = v
	}

	const batchSize = 16
	processed := 0
	totalPredictions := 0
	itemsWithDetections := 0
	failedItems := 0
	backendName := ""
	deviceName := ""
	itemByID := make(map[string]db.AnnotationTaskItem, len(targetItems))
	for _, it := range targetItems {
		itemByID[uuidToStr(it.ID)] = it
	}

	s.reportProgress(ctx, job, 0, len(targetItems), "running_inference")
	for start := 0; start < len(targetItems); start += batchSize {
		if ctx.Err() != nil {
			return processed, nil, ctx.Err()
		}
		end := min(start+batchSize, len(targetItems))
		batch := targetItems[start:end]
		refs := make([]inference.ImageRef, len(batch))
		for i, it := range batch {
			refs[i] = inference.ImageRef{
				ItemID:    uuidToStr(it.ID),
				ObjectKey: objKeyByFileID[uuidToStr(it.AssetFileID)],
				Width:     int(it.ImageWidth),
				Height:    int(it.ImageHeight),
			}
		}
		res, err := s.Inference.InferBatch(ctx, modelRef, refs, inferOpts)
		if err != nil {
			return processed, matchReport, fmt.Errorf("inference batch [%d:%d] failed: %w", start, end, err)
		}
		backendName = res.Backend
		deviceName = res.Device

		for _, imgPred := range res.Results {
			it, ok := itemByID[imgPred.ItemID]
			if !ok {
				continue
			}
			if imgPred.Error != "" {
				failedItems++
				processed++
				continue
			}
			draftMarks := make([]annotation.Mark, 0, len(imgPred.Predictions))
			for idx, pred := range imgPred.Predictions {
				clsName := strings.TrimSpace(pred.ClassName)
				if clsName == "" && pred.ClassID >= 0 && pred.ClassID < len(selected.Candidate.Classes) {
					clsName = selected.Candidate.Classes[pred.ClassID]
				}
				labelID := normMapping[strings.ToLower(clsName)]
				if labelID == "" {
					continue
				}
				score := math.Round(pred.Score*10000) / 10000
				mark := annotation.Mark{
					ID:      fmt.Sprintf("model_%s_%d", uuidToStr(job.ID)[:8], idx+1),
					LabelID: labelID,
					Origin:  annotation.OriginAIDraft,
					Score:   &score,
				}
				if pred.Geometry == "polygon" && len(pred.Polygons) > 0 && slices.Contains(spec.GeometryTypes, "polygon") {
					mark.Type = annotation.GeomPolygon
					rings := make([][][2]float64, 0, len(pred.Polygons))
					for _, ring := range pred.Polygons {
						pts := make([][2]float64, 0, len(ring)/2)
						for j := 0; j+1 < len(ring); j += 2 {
							pts = append(pts, [2]float64{math.Round(ring[j]*100) / 100, math.Round(ring[j+1]*100) / 100})
						}
						if len(pts) >= 3 {
							rings = append(rings, pts)
						}
					}
					if len(rings) == 0 {
						continue
					}
					mark.Polygons = rings
				} else if pred.Geometry == "polygon" && len(pred.Polygons) > 0 && slices.Contains(spec.GeometryTypes, "mask") && !slices.Contains(spec.GeometryTypes, "polygon") {
					rings := make([][][2]float64, 0, len(pred.Polygons))
					for _, ring := range pred.Polygons {
						pts := make([][2]float64, 0, len(ring)/2)
						for j := 0; j+1 < len(ring); j += 2 {
							pts = append(pts, [2]float64{ring[j], ring[j+1]})
						}
						if len(pts) >= 3 {
							rings = append(rings, pts)
						}
					}
					mask, maskErr := annotation.PolygonToRLE(rings, int(it.ImageWidth), int(it.ImageHeight))
					if maskErr != nil {
						continue
					}
					counts := annotation.EncodeCocoRLE(mask.Runs)
					mark.Type = annotation.GeomMask
					mark.Mask = &mask
					if len(counts) <= annotation.InlineRLEMaxBytes {
						mark.Mask.Encoding = "coco_rle"
						mark.Mask.Counts = counts
						mark.Mask.Runs = nil
					} else {
						pngData, pngErr := maskPNGFromRLE(mask)
						if pngErr != nil || s.AssetTransfers == nil || s.AssetTransfers.Bytes == nil {
							continue
						}
						receipt, storeErr := StoreAnnotationMaskPNG(ctx, s.AssetTransfers, job.WorkspaceID, task.ID, it.ID, pngData)
						if storeErr != nil {
							continue
						}
						mark.Mask.Encoding = "png_ref"
						mark.Mask.Counts = ""
						mark.Mask.Runs = nil
						mark.Mask.ObjectKey = receipt.Key
						mark.Mask.SHA256 = receipt.SHA256
					}
				} else if len(pred.BBox) == 4 && slices.Contains(spec.GeometryTypes, "bbox") {
					mark.Type = annotation.GeomBBox
					mark.BBox = &[4]float64{
						math.Round(pred.BBox[0]*100) / 100,
						math.Round(pred.BBox[1]*100) / 100,
						math.Round(pred.BBox[2]*100) / 100,
						math.Round(pred.BBox[3]*100) / 100,
					}
					mark.Area = math.Round(pred.BBox[2]*pred.BBox[3]*100) / 100
				} else {
					continue
				}
				draftMarks = append(draftMarks, mark)
			}

			draftJSON, _ := json.Marshal(draftMarks)
			metaJSON, _ := json.Marshal(map[string]any{
				"source":           "model_preannotate",
				"job_id":           uuidToStr(job.ID),
				"model_asset_id":   selected.Candidate.AssetID,
				"model_asset_name": selected.Candidate.AssetName,
				"model_version_id": selected.Candidate.VersionID,
				"model_version":    selected.Candidate.VersionLabel,
				"metric_key":       selected.MetricKey,
				"metric_score":     selected.MetricScore,
				"backend":          backendName,
				"device":           deviceName,
				"generated_at":     time.Now().UTC().Format(time.RFC3339),
			})
			if _, err := s.Queries.SaveAnnotationTaskItemAIDraft(ctx, db.SaveAnnotationTaskItemAIDraftParams{
				WorkspaceID: job.WorkspaceID,
				TaskID:      task.ID,
				ID:          it.ID,
				AiDraft:     draftJSON,
				AiDraftMeta: metaJSON,
			}); err != nil {
				failedItems++
			} else {
				if len(draftMarks) > 0 {
					itemsWithDetections++
					totalPredictions += len(draftMarks)
				}
			}
			processed++
		}
		s.reportProgress(ctx, job, processed, len(targetItems), "running_inference")
	}

	report := map[string]any{
		"selected_model":         selected,
		"selection_mode":         params.SelectionMode,
		"backend":                backendName,
		"device":                 deviceName,
		"processed_items":        processed,
		"items_with_detections":  itemsWithDetections,
		"total_predictions":      totalPredictions,
		"failed_items":           failedItems,
		"skipped_human_items":    skippedHuman,
		"skipped_existing_draft": skippedExistingDraft,
		"confidence_threshold":   params.ConfidenceThreshold,
		"iou_threshold":          params.IoUThreshold,
	}
	return processed, report, nil
}

func maskPNGFromRLE(mask annotation.MaskData) ([]byte, error) {
	if mask.Encoding != "rle_counts" || mask.Size[0] <= 0 || mask.Size[1] <= 0 {
		return nil, errors.New("invalid mask for png encoding")
	}
	runs, err := validateMaskRunsForPNG(mask.Runs, mask.Size[0]*mask.Size[1])
	if err != nil {
		return nil, err
	}
	canvas := image.NewGray(image.Rect(0, 0, mask.Size[1], mask.Size[0]))
	pos := 0
	for i, run := range runs {
		if i%2 == 1 {
			for offset := 0; offset < run; offset++ {
				pixel := pos + offset
				canvas.SetGray(pixel/mask.Size[0], pixel%mask.Size[0], color.Gray{Y: 255})
			}
		}
		pos += run
	}
	var out bytes.Buffer
	if err := png.Encode(&out, canvas); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func validateMaskRunsForPNG(runs []int, total int) ([]int, error) {
	if len(runs) == 0 || total <= 0 {
		return nil, errors.New("empty mask runs")
	}
	got := 0
	for _, run := range runs {
		if run < 0 || got > total-run {
			return nil, errors.New("mask runs exceed dimensions")
		}
		got += run
	}
	if got != total {
		return nil, errors.New("mask runs do not cover dimensions")
	}
	return runs, nil
}
