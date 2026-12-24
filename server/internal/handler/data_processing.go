package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/dataprocess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) requireDataProcessingService(w http.ResponseWriter) (*service.DataProcessingService, bool) {
	if h.DataProcessing == nil {
		writeError(w, http.StatusServiceUnavailable, "data processing service is not configured")
		return nil, false
	}
	return h.DataProcessing, true
}

func (h *Handler) publishDataJobEvent(job db.DatasetProcessingJob) {
	if h.Bus == nil {
		return
	}
	h.Bus.Publish(events.Event{
		Type:          protocol.EventDataJobUpdated,
		WorkspaceID:   uuidToString(job.WorkspaceID),
		ActorType:     "system",
		ChatSessionID: uuidToString(job.ChatSessionID),
		Payload:       service.FormatDatasetProcessingJob(job),
	})
}

// ---------------------------------------------------------------------------
// Workspace REST Endpoints (Human UI + Workspace API)
// ---------------------------------------------------------------------------

// ListDataLocalEntries browses configured DATA_IMPORT_LOCAL_ROOTS safely.
// GET /api/workspaces/{id}/data-jobs/local-entries?root_index=0&path=...
func (h *Handler) ListDataLocalEntries(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	if len(svc.LocalRoots) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"roots":   []any{},
			"entries": []any{},
		})
		return
	}
	rootIdx := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("root_index")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			rootIdx = n
		} else {
			writeError(w, http.StatusBadRequest, "invalid root_index")
			return
		}
	}
	relPath := r.URL.Query().Get("path")
	entries, err := dataprocess.ListLocalEntries(svc.LocalRoots, rootIdx, relPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	roots := make([]map[string]any, len(svc.LocalRoots))
	for i, root := range svc.LocalRoots {
		roots[i] = map[string]any{
			"index": i,
			"label": fmt.Sprintf("本地目录 #%d (%s)", i+1, root),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":    true,
		"root_index": rootIdx,
		"path":       relPath,
		"roots":      roots,
		"entries":    entries,
	})
}

// ProbeDataVideo inspects a video source via ffprobe and estimates frame output.
// POST /api/workspaces/{id}/data-jobs/probe-video
func (h *Handler) ProbeDataVideo(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Source service.VideoSourceRef          `json:"source"`
		Params *dataprocess.ExtractFramesParams `json:"params,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	localPath, displayName, cleanup, err := svc.MaterializeVideoSource(r.Context(), wsID, req.Source)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cleanup()
	probe, err := dataprocess.ProbeVideo(r.Context(), localPath, req.Params)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": displayName,
		"probe":    probe,
	})
}

// AnalyzeDatasetQuality runs a read-only quality & deduplication diagnostic on a dataset version.
// POST /api/workspaces/{id}/data-jobs/analyze
func (h *Handler) AnalyzeDatasetQuality(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		AssetID   string              `json:"asset_id"`
		VersionID string              `json:"version_id"`
		Params    service.CleanParams `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	assetID, ok := parseUUIDOrBadRequest(w, req.AssetID, "asset_id")
	if !ok {
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, req.VersionID, "version_id")
	if !ok {
		return
	}
	report, err := svc.AnalyzeDatasetVersion(r.Context(), wsID, assetID, versionID, req.Params)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// PreviewDatasetMerge dry-runs multi-version dataset merge and returns conflict/dedup stats.
// POST /api/workspaces/{id}/data-jobs/preview-merge
func (h *Handler) PreviewDatasetMerge(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Sources []service.SourceVersionRef `json:"sources"`
		Options dataprocess.MergeOptions   `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	plan, _, err := svc.PreviewMerge(r.Context(), wsID, req.Sources, req.Options)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total_source_images": plan.TotalSourceImages,
		"output_images":       plan.OutputImages,
		"deduped_images":      plan.DedupedImages,
		"path_conflicts":      plan.PathConflicts,
		"merged_categories":   plan.MergedCategories,
		"total_annotations":   plan.TotalAnnotations,
		"unannotated_sources": plan.UnannotatedSources,
		"dedup_samples":       plan.DedupSamples,
	})
}

type createDataJobInput struct {
	JobType                string          `json:"job_type"`
	Title                  string          `json:"title"`
	ProjectID              string          `json:"project_id,omitempty"`
	ChatSessionID          string          `json:"chat_session_id,omitempty"`
	IssueID                string          `json:"issue_id,omitempty"`
	SourceRefs             json.RawMessage `json:"source_refs"`
	Params                 json.RawMessage `json:"params"`
	TargetAssetID          string          `json:"target_asset_id,omitempty"`
	TargetAnnotationTaskID string          `json:"target_annotation_task_id,omitempty"`
	SuggestedName          string          `json:"suggested_name,omitempty"`
	SuggestedVersionLabel  string          `json:"suggested_version_label,omitempty"`
	OperationID            string          `json:"operation_id,omitempty"`
	AutoQueue              bool            `json:"auto_queue,omitempty"` // honored only for human callers
}

func (h *Handler) createDataJobRecord(
	r *http.Request,
	ws pgtype.UUID,
	actorID pgtype.UUID,
	actorType string,
	in createDataJobInput,
	defaultProjectID pgtype.UUID,
	defaultChatSessionID pgtype.UUID,
	defaultIssueID pgtype.UUID,
) (db.DatasetProcessingJob, int, string) {
	ctx := r.Context()
	svc := h.DataProcessing
	if svc == nil {
		return db.DatasetProcessingJob{}, http.StatusServiceUnavailable, "data processing service is not configured"
	}

	if op := strings.TrimSpace(in.OperationID); op != "" {
		if existing, err := h.Queries.GetDatasetProcessingJobByOperation(ctx, db.GetDatasetProcessingJobByOperationParams{
			WorkspaceID: ws, OperationID: pgtype.Text{String: op, Valid: true},
		}); err == nil {
			return existing, http.StatusOK, ""
		}
	}

	if len(in.SourceRefs) == 0 {
		in.SourceRefs = json.RawMessage(`{}`)
	}
	if len(in.Params) == 0 {
		in.Params = json.RawMessage(`{}`)
	}

	projectID := defaultProjectID
	if !projectID.Valid && strings.TrimSpace(in.ProjectID) != "" {
		if u, err := uuid.Parse(strings.TrimSpace(in.ProjectID)); err == nil {
			projectID = pgtype.UUID{Bytes: u, Valid: true}
		}
	}
	chatSessionID := defaultChatSessionID
	if !chatSessionID.Valid && strings.TrimSpace(in.ChatSessionID) != "" {
		if u, err := uuid.Parse(strings.TrimSpace(in.ChatSessionID)); err == nil {
			chatSessionID = pgtype.UUID{Bytes: u, Valid: true}
		}
	}
	issueID := defaultIssueID
	if !issueID.Valid && strings.TrimSpace(in.IssueID) != "" {
		if u, err := uuid.Parse(strings.TrimSpace(in.IssueID)); err == nil {
			issueID = pgtype.UUID{Bytes: u, Valid: true}
		}
	}
	var targetAssetID, targetTaskID pgtype.UUID
	if strings.TrimSpace(in.TargetAssetID) != "" {
		u, err := uuid.Parse(strings.TrimSpace(in.TargetAssetID))
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid target_asset_id"
		}
		targetAssetID = pgtype.UUID{Bytes: u, Valid: true}
	}
	if strings.TrimSpace(in.TargetAnnotationTaskID) != "" {
		u, err := uuid.Parse(strings.TrimSpace(in.TargetAnnotationTaskID))
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid target_annotation_task_id"
		}
		targetTaskID = pgtype.UUID{Bytes: u, Valid: true}
	}

	// Validate inputs & build preview summary per job_type so humans see exact impact before confirming.
	preview := map[string]any{}
	title := strings.TrimSpace(in.Title)
	switch in.JobType {
	case service.DataJobTypeMerge:
		var src struct {
			Sources []service.SourceVersionRef `json:"sources"`
		}
		if err := json.Unmarshal(in.SourceRefs, &src); err != nil || len(src.Sources) < 2 {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "merge requires at least 2 source dataset versions"
		}
		var opts dataprocess.MergeOptions
		_ = json.Unmarshal(in.Params, &opts)
		plan, _, err := svc.PreviewMerge(ctx, ws, src.Sources, opts)
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, err.Error()
		}
		preview = map[string]any{
			"source_count":        len(src.Sources),
			"total_source_images": plan.TotalSourceImages,
			"output_images":       plan.OutputImages,
			"deduped_images":      plan.DedupedImages,
			"path_conflicts":      plan.PathConflicts,
			"merged_categories":   plan.MergedCategories,
			"total_annotations":   plan.TotalAnnotations,
		}
		if title == "" {
			title = fmt.Sprintf("合并 %d 个数据集版本（预计产出 %d 张图片）", len(src.Sources), plan.OutputImages)
		}

	case service.DataJobTypeAugment:
		var src struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if err := json.Unmarshal(in.SourceRefs, &src); err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid augment source_refs"
		}
		aUUID, err1 := uuid.Parse(strings.TrimSpace(src.AssetID))
		vUUID, err2 := uuid.Parse(strings.TrimSpace(src.VersionID))
		if err1 != nil || err2 != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "augment requires valid asset_id and version_id"
		}
		aID := pgtype.UUID{Bytes: aUUID, Valid: true}
		vID := pgtype.UUID{Bytes: vUUID, Valid: true}
		files, err := h.Queries.ListAssetVersionFilesWithReceipts(ctx, db.ListAssetVersionFilesWithReceiptsParams{
			WorkspaceID: ws, AssetID: aID, VersionID: vID,
		})
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusNotFound, "source dataset version not found"
		}
		imgCount := 0
		hasCoco := false
		for _, f := range files {
			if strings.HasPrefix(strings.ToLower(f.ContentType), "image/") || dataprocess.IsAllowedImagePath(f.RelativePath) {
				if f.Role != "masks" {
					imgCount++
				}
			}
			if f.Role == "annotations" && strings.HasSuffix(strings.ToLower(f.RelativePath), ".json") {
				hasCoco = true
			}
		}
		var rawParams dataprocess.AugmentParams
		_ = json.Unmarshal(in.Params, &rawParams)
		norm, err := dataprocess.NormalizeAugmentParams(rawParams, imgCount)
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, err.Error()
		}
		estTotal := int(float64(imgCount)*norm.Multiplier + 0.5)
		if norm.IncludeOriginals && estTotal <= imgCount {
			estTotal = imgCount + 1
		}
		preview = map[string]any{
			"source_images":     imgCount,
			"multiplier":        norm.Multiplier,
			"estimated_output":  estTotal,
			"include_originals": norm.IncludeOriginals,
			"ops":               norm.Ops,
			"has_annotations":   hasCoco,
		}
		if title == "" {
			title = fmt.Sprintf("数据增强 %.1fx（%d -> 约 %d 张）", norm.Multiplier, imgCount, estTotal)
		}

	case service.DataJobTypeExtractFrames:
		var src service.VideoSourceRef
		if err := json.Unmarshal(in.SourceRefs, &src); err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid video source_refs"
		}
		var rawParams dataprocess.ExtractFramesParams
		_ = json.Unmarshal(in.Params, &rawParams)
		norm, err := dataprocess.NormalizeExtractFramesParams(rawParams)
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, err.Error()
		}
		localPath, displayName, cleanup, err := svc.MaterializeVideoSource(ctx, ws, src)
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, err.Error()
		}
		probe, probeErr := dataprocess.ProbeVideo(ctx, localPath, &norm)
		cleanup()
		if probeErr != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, probeErr.Error()
		}
		preview = map[string]any{
			"filename":                displayName,
			"source_kind":             src.Kind,
			"duration_sec":            probe.DurationSec,
			"fps":                     probe.FPS,
			"resolution":              fmt.Sprintf("%dx%d", probe.Width, probe.Height),
			"mode":                    norm.Mode,
			"estimated_output_frames": probe.EstimatedOutputFrames,
			"estimated_output_bytes":  probe.EstimatedOutputBytes,
		}
		if title == "" {
			title = fmt.Sprintf("视频抽帧 %s（预计 %d 帧）", displayName, probe.EstimatedOutputFrames)
		}

	case service.DataJobTypeClean:
		var src struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if err := json.Unmarshal(in.SourceRefs, &src); err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid clean source_refs"
		}
		if _, err := uuid.Parse(strings.TrimSpace(src.AssetID)); err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid asset_id"
		}
		if _, err := uuid.Parse(strings.TrimSpace(src.VersionID)); err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "invalid version_id"
		}
		var cp service.CleanParams
		_ = json.Unmarshal(in.Params, &cp)
		preview = map[string]any{
			"asset_id":   src.AssetID,
			"version_id": src.VersionID,
			"rules":      cp,
		}
		if title == "" {
			title = "数据集清洗与去重"
		}

	case service.DataJobTypeModelPreannotate:
		if !targetTaskID.Valid {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "target_annotation_task_id is required for model_preannotate"
		}
		var mp service.ModelPreannotateParams
		_ = json.Unmarshal(in.Params, &mp)
		matchReport, task, err := svc.FindMatchingModelsForTask(ctx, ws, targetTaskID, dataprocess.ModelMatchOptions{
			SelectionMode:      mp.SelectionMode,
			ModelAssetID:       mp.ModelAssetID,
			ModelVersionID:     mp.ModelVersionID,
			MetricKey:          mp.MetricKey,
			AllowSuperset:      mp.AllowSuperset,
			AllowPartialLabels: mp.AllowPartialLabels,
			LabelMapping:       mp.LabelMapping,
		})
		if err != nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, err.Error()
		}
		if matchReport.Selected == nil {
			return db.DatasetProcessingJob{}, http.StatusBadRequest, "未找到与标注任务标签及几何类型匹配的已发布校验模型"
		}
		sel := *matchReport.Selected
		preview = map[string]any{
			"task_id":           uuidToString(task.ID),
			"task_title":        task.Title,
			"total_items":       task.TotalItems,
			"selection_mode":    matchReport.SelectionMode,
			"model_asset_id":    sel.Candidate.AssetID,
			"model_asset_name":  sel.Candidate.AssetName,
			"model_version_id":  sel.Candidate.VersionID,
			"model_version":     sel.Candidate.VersionLabel,
			"label_match_kind":  sel.LabelMatchKind,
			"metric_source":     sel.MetricSource,
			"metric_key":        sel.MetricKey,
			"metric_score":      sel.MetricScore,
			"has_metric":        sel.HasMetric,
			"label_mapping":     sel.LabelMapping,
			"ignored_classes":   sel.IgnoredClasses,
			"confidence_thresh": mp.ConfidenceThreshold,
		}
		if title == "" {
			title = fmt.Sprintf("模型预标注：%s (%s)", sel.Candidate.AssetName, sel.Candidate.VersionLabel)
		}

	default:
		return db.DatasetProcessingJob{}, http.StatusBadRequest, fmt.Sprintf("unsupported job_type %q", in.JobType)
	}

	previewRaw, _ := json.Marshal(preview)
	status := service.DataJobStatusProposed
	var confirmedBy pgtype.UUID
	var confirmedAt pgtype.Timestamptz
	// Only direct human-initiated calls may skip proposal confirmation and queue immediately (D1).
	if actorType == "member" && in.AutoQueue {
		status = service.DataJobStatusQueued
		confirmedBy = actorID
		confirmedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}

	var opID pgtype.Text
	if strings.TrimSpace(in.OperationID) != "" {
		opID = pgtype.Text{String: strings.TrimSpace(in.OperationID), Valid: true}
	}

	row, err := h.Queries.CreateDatasetProcessingJob(ctx, db.CreateDatasetProcessingJobParams{
		ID:                     pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:            ws,
		ProjectID:              projectID,
		ChatSessionID:          chatSessionID,
		IssueID:                issueID,
		JobType:                in.JobType,
		Status:                 status,
		Title:                  title,
		SourceRefs:             in.SourceRefs,
		Params:                 in.Params,
		PreviewSummary:         previewRaw,
		TargetAssetID:          targetAssetID,
		TargetAnnotationTaskID: targetTaskID,
		SuggestedName:          strings.TrimSpace(in.SuggestedName),
		SuggestedVersionLabel:  strings.TrimSpace(in.SuggestedVersionLabel),
		OperationID:            opID,
		CreatedBy:              actorID,
		CreatedByType:          actorType,
		ConfirmedBy:            confirmedBy,
		ConfirmedAt:            confirmedAt,
	})
	if err != nil {
		return db.DatasetProcessingJob{}, http.StatusInternalServerError, fmt.Sprintf("failed to create processing job: %v", err)
	}
	if row.IssueID.Valid {
		inputRefs := service.ExtractDataProcessingInputRefs(row.JobType, row.SourceRefs, row.Params, row.PreviewSummary, nil)
		if row.JobType == service.DataJobTypeModelPreannotate && row.TargetAnnotationTaskID.Valid {
			if task, terr := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{
				WorkspaceID: ws, ID: row.TargetAnnotationTaskID,
			}); terr == nil && task.AssetID.Valid && task.VersionID.Valid {
				inputRefs = append(inputRefs, service.AssetVersionPair{
					AssetID:   task.AssetID,
					VersionID: task.VersionID,
				})
			}
		}
		for _, pair := range inputRefs {
			if !pair.AssetID.Valid || !pair.VersionID.Valid {
				continue
			}
			if locErr := h.Queries.InsertAssetIssueLocation(ctx, db.InsertAssetIssueLocationParams{
				ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
				WorkspaceID: ws,
				AssetID:     pair.AssetID,
				VersionID:   pair.VersionID,
				ReferenceID: row.IssueID,
				Description: "input:data_processing",
			}); locErr != nil {
				slog.Warn("insert input:data_processing asset issue location failed",
					"workspace_id", uuidToString(ws),
					"asset_id", uuidToString(pair.AssetID),
					"version_id", uuidToString(pair.VersionID),
					"issue_id", uuidToString(row.IssueID),
					"job_id", uuidToString(row.ID),
					"error", locErr)
			}
		}
	}
	h.publishDataJobEvent(row)
	if status == service.DataJobStatusQueued {
		svc.Wake()
	}
	return row, http.StatusCreated, ""
}

// CreateDataProcessingJob creates a data processing job (human UI can set auto_queue=true).
// POST /api/workspaces/{id}/data-jobs
func (h *Handler) CreateDataProcessingJob(w http.ResponseWriter, r *http.Request) {
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, actorIDStr := h.resolveActor(r, userID, uuidToString(wsID))
	actorUUID, ok := parseUUIDOrBadRequest(w, actorIDStr, "actor_id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var req createDataJobInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	row, code, msg := h.createDataJobRecord(r, wsID, actorUUID, actorType, req, pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{})
	if msg != "" {
		writeError(w, code, msg)
		return
	}
	writeJSON(w, code, service.FormatDatasetProcessingJob(row))
}

// ListDataProcessingJobs lists processing jobs scoped to workspace / chat_session / issue / asset / annotation_task.
// GET /api/workspaces/{id}/data-jobs
func (h *Handler) ListDataProcessingJobs(w http.ResponseWriter, r *http.Request) {
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	q := r.URL.Query()
	var chatID, issueID, assetID, taskID pgtype.UUID
	if s := strings.TrimSpace(q.Get("chat_session_id")); s != "" {
		id, ok := parseUUIDOrBadRequest(w, s, "chat_session_id")
		if !ok {
			return
		}
		chatID = id
	}
	if s := strings.TrimSpace(q.Get("issue_id")); s != "" {
		id, ok := parseUUIDOrBadRequest(w, s, "issue_id")
		if !ok {
			return
		}
		issueID = id
	}
	if s := strings.TrimSpace(q.Get("asset_id")); s != "" {
		id, ok := parseUUIDOrBadRequest(w, s, "asset_id")
		if !ok {
			return
		}
		assetID = id
	}
	if s := strings.TrimSpace(q.Get("annotation_task_id")); s != "" {
		id, ok := parseUUIDOrBadRequest(w, s, "annotation_task_id")
		if !ok {
			return
		}
		taskID = id
	}
	limit := int32(50)
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = int32(n)
		}
	}
	rows, err := h.Queries.ListDatasetProcessingJobs(r.Context(), db.ListDatasetProcessingJobsParams{
		WorkspaceID:            wsID,
		ChatSessionID:          chatID,
		IssueID:                issueID,
		TargetAssetID:          assetID,
		TargetAnnotationTaskID: taskID,
		JobType:                strings.TrimSpace(q.Get("job_type")),
		Status:                 strings.TrimSpace(q.Get("status")),
		PageLimit:              limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list data processing jobs")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, service.FormatDatasetProcessingJob(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GetDataProcessingJob returns one job detail + report.
// GET /api/workspaces/{id}/data-jobs/{jobId}
func (h *Handler) GetDataProcessingJob(w http.ResponseWriter, r *http.Request) {
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	row, err := h.Queries.GetDatasetProcessingJob(r.Context(), db.GetDatasetProcessingJobParams{
		WorkspaceID: wsID, ID: jobID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "data processing job not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load job")
		return
	}
	writeJSON(w, http.StatusOK, service.FormatDatasetProcessingJob(row))
}

// ConfirmDataProcessingJob transitions a proposed job into queued (human-only, D1).
// POST /api/workspaces/{id}/data-jobs/{jobId}/confirm
func (h *Handler) ConfirmDataProcessingJob(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, actorIDStr := h.resolveActor(r, userID, uuidToString(wsID))
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only human workspace members may confirm data processing proposals")
		return
	}
	actorUUID, ok := parseUUIDOrBadRequest(w, actorIDStr, "actor_id")
	if !ok {
		return
	}
	row, err := h.Queries.ConfirmDatasetProcessingJob(r.Context(), db.ConfirmDatasetProcessingJobParams{
		WorkspaceID: wsID,
		ID:          jobID,
		ConfirmedBy: actorUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "job is not in proposed state")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to confirm job")
		return
	}
	h.publishDataJobEvent(row)
	svc.Wake()
	writeJSON(w, http.StatusOK, service.FormatDatasetProcessingJob(row))
}

// DismissDataProcessingJob rejects a proposed job (human-only).
// POST /api/workspaces/{id}/data-jobs/{jobId}/dismiss
func (h *Handler) DismissDataProcessingJob(w http.ResponseWriter, r *http.Request) {
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, actorIDStr := h.resolveActor(r, userID, uuidToString(wsID))
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only human workspace members may dismiss data processing proposals")
		return
	}
	actorUUID, ok := parseUUIDOrBadRequest(w, actorIDStr, "actor_id")
	if !ok {
		return
	}
	row, err := h.Queries.DismissDatasetProcessingJob(r.Context(), db.DismissDatasetProcessingJobParams{
		WorkspaceID: wsID,
		ID:          jobID,
		ConfirmedBy: actorUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "job is not in proposed state")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to dismiss job")
		return
	}
	h.publishDataJobEvent(row)
	writeJSON(w, http.StatusOK, service.FormatDatasetProcessingJob(row))
}

// CancelDataProcessingJob cancels a proposed, queued, or running job (human-only).
// POST /api/workspaces/{id}/data-jobs/{jobId}/cancel
func (h *Handler) CancelDataProcessingJob(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, _ := h.resolveActor(r, userID, uuidToString(wsID))
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only human workspace members may cancel data processing jobs")
		return
	}
	row, err := h.Queries.CancelDatasetProcessingJob(r.Context(), db.CancelDatasetProcessingJobParams{
		WorkspaceID: wsID, ID: jobID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "job cannot be cancelled in its current state")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to cancel job")
		return
	}
	svc.CancelRunning(uuidToString(row.ID))
	h.publishDataJobEvent(row)
	writeJSON(w, http.StatusOK, service.FormatDatasetProcessingJob(row))
}

// ListMatchingModelsForAnnotationTask ranks workspace models compatible with an annotation task.
// GET /api/annotation-tasks/{taskId}/matching-models?metric_key=...&allow_superset=true
func (h *Handler) ListMatchingModelsForAnnotationTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	wsID, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	q := r.URL.Query()
	allowSuperset := true
	if raw := strings.TrimSpace(q.Get("allow_superset")); raw != "" {
		allowSuperset = raw != "false" && raw != "0"
	}
	report, _, err := svc.FindMatchingModelsForTask(r.Context(), wsID, taskID, dataprocess.ModelMatchOptions{
		SelectionMode: dataprocess.ModelSelectionBestMatching,
		MetricKey:     strings.TrimSpace(q.Get("metric_key")),
		AllowSuperset: allowSuperset,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ---------------------------------------------------------------------------
// Harness / MCP Bridge Endpoint for /mcp/data-processing
// ---------------------------------------------------------------------------

// HarnessDataProcessing handles policy-scoped agent MCP tool calls from /mcp/data-processing.
func (h *Handler) HarnessDataProcessing(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireDataProcessingService(w)
	if !ok {
		return
	}
	var req struct {
		Claim     harness.Claim   `json:"claim"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, agent, snap, ok := h.verifyHarnessCapabilityRun(w, r, req.Claim, req.Tool)
	if !ok {
		return
	}
	ctx := r.Context()
	ws := agent.WorkspaceID

	var boundProject pgtype.UUID
	if snap != nil && snap.ProjectID != "" {
		if id, err := uuid.Parse(snap.ProjectID); err == nil {
			boundProject = pgtype.UUID{Bytes: id, Valid: true}
		}
	}

	switch req.Tool {
	case "data_list_local_entries":
		var args struct {
			RootIndex int    `json:"root_index"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(req.Arguments, &args)
		if len(svc.LocalRoots) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "roots": []any{}, "entries": []any{}})
			return
		}
		entries, err := dataprocess.ListLocalEntries(svc.LocalRoots, args.RootIndex, args.Path)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":    true,
			"root_index": args.RootIndex,
			"path":       args.Path,
			"entries":    entries,
		})

	case "data_probe_video":
		var args struct {
			Source service.VideoSourceRef           `json:"source"`
			Params *dataprocess.ExtractFramesParams `json:"params,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		localPath, displayName, cleanup, err := svc.MaterializeVideoSource(ctx, ws, args.Source)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cleanup()
		probe, err := dataprocess.ProbeVideo(ctx, localPath, args.Params)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"filename": displayName, "probe": probe})

	case "data_analyze_dataset":
		var args struct {
			AssetID   string              `json:"asset_id"`
			VersionID string              `json:"version_id"`
			Params    service.CleanParams `json:"params"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		assetID, ok := parseUUIDOrBadRequest(w, args.AssetID, "asset_id")
		if !ok {
			return
		}
		versionID, ok := parseUUIDOrBadRequest(w, args.VersionID, "version_id")
		if !ok {
			return
		}
		report, err := svc.AnalyzeDatasetVersion(ctx, ws, assetID, versionID, args.Params)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, report)

	case "data_preview_merge":
		var args struct {
			Sources []service.SourceVersionRef `json:"sources"`
			Options dataprocess.MergeOptions   `json:"options"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		plan, _, err := svc.PreviewMerge(ctx, ws, args.Sources, args.Options)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"total_source_images": plan.TotalSourceImages,
			"output_images":       plan.OutputImages,
			"deduped_images":      plan.DedupedImages,
			"path_conflicts":      plan.PathConflicts,
			"merged_categories":   plan.MergedCategories,
			"total_annotations":   plan.TotalAnnotations,
			"unannotated_sources": plan.UnannotatedSources,
			"dedup_samples":       plan.DedupSamples,
		})

	case "data_propose_merge":
		var args struct {
			Sources               []service.SourceVersionRef `json:"sources"`
			Options               dataprocess.MergeOptions   `json:"options"`
			TargetAssetID         string                     `json:"target_asset_id,omitempty"`
			SuggestedName         string                     `json:"suggested_name,omitempty"`
			SuggestedVersionLabel string                     `json:"suggested_version_label,omitempty"`
			Title                 string                     `json:"title,omitempty"`
			OperationID           string                     `json:"operation_id,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		srcRaw, _ := json.Marshal(map[string]any{"sources": args.Sources})
		prmRaw, _ := json.Marshal(args.Options)
		row, code, msg := h.createDataJobRecord(r, ws, agent.ID, "agent", createDataJobInput{
			JobType:               service.DataJobTypeMerge,
			Title:                 args.Title,
			SourceRefs:            srcRaw,
			Params:                prmRaw,
			TargetAssetID:         args.TargetAssetID,
			SuggestedName:         args.SuggestedName,
			SuggestedVersionLabel: args.SuggestedVersionLabel,
			OperationID:           args.OperationID,
		}, boundProject, task.ChatSessionID, task.IssueID)
		if msg != "" {
			writeError(w, code, msg)
			return
		}
		writeJSON(w, code, service.FormatDatasetProcessingJob(row))

	case "data_propose_augment":
		var args struct {
			AssetID               string                    `json:"asset_id"`
			VersionID             string                    `json:"version_id"`
			Params                dataprocess.AugmentParams `json:"params"`
			TargetAssetID         string                    `json:"target_asset_id,omitempty"`
			SuggestedName         string                    `json:"suggested_name,omitempty"`
			SuggestedVersionLabel string                    `json:"suggested_version_label,omitempty"`
			Title                 string                    `json:"title,omitempty"`
			OperationID           string                    `json:"operation_id,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		srcRaw, _ := json.Marshal(map[string]any{"asset_id": args.AssetID, "version_id": args.VersionID})
		prmRaw, _ := json.Marshal(args.Params)
		row, code, msg := h.createDataJobRecord(r, ws, agent.ID, "agent", createDataJobInput{
			JobType:               service.DataJobTypeAugment,
			Title:                 args.Title,
			SourceRefs:            srcRaw,
			Params:                prmRaw,
			TargetAssetID:         args.TargetAssetID,
			SuggestedName:         args.SuggestedName,
			SuggestedVersionLabel: args.SuggestedVersionLabel,
			OperationID:           args.OperationID,
		}, boundProject, task.ChatSessionID, task.IssueID)
		if msg != "" {
			writeError(w, code, msg)
			return
		}
		writeJSON(w, code, service.FormatDatasetProcessingJob(row))

	case "data_propose_extract_frames":
		var args struct {
			Source                service.VideoSourceRef          `json:"source"`
			Params                dataprocess.ExtractFramesParams `json:"params"`
			TargetAssetID         string                          `json:"target_asset_id,omitempty"`
			SuggestedName         string                          `json:"suggested_name,omitempty"`
			SuggestedVersionLabel string                          `json:"suggested_version_label,omitempty"`
			Title                 string                          `json:"title,omitempty"`
			OperationID           string                          `json:"operation_id,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		srcRaw, _ := json.Marshal(args.Source)
		prmRaw, _ := json.Marshal(args.Params)
		row, code, msg := h.createDataJobRecord(r, ws, agent.ID, "agent", createDataJobInput{
			JobType:               service.DataJobTypeExtractFrames,
			Title:                 args.Title,
			SourceRefs:            srcRaw,
			Params:                prmRaw,
			TargetAssetID:         args.TargetAssetID,
			SuggestedName:         args.SuggestedName,
			SuggestedVersionLabel: args.SuggestedVersionLabel,
			OperationID:           args.OperationID,
		}, boundProject, task.ChatSessionID, task.IssueID)
		if msg != "" {
			writeError(w, code, msg)
			return
		}
		writeJSON(w, code, service.FormatDatasetProcessingJob(row))

	case "data_propose_clean":
		var args struct {
			AssetID               string              `json:"asset_id"`
			VersionID             string              `json:"version_id"`
			Params                service.CleanParams `json:"params"`
			TargetAssetID         string              `json:"target_asset_id,omitempty"`
			SuggestedName         string              `json:"suggested_name,omitempty"`
			SuggestedVersionLabel string              `json:"suggested_version_label,omitempty"`
			Title                 string              `json:"title,omitempty"`
			OperationID           string              `json:"operation_id,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		srcRaw, _ := json.Marshal(map[string]any{"asset_id": args.AssetID, "version_id": args.VersionID})
		prmRaw, _ := json.Marshal(args.Params)
		row, code, msg := h.createDataJobRecord(r, ws, agent.ID, "agent", createDataJobInput{
			JobType:               service.DataJobTypeClean,
			Title:                 args.Title,
			SourceRefs:            srcRaw,
			Params:                prmRaw,
			TargetAssetID:         args.TargetAssetID,
			SuggestedName:         args.SuggestedName,
			SuggestedVersionLabel: args.SuggestedVersionLabel,
			OperationID:           args.OperationID,
		}, boundProject, task.ChatSessionID, task.IssueID)
		if msg != "" {
			writeError(w, code, msg)
			return
		}
		writeJSON(w, code, service.FormatDatasetProcessingJob(row))

	case "data_list_jobs":
		var args struct {
			JobType string `json:"job_type"`
			Status  string `json:"status"`
			AssetID string `json:"asset_id"`
			Limit   int32  `json:"limit"`
		}
		_ = json.Unmarshal(req.Arguments, &args)
		if args.Limit <= 0 || args.Limit > 100 {
			args.Limit = 20
		}
		var assetID pgtype.UUID
		if args.AssetID != "" {
			if id, ok := parseUUIDOrBadRequest(w, args.AssetID, "asset_id"); ok {
				assetID = id
			} else {
				return
			}
		}
		rows, err := h.Queries.ListDatasetProcessingJobs(ctx, db.ListDatasetProcessingJobsParams{
			WorkspaceID:   ws,
			TargetAssetID: assetID,
			JobType:       args.JobType,
			Status:        args.Status,
			PageLimit:     args.Limit,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list jobs")
			return
		}
		items := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			items = append(items, service.FormatDatasetProcessingJob(row))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})

	case "data_get_job":
		var args struct {
			JobID string `json:"job_id"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		jobID, ok := parseUUIDOrBadRequest(w, args.JobID, "job_id")
		if !ok {
			return
		}
		row, err := h.Queries.GetDatasetProcessingJob(ctx, db.GetDatasetProcessingJobParams{
			WorkspaceID: ws, ID: jobID,
		})
		if err != nil {
			writeError(w, http.StatusNotFound, "job not found")
			return
		}
		writeJSON(w, http.StatusOK, service.FormatDatasetProcessingJob(row))

	default:
		writeError(w, http.StatusBadRequest, "unsupported data processing tool: "+req.Tool)
	}
}
