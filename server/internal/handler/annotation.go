package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetimport"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/annotation"
	"github.com/multica-ai/multica/server/pkg/dataprocess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const maxExternalMaskBytes = 20 << 20 // 20 MiB PNG mask overflow ceiling

func builtinAnnotationToolCatalog() []agentpolicy.ToolDescriptor {
	schema := func(props map[string]any, req []string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             req,
			"additionalProperties": false,
		})
		return raw
	}
	return []agentpolicy.ToolDescriptor{
		{
			Name:        "annotation_get_spec",
			Description: "Read the label specification (names, IDs, colors, geometry types) and available image summary for a dataset asset version.",
			ReadOnly:    true,
			InputSchema: schema(map[string]any{
				"asset_id":   map[string]any{"type": "string"},
				"version_id": map[string]any{"type": "string"},
			}, []string{"asset_id", "version_id"}),
		},
		{
			Name:        "annotation_list_tasks",
			Description: "List built-in annotation tasks in this workspace (optionally filtered by version_id or status).",
			ReadOnly:    true,
			InputSchema: schema(map[string]any{
				"version_id": map[string]any{"type": "string"},
				"status":     map[string]any{"type": "string"},
			}, []string{}),
		},
		{
			Name:        "annotation_get_task",
			Description: "Read a built-in annotation task with its specification, progress counts, items, and review status.",
			ReadOnly:    true,
			InputSchema: schema(map[string]any{
				"task_id": map[string]any{"type": "string"},
			}, []string{"task_id"}),
		},
		{
			Name:        "annotation_read_image",
			Description: "Inspect the pixels of an image inside a built-in annotation task so you can generate accurate visual AI preannotations.",
			ReadOnly:    true,
			InputSchema: schema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"item_id": map[string]any{"type": "string"},
			}, []string{"task_id", "item_id"}),
		},
		{
			Name:        "annotation_propose_asset_import",
			Description: "Create a human-confirmed proposal to unpack a ZIP attachment from this conversation/issue into a verified Multica dataset asset version.",
			InputSchema: schema(map[string]any{
				"attachment_id": map[string]any{"type": "string"},
				"name":          map[string]any{"type": "string"},
				"version_label": map[string]any{"type": "string"},
				"project_id":    map[string]any{"type": "string"},
				"auto_publish":  map[string]any{"type": "boolean"},
			}, []string{"attachment_id", "name"}),
		},
		{
			Name:        "annotation_propose_task",
			Description: "Create a human-confirmed built-in annotation task proposal for a published verified dataset version. Supply labels (id, name, color), geometry_types (bbox/polygon/mask), annotator_id, and reviewer_id.",
			InputSchema: schema(map[string]any{
				"asset_id":       map[string]any{"type": "string"},
				"version_id":     map[string]any{"type": "string"},
				"title":          map[string]any{"type": "string"},
				"annotator_id":   map[string]any{"type": "string"},
				"reviewer_id":    map[string]any{"type": "string"},
				"instructions":   map[string]any{"type": "string"},
				"geometry_types": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"allow_empty":    map[string]any{"type": "boolean"},
				"labels": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":          map[string]any{"type": "string"},
							"name":        map[string]any{"type": "string"},
							"color":       map[string]any{"type": "string"},
							"hotkey":      map[string]any{"type": "string"},
							"description": map[string]any{"type": "string"},
						},
						"required": []string{"id", "name", "color"},
					},
				},
				"file_ids":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"operation_id": map[string]any{"type": "string"},
			}, []string{"asset_id", "version_id", "title", "annotator_id", "reviewer_id"}),
		},
		{
			Name:        "annotation_save_ai_draft",
			Description: "Save AI preannotation draft suggestions (bbox, polygon, or mask RLE) for one image item in a built-in annotation task. Never overwrites human marks or review decisions.",
			InputSchema: schema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"item_id": map[string]any{"type": "string"},
				"marks":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"note":    map[string]any{"type": "string"},
			}, []string{"task_id", "item_id", "marks"}),
		},
	}
}

// GetAnnotationSpec returns the annotation specification for a dataset version
// along with auto-discovered image files and lock status.
func (h *Handler) GetAnnotationSpec(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	asset, ok := h.assetTarget(w, r, ws)
	if !ok {
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	ctx := r.Context()
	version, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset.ID, ID: versionID})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	images, err := h.Queries.ListAllAssetVersionImageFiles(ctx, db.ListAllAssetVersionImageFilesParams{
		WorkspaceID: ws, AssetID: asset.ID, VersionID: version.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list dataset images")
		return
	}
	lockedIDs, err := h.Queries.ListLockedFileIDsForVersion(ctx, db.ListLockedFileIDsForVersionParams{
		WorkspaceID: ws, VersionID: version.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check locked dataset images")
		return
	}
	lockedSet := make(map[string]bool, len(lockedIDs))
	for _, id := range lockedIDs {
		lockedSet[uuidToString(id)] = true
	}
	var specResp any
	if row, err := h.Queries.GetAnnotationSpecByVersion(ctx, db.GetAnnotationSpecByVersionParams{WorkspaceID: ws, VersionID: version.ID}); err == nil {
		specResp = formatAnnotationSpec(row)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to read annotation spec")
		return
	}
	imageRows := make([]map[string]any, 0, len(images))
	availableCount := 0
	for _, img := range images {
		id := uuidToString(img.ID)
		locked := lockedSet[id]
		if !locked {
			availableCount++
		}
		imageRows = append(imageRows, map[string]any{
			"id":            id,
			"relative_path": img.RelativePath,
			"content_type":  img.ContentType,
			"size_bytes":    img.SizeBytes.Int64,
			"width":         img.MediaWidth.Int32,
			"height":        img.MediaHeight.Int32,
			"locked":        locked,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset_id":        uuidToString(asset.ID),
		"version_id":      uuidToString(version.ID),
		"spec":            specResp,
		"total_images":    len(images),
		"available_count": availableCount,
		"images":          imageRows,
	})
}

// SaveAnnotationSpec creates or updates the label specification for a dataset version.
func (h *Handler) SaveAnnotationSpec(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	asset, ok := h.assetTarget(w, r, ws)
	if !ok {
		return
	}
	if asset.Kind != "dataset" || asset.ArchivedAt.Valid {
		writeError(w, http.StatusBadRequest, "select an active dataset asset")
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	ctx := r.Context()
	version, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset.ID, ID: versionID})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if version.PublicationStatus != "published" || version.VerificationStatus != "verified" {
		writeError(w, http.StatusBadRequest, "dataset version must be published and verified before configuring annotation")
		return
	}
	var payload annotation.SpecPayload
	if !decodeNativeSessionRequest(w, r, &payload) {
		return
	}
	normalized, err := annotation.ValidateSpec(payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	labelsRaw, _ := json.Marshal(normalized.Labels)
	row, err := h.Queries.UpsertAnnotationSpec(ctx, db.UpsertAnnotationSpecParams{
		ID:            pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:   ws,
		ProjectID:     asset.ProjectID,
		AssetID:       asset.ID,
		VersionID:     version.ID,
		SpecVersion:   normalized.SpecVersion,
		Instructions:  normalized.Instructions,
		GeometryTypes: normalized.GeometryTypes,
		Labels:        labelsRaw,
		AllowEmpty:    normalized.AllowEmpty,
		CreatedBy:     actor,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save annotation specification")
		return
	}
	writeJSON(w, http.StatusOK, formatAnnotationSpec(row))
}

func formatAnnotationSpec(row db.AnnotationSpec) map[string]any {
	var labels []annotation.LabelDefinition
	_ = json.Unmarshal(row.Labels, &labels)
	if labels == nil {
		labels = []annotation.LabelDefinition{}
	}
	return map[string]any{
		"id":             uuidToString(row.ID),
		"workspace_id":   uuidToString(row.WorkspaceID),
		"project_id":     uuidToString(row.ProjectID),
		"asset_id":       uuidToString(row.AssetID),
		"version_id":     uuidToString(row.VersionID),
		"spec_version":   row.SpecVersion,
		"instructions":   row.Instructions,
		"geometry_types": row.GeometryTypes,
		"labels":         labels,
		"allow_empty":    row.AllowEmpty,
		"revision":       row.Revision,
		"updated_at":     timestampToString(row.UpdatedAt),
	}
}

// ListAnnotationTasks lists built-in annotation tasks in the workspace.
func (h *Handler) ListAnnotationTasks(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	var versionID, projectID, chatSessionID, issueID, annotatorID, reviewerID pgtype.UUID
	parseOpt := func(param string, target *pgtype.UUID) bool {
		raw := strings.TrimSpace(q.Get(param))
		if raw == "" {
			return true
		}
		id, ok := parseUUIDOrBadRequest(w, raw, param)
		if !ok {
			return false
		}
		*target = id
		return true
	}
	if !parseOpt("version_id", &versionID) || !parseOpt("project_id", &projectID) ||
		!parseOpt("chat_session_id", &chatSessionID) || !parseOpt("issue_id", &issueID) ||
		!parseOpt("annotator_id", &annotatorID) || !parseOpt("reviewer_id", &reviewerID) {
		return
	}
	rows, err := h.Queries.ListAnnotationTasks(r.Context(), db.ListAnnotationTasksParams{
		WorkspaceID:   ws,
		VersionID:     versionID,
		ProjectID:     projectID,
		ChatSessionID: chatSessionID,
		IssueID:       issueID,
		AnnotatorID:   annotatorID,
		ReviewerID:    reviewerID,
		Status:        strings.TrimSpace(q.Get("status")),
		PageLimit:     100,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list annotation tasks")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, formatAnnotationTaskRow(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func formatAnnotationTaskRow(row db.ListAnnotationTasksRow) map[string]any {
	var spec annotation.SpecPayload
	_ = json.Unmarshal(row.SpecSnapshot, &spec)
	return map[string]any{
		"id":                uuidToString(row.ID),
		"workspace_id":      uuidToString(row.WorkspaceID),
		"project_id":        uuidToString(row.ProjectID),
		"chat_session_id":   uuidToString(row.ChatSessionID),
		"issue_id":          uuidToString(row.IssueID),
		"asset_id":          uuidToString(row.AssetID),
		"asset_name":        row.AssetName,
		"version_id":        uuidToString(row.VersionID),
		"version_label":     row.VersionLabel,
		"spec_id":           uuidToString(row.SpecID),
		"title":             row.Title,
		"annotator_id":      uuidToString(row.AnnotatorID),
		"reviewer_id":       uuidToString(row.ReviewerID),
		"status":            row.Status,
		"spec":              spec,
		"total_items":       row.TotalItems,
		"completed_items":   row.CompletedItems,
		"approved_items":    row.ApprovedItems,
		"output_version_id": uuidToString(row.OutputVersionID),
		"revision":          row.Revision,
		"created_by":        uuidToString(row.CreatedBy),
		"created_by_type":   row.CreatedByType,
		"created_at":        timestampToString(row.CreatedAt),
		"updated_at":        timestampToString(row.UpdatedAt),
	}
}

func formatAnnotationTask(row db.AnnotationTask) map[string]any {
	var spec annotation.SpecPayload
	_ = json.Unmarshal(row.SpecSnapshot, &spec)
	proposed := make([]string, 0, len(row.ProposedFileIds))
	for _, id := range row.ProposedFileIds {
		proposed = append(proposed, uuidToString(id))
	}
	return map[string]any{
		"id":                uuidToString(row.ID),
		"workspace_id":      uuidToString(row.WorkspaceID),
		"project_id":        uuidToString(row.ProjectID),
		"chat_session_id":   uuidToString(row.ChatSessionID),
		"issue_id":          uuidToString(row.IssueID),
		"asset_id":          uuidToString(row.AssetID),
		"version_id":        uuidToString(row.VersionID),
		"spec_id":           uuidToString(row.SpecID),
		"title":             row.Title,
		"annotator_id":      uuidToString(row.AnnotatorID),
		"reviewer_id":       uuidToString(row.ReviewerID),
		"status":            row.Status,
		"spec":              spec,
		"proposed_file_ids": proposed,
		"total_items":       row.TotalItems,
		"completed_items":   row.CompletedItems,
		"approved_items":    row.ApprovedItems,
		"output_version_id": uuidToString(row.OutputVersionID),
		"revision":          row.Revision,
		"created_by":        uuidToString(row.CreatedBy),
		"created_by_type":   row.CreatedByType,
		"created_at":        timestampToString(row.CreatedAt),
		"updated_at":        timestampToString(row.UpdatedAt),
	}
}

func formatAnnotationItem(row db.AnnotationTaskItem) map[string]any {
	var marks []annotation.Mark
	_ = json.Unmarshal(row.Marks, &marks)
	if marks == nil {
		marks = []annotation.Mark{}
	}
	var aiDraft []annotation.Mark
	_ = json.Unmarshal(row.AiDraft, &aiDraft)
	if aiDraft == nil {
		aiDraft = []annotation.Mark{}
	}
	var aiMeta any
	if len(row.AiDraftMeta) > 0 {
		_ = json.Unmarshal(row.AiDraftMeta, &aiMeta)
	}
	return map[string]any{
		"id":            uuidToString(row.ID),
		"task_id":       uuidToString(row.TaskID),
		"version_id":    uuidToString(row.VersionID),
		"asset_file_id": uuidToString(row.AssetFileID),
		"ordinal":       row.Ordinal,
		"relative_path": row.RelativePath,
		"width":         row.ImageWidth,
		"height":        row.ImageHeight,
		"status":        row.Status,
		"is_negative":   row.IsNegative,
		"marks":         marks,
		"ai_draft":      aiDraft,
		"ai_draft_meta": aiMeta,
		"review_note":   row.ReviewNote,
		"reviewed_by":   uuidToString(row.ReviewedBy),
		"reviewed_at":   timestampToString(row.ReviewedAt),
		"revision":      row.Revision,
		"updated_at":    timestampToString(row.UpdatedAt),
	}
}

type createAnnotationTaskRequest struct {
	AssetID     string                  `json:"asset_id"`
	VersionID   string                  `json:"version_id"`
	Title       string                  `json:"title"`
	AnnotatorID string                  `json:"annotator_id"`
	ReviewerID  string                  `json:"reviewer_id"`
	FileIDs     []string                `json:"file_ids,omitempty"`
	Spec        *annotation.SpecPayload `json:"spec,omitempty"`
	OperationID string                  `json:"operation_id,omitempty"`
}

// CreateAnnotationTask creates a built-in annotation task for a published,
// verified dataset version and atomically locks the selected image files.
func (h *Handler) CreateAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	var req createAnnotationTaskRequest
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	taskRow, items, status, errMsg := h.createAnnotationTaskInternal(r.Context(), ws, actor, "member", pgtype.UUID{}, pgtype.UUID{}, req, false)
	if status != 0 {
		writeError(w, status, errMsg)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"task":  formatAnnotationTask(taskRow),
		"items": items,
	})
}

func (h *Handler) createAnnotationTaskInternal(
	ctx context.Context,
	ws pgtype.UUID,
	actor pgtype.UUID,
	actorType string,
	chatSessionID pgtype.UUID,
	issueID pgtype.UUID,
	req createAnnotationTaskRequest,
	proposedOnly bool,
) (db.AnnotationTask, []map[string]any, int, string) {
	assetUUID, err := uuid.Parse(strings.TrimSpace(req.AssetID))
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "invalid asset_id"
	}
	versionUUID, err := uuid.Parse(strings.TrimSpace(req.VersionID))
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "invalid version_id"
	}
	annotatorUUID, err := uuid.Parse(strings.TrimSpace(req.AnnotatorID))
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "invalid annotator_id"
	}
	reviewerUUID, err := uuid.Parse(strings.TrimSpace(req.ReviewerID))
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "invalid reviewer_id"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 200 {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "title must be 1–200 characters"
	}
	var opID pgtype.UUID
	if strings.TrimSpace(req.OperationID) != "" {
		parsedOp, err := uuid.Parse(strings.TrimSpace(req.OperationID))
		if err != nil {
			return db.AnnotationTask{}, nil, http.StatusBadRequest, "invalid operation_id"
		}
		opID = pgtype.UUID{Bytes: parsedOp, Valid: true}
		if existing, err := h.Queries.GetAnnotationTaskByOperation(ctx, db.GetAnnotationTaskByOperationParams{WorkspaceID: ws, CreateOperationID: opID}); err == nil {
			return existing, nil, 0, ""
		}
	}

	assetID := pgtype.UUID{Bytes: assetUUID, Valid: true}
	versionID := pgtype.UUID{Bytes: versionUUID, Valid: true}
	annotatorID := pgtype.UUID{Bytes: annotatorUUID, Valid: true}
	reviewerID := pgtype.UUID{Bytes: reviewerUUID, Valid: true}

	if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: annotatorID, WorkspaceID: ws}); err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "annotator must be a workspace member"
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: reviewerID, WorkspaceID: ws}); err != nil {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "reviewer must be a workspace member"
	}

	asset, err := h.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil || asset.Kind != "dataset" || asset.ArchivedAt.Valid {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "select an active dataset asset"
	}
	version, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: versionID})
	if err != nil || version.PublicationStatus != "published" || version.VerificationStatus != "verified" {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "dataset version must be published and verified"
	}

	// Resolve or upsert specification.
	var specPayload annotation.SpecPayload
	var specID pgtype.UUID
	if req.Spec != nil {
		normalized, err := annotation.ValidateSpec(*req.Spec)
		if err != nil {
			return db.AnnotationTask{}, nil, http.StatusBadRequest, err.Error()
		}
		specPayload = normalized
		if !proposedOnly {
			labelsRaw, _ := json.Marshal(normalized.Labels)
			specRow, err := h.Queries.UpsertAnnotationSpec(ctx, db.UpsertAnnotationSpecParams{
				ID:            pgtype.UUID{Bytes: uuid.New(), Valid: true},
				WorkspaceID:   ws,
				ProjectID:     asset.ProjectID,
				AssetID:       asset.ID,
				VersionID:     version.ID,
				SpecVersion:   normalized.SpecVersion,
				Instructions:  normalized.Instructions,
				GeometryTypes: normalized.GeometryTypes,
				Labels:        labelsRaw,
				AllowEmpty:    normalized.AllowEmpty,
				CreatedBy:     actor,
			})
			if err != nil {
				return db.AnnotationTask{}, nil, http.StatusInternalServerError, "failed to save annotation specification"
			}
			specID = specRow.ID
		} else {
			specID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		}
	} else {
		specRow, err := h.Queries.GetAnnotationSpecByVersion(ctx, db.GetAnnotationSpecByVersionParams{WorkspaceID: ws, VersionID: version.ID})
		if err != nil {
			return db.AnnotationTask{}, nil, http.StatusBadRequest, "configure an annotation specification (labels & geometry types) first or pass spec in request"
		}
		specID = specRow.ID
		var labels []annotation.LabelDefinition
		_ = json.Unmarshal(specRow.Labels, &labels)
		specPayload = annotation.SpecPayload{
			SpecVersion:   specRow.SpecVersion,
			Instructions:  specRow.Instructions,
			GeometryTypes: specRow.GeometryTypes,
			Labels:        labels,
			AllowEmpty:    specRow.AllowEmpty,
		}
	}

	allImages, err := h.Queries.ListAllAssetVersionImageFiles(ctx, db.ListAllAssetVersionImageFilesParams{
		WorkspaceID: ws, AssetID: asset.ID, VersionID: version.ID,
	})
	if err != nil || len(allImages) == 0 {
		return db.AnnotationTask{}, nil, http.StatusBadRequest, "dataset version contains no image files"
	}

	lockedIDs, err := h.Queries.ListLockedFileIDsForVersion(ctx, db.ListLockedFileIDsForVersionParams{
		WorkspaceID: ws, VersionID: version.ID,
	})
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusInternalServerError, "failed to inspect active image locks"
	}
	lockedSet := make(map[string]bool, len(lockedIDs))
	for _, id := range lockedIDs {
		lockedSet[uuidToString(id)] = true
	}

	selectedImages := make([]db.AssetFile, 0, len(allImages))
	if len(req.FileIDs) == 0 {
		for _, img := range allImages {
			if !lockedSet[uuidToString(img.ID)] {
				selectedImages = append(selectedImages, img)
			}
		}
	} else {
		byID := make(map[string]db.AssetFile, len(allImages))
		for _, img := range allImages {
			byID[uuidToString(img.ID)] = img
		}
		seen := map[string]bool{}
		for _, rawID := range req.FileIDs {
			img, ok := byID[rawID]
			if !ok {
				return db.AnnotationTask{}, nil, http.StatusBadRequest, fmt.Sprintf("image file %s not found in dataset version", rawID)
			}
			if seen[rawID] {
				continue
			}
			if lockedSet[rawID] {
				return db.AnnotationTask{}, nil, http.StatusConflict, fmt.Sprintf("image %s is already occupied by an active annotation task", img.RelativePath)
			}
			seen[rawID] = true
			selectedImages = append(selectedImages, img)
		}
	}
	if len(selectedImages) == 0 {
		return db.AnnotationTask{}, nil, http.StatusConflict, "no unlocked images available in this dataset version"
	}

	specSnapshotRaw, _ := json.Marshal(specPayload)
	proposedFileIDs := make([]pgtype.UUID, 0, len(selectedImages))
	for _, img := range selectedImages {
		proposedFileIDs = append(proposedFileIDs, img.ID)
	}

	statusStr := "draft"
	if proposedOnly {
		statusStr = "proposed"
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusInternalServerError, "cannot start annotation task transaction"
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	taskID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	taskRow, err := q.CreateAnnotationTask(ctx, db.CreateAnnotationTaskParams{
		ID:                taskID,
		WorkspaceID:       ws,
		ProjectID:         asset.ProjectID,
		ChatSessionID:     chatSessionID,
		IssueID:           issueID,
		AssetID:           asset.ID,
		VersionID:         version.ID,
		SpecID:            specID,
		Title:             title,
		AnnotatorID:       annotatorID,
		ReviewerID:        reviewerID,
		Status:            statusStr,
		SpecSnapshot:      specSnapshotRaw,
		ProposedFileIds:   proposedFileIDs,
		TotalItems:        int32(len(selectedImages)),
		CreateOperationID: opID,
		CreatedBy:         actor,
		CreatedByType:     actorType,
	})
	if err != nil {
		return db.AnnotationTask{}, nil, http.StatusConflict, "cannot create annotation task (duplicate operation or conflict)"
	}

	itemOut := make([]map[string]any, 0, len(selectedImages))
	if !proposedOnly {
		for idx, img := range selectedImages {
			wPx, hPx := int(img.MediaWidth.Int32), int(img.MediaHeight.Int32)
			if wPx <= 0 || hPx <= 0 {
				wPx, hPx = h.resolveManagedImageDimensions(ctx, ws, asset.ID, version.ID, img.ID)
			}
			itemRow, err := q.CreateAnnotationTaskItem(ctx, db.CreateAnnotationTaskItemParams{
				ID:           pgtype.UUID{Bytes: uuid.New(), Valid: true},
				WorkspaceID:  ws,
				TaskID:       taskRow.ID,
				VersionID:    version.ID,
				AssetFileID:  img.ID,
				Ordinal:      int32(idx + 1),
				RelativePath: img.RelativePath,
				ImageWidth:   int32(max(1, wPx)),
				ImageHeight:  int32(max(1, hPx)),
			})
			if err != nil {
				return db.AnnotationTask{}, nil, http.StatusConflict, fmt.Sprintf("image %s was concurrently locked by another task", img.RelativePath)
			}
			itemOut = append(itemOut, formatAnnotationItem(itemRow))
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return db.AnnotationTask{}, nil, http.StatusInternalServerError, "failed to commit annotation task"
	}
	return taskRow, itemOut, 0, ""
}

func (h *Handler) resolveManagedImageDimensions(ctx context.Context, ws, assetID, versionID, fileID pgtype.UUID) (int, int) {
	if h.AssetTransfers == nil || h.AssetTransfers.Bytes == nil {
		return 1, 1
	}
	receipt, err := h.Queries.GetActiveAssetObjectReceipt(ctx, db.GetActiveAssetObjectReceiptParams{
		WorkspaceID: ws, AssetID: assetID, VersionID: versionID, FileID: fileID,
	})
	if err != nil {
		return 1, 1
	}
	rc, err := h.AssetTransfers.OpenBytes(ctx, receipt.ObjectKey)
	if err != nil {
		return 1, 1
	}
	defer rc.Close()
	cfg, _, err := image.DecodeConfig(rc)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 1, 1
	}
	_ = h.Queries.UpdateAssetFileDimensions(ctx, db.UpdateAssetFileDimensionsParams{
		WorkspaceID: ws, AssetID: assetID, VersionID: versionID, ID: fileID,
		MediaWidth: pgtype.Int4{Int32: int32(cfg.Width), Valid: true}, MediaHeight: pgtype.Int4{Int32: int32(cfg.Height), Valid: true},
	})
	return cfg.Width, cfg.Height
}

// ConfirmAnnotationTask converts an agent-proposed annotation task into an active
// draft task and atomically locks its selected image files.
func (h *Handler) ConfirmAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot confirm task")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.Status != "proposed" {
		writeError(w, http.StatusConflict, "only proposed tasks can be confirmed")
		return
	}

	// Ensure spec is persisted for the version as well.
	var spec annotation.SpecPayload
	if err := json.Unmarshal(task.SpecSnapshot, &spec); err == nil && len(spec.Labels) > 0 {
		labelsRaw, _ := json.Marshal(spec.Labels)
		_, _ = q.UpsertAnnotationSpec(ctx, db.UpsertAnnotationSpecParams{
			ID: task.SpecID, WorkspaceID: ws, ProjectID: task.ProjectID, AssetID: task.AssetID, VersionID: task.VersionID,
			SpecVersion: spec.SpecVersion, Instructions: spec.Instructions, GeometryTypes: spec.GeometryTypes,
			Labels: labelsRaw, AllowEmpty: spec.AllowEmpty, CreatedBy: actor,
		})
	}

	allImages, err := q.ListAllAssetVersionImageFiles(ctx, db.ListAllAssetVersionImageFilesParams{
		WorkspaceID: ws, AssetID: task.AssetID, VersionID: task.VersionID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load version images")
		return
	}
	byID := make(map[string]db.AssetFile, len(allImages))
	for _, img := range allImages {
		byID[uuidToString(img.ID)] = img
	}

	created := 0
	for _, fid := range task.ProposedFileIds {
		img, exists := byID[uuidToString(fid)]
		if !exists {
			continue
		}
		wPx, hPx := int(img.MediaWidth.Int32), int(img.MediaHeight.Int32)
		if wPx <= 0 || hPx <= 0 {
			wPx, hPx = h.resolveManagedImageDimensions(ctx, ws, task.AssetID, task.VersionID, img.ID)
		}
		created++
		if _, err := q.CreateAnnotationTaskItem(ctx, db.CreateAnnotationTaskItemParams{
			ID:           pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:  ws,
			TaskID:       task.ID,
			VersionID:    task.VersionID,
			AssetFileID:  img.ID,
			Ordinal:      int32(created),
			RelativePath: img.RelativePath,
			ImageWidth:   int32(max(1, wPx)),
			ImageHeight:  int32(max(1, hPx)),
		}); err != nil {
			writeError(w, http.StatusConflict, fmt.Sprintf("image %s is already occupied by another task", img.RelativePath))
			return
		}
	}
	if created == 0 {
		writeError(w, http.StatusConflict, "no images available to lock for this task")
		return
	}
	updated, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: task.ID, Status: "draft", TotalItems: int32(created), CompletedItems: 0, ApprovedItems: 0, Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: task.ID, ActorID: actor, Action: "confirm_task", TaskRevision: updated.Revision,
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit confirmation")
		return
	}
	writeJSON(w, http.StatusOK, formatAnnotationTask(updated))
}

// GetAnnotationTask returns a single task with its review timeline.
func (h *Handler) GetAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	ctx := r.Context()
	task, err := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	events, _ := h.Queries.ListAnnotationReviewEvents(ctx, db.ListAnnotationReviewEventsParams{WorkspaceID: ws, TaskID: task.ID})
	writeJSON(w, http.StatusOK, map[string]any{
		"task":   formatAnnotationTask(task),
		"events": events,
	})
}

// ListAnnotationTaskItems returns paginated items for an annotation task.
func (h *Handler) ListAnnotationTaskItems(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	limit := int32(200)
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 2000 {
			limit = int32(n)
		}
	}
	offset := int32(0)
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = int32(n)
		}
	}
	rows, err := h.Queries.ListAnnotationTaskItems(r.Context(), db.ListAnnotationTaskItemsParams{
		WorkspaceID: ws, TaskID: taskID, Status: strings.TrimSpace(r.URL.Query().Get("status")),
		PageLimit: limit, PageOffset: offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list task items")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, formatAnnotationItem(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// SaveAnnotationTaskItem persists human annotations (2D bbox, polygon, mask, or
// explicit negative sample) for one image item with optimistic revision check.
func (h *Handler) SaveAnnotationTaskItem(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	itemID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "itemId"), "item_id")
	if !ok {
		return
	}
	var req struct {
		Revision   int64             `json:"revision"`
		IsNegative bool              `json:"is_negative"`
		Marks      []annotation.Mark `json:"marks"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot open annotation item")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.AnnotatorID != actor {
		writeError(w, http.StatusForbidden, "only the assigned annotator can edit annotations")
		return
	}
	if task.Status != "draft" && task.Status != "in_progress" && task.Status != "returned" {
		writeError(w, http.StatusConflict, "task is not editable in its current status")
		return
	}
	item, err := q.LockAnnotationTaskItem(ctx, db.LockAnnotationTaskItemParams{WorkspaceID: ws, TaskID: taskID, ID: itemID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation item not found")
		return
	}
	if req.Revision != 0 && item.Revision != req.Revision {
		writeError(w, http.StatusConflict, "annotation item changed concurrently; refresh and retry")
		return
	}
	var spec annotation.SpecPayload
	if err := json.Unmarshal(task.SpecSnapshot, &spec); err != nil {
		writeError(w, http.StatusInternalServerError, "corrupt task specification")
		return
	}
	validated, err := annotation.ValidateMarks(spec, int(item.ImageWidth), int(item.ImageHeight), req.Marks, req.IsNegative, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	marksRaw, _ := json.Marshal(validated)
	nextItemStatus := "unannotated"
	if req.IsNegative || len(validated) > 0 {
		nextItemStatus = "draft"
	}
	updatedItem, err := q.UpdateAnnotationTaskItemMarks(ctx, db.UpdateAnnotationTaskItemMarksParams{
		WorkspaceID: ws, TaskID: taskID, ID: itemID,
		Status: nextItemStatus, IsNegative: req.IsNegative, Marks: marksRaw,
		UpdatedBy: actor, Revision: item.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "annotation item changed concurrently")
		return
	}

	allItems, _ := q.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: taskID})
	completed, approved := countTaskProgress(allItems)
	nextTaskStatus := task.Status
	if nextTaskStatus == "draft" && completed > 0 {
		nextTaskStatus = "in_progress"
	}
	updatedTask, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: taskID, Status: nextTaskStatus,
		TotalItems: int32(len(allItems)), CompletedItems: int32(completed), ApprovedItems: int32(approved),
		Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "annotation task changed concurrently")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save annotation item")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"item": formatAnnotationItem(updatedItem),
		"task": formatAnnotationTask(updatedTask),
	})
}

func countTaskProgress(items []db.AnnotationTaskItem) (completed int, approved int) {
	for _, it := range items {
		if it.Status == "draft" || it.Status == "submitted" || it.Status == "approved" {
			completed++
		}
		if it.Status == "approved" {
			approved++
		}
	}
	return completed, approved
}

// UploadAnnotationMask stores an overflow binary PNG mask (> 64 KiB RLE) in
// managed asset storage and returns its object_key and sha256 for png_ref marks.
func (h *Handler) UploadAnnotationMask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	itemID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "itemId"), "item_id")
	if !ok {
		return
	}
	task, err := h.Queries.GetAnnotationTask(r.Context(), db.GetAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.AnnotatorID != actor {
		writeError(w, http.StatusForbidden, "only the assigned annotator can upload masks")
		return
	}
	item, err := h.Queries.GetAnnotationTaskItem(r.Context(), db.GetAnnotationTaskItemParams{WorkspaceID: ws, TaskID: taskID, ID: itemID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation item not found")
		return
	}
	data, err := io.ReadAll(io.LimitReader(http.MaxBytesReader(w, r.Body, maxExternalMaskBytes+1), maxExternalMaskBytes+1))
	if err != nil || int64(len(data)) > maxExternalMaskBytes || len(data) == 0 {
		writeError(w, http.StatusBadRequest, "mask PNG is empty or exceeds 20 MiB")
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" || cfg.Width != int(item.ImageWidth) || cfg.Height != int(item.ImageHeight) {
		writeError(w, http.StatusBadRequest, "mask must be a PNG matching the image dimensions")
		return
	}
	key := fmt.Sprintf("annotation-masks/%s/%s/%s/%s.png", uuidToString(ws), uuidToString(taskID), uuidToString(itemID), uuid.NewString())
	receipt, err := svc.StoreBytes(r.Context(), key, data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store mask PNG")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"object_key": receipt.Key,
		"sha256":     receipt.SHA256,
		"size_bytes": receipt.Size,
		"width":      cfg.Width,
		"height":     cfg.Height,
	})
}

// DownloadAnnotationMask streams a stored overflow mask PNG for canvas display.
func (h *Handler) DownloadAnnotationMask(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil || svc.Bytes == nil {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	itemID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "itemId"), "item_id")
	if !ok {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("object_key"))
	expectedPrefix := service.AnnotationMaskObjectKeyPrefix(ws, taskID, itemID)
	if !strings.HasPrefix(key, expectedPrefix) || strings.Contains(key, "..") {
		writeError(w, http.StatusForbidden, "invalid mask object key")
		return
	}
	rc, err := svc.OpenBytes(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, "mask object not found")
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = io.Copy(w, rc)
}

// SubmitAnnotationTask submits a completed task for human review.
func (h *Handler) SubmitAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot submit task")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.AnnotatorID != actor {
		writeError(w, http.StatusForbidden, "only the assigned annotator can submit for review")
		return
	}
	if task.Status != "draft" && task.Status != "in_progress" && task.Status != "returned" {
		writeError(w, http.StatusConflict, "task cannot be submitted in its current status")
		return
	}
	items, err := q.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: taskID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load items")
		return
	}
	var spec annotation.SpecPayload
	_ = json.Unmarshal(task.SpecSnapshot, &spec)
	if !spec.AllowEmpty {
		var incomplete []string
		for _, it := range items {
			if it.Status == "unannotated" {
				incomplete = append(incomplete, it.RelativePath)
			}
		}
		if len(incomplete) > 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("complete all images before submitting (%d remaining, e.g. %s)", len(incomplete), incomplete[0]))
			return
		}
	}
	if err := q.SubmitAllTaskItems(ctx, db.SubmitAllTaskItemsParams{WorkspaceID: ws, TaskID: taskID}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to submit items")
		return
	}
	_, approved := countTaskProgress(items)
	updated, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: taskID, Status: "awaiting_review",
		TotalItems: int32(len(items)), CompletedItems: int32(len(items)), ApprovedItems: int32(approved),
		Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: taskID, ActorID: actor, Action: "submit", TaskRevision: updated.Revision,
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit submission")
		return
	}
	writeJSON(w, http.StatusOK, formatAnnotationTask(updated))
}

// ReviewAnnotationTaskItem records a human reviewer's approve/return decision on a single image.
func (h *Handler) ReviewAnnotationTaskItem(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	itemID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "itemId"), "item_id")
	if !ok {
		return
	}
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	if !req.Approve && strings.TrimSpace(req.Note) == "" {
		writeError(w, http.StatusBadRequest, "provide a reason when returning an image")
		return
	}

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot review item")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.ReviewerID != actor {
		writeError(w, http.StatusForbidden, "only the assigned reviewer can review annotations")
		return
	}
	if task.Status != "awaiting_review" {
		writeError(w, http.StatusConflict, "task must be awaiting_review")
		return
	}
	nextStatus := "returned"
	action := "return_item"
	if req.Approve {
		nextStatus = "approved"
		action = "approve_item"
	}
	updatedItem, err := q.ReviewAnnotationTaskItem(ctx, db.ReviewAnnotationTaskItemParams{
		WorkspaceID: ws, TaskID: taskID, ID: itemID, Status: nextStatus, ReviewNote: strings.TrimSpace(req.Note), ReviewedBy: actor,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation item not found")
		return
	}
	allItems, _ := q.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: taskID})
	completed, approved := countTaskProgress(allItems)
	updatedTask, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: taskID, Status: task.Status,
		TotalItems: int32(len(allItems)), CompletedItems: int32(completed), ApprovedItems: int32(approved),
		Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: taskID, ItemID: itemID,
		ActorID: actor, Action: action, TaskRevision: updatedTask.Revision, Note: strings.TrimSpace(req.Note),
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save item review")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"item": formatAnnotationItem(updatedItem),
		"task": formatAnnotationTask(updatedTask),
	})
}

// ReviewAnnotationTask finalizes human review on the task (approve all or return to annotator).
func (h *Handler) ReviewAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	var req struct {
		Approve         bool   `json:"approve"`
		ApproveAllItems bool   `json:"approve_all_items"`
		Note            string `json:"note"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	if !req.Approve && strings.TrimSpace(req.Note) == "" {
		writeError(w, http.StatusBadRequest, "provide a review note when returning a task")
		return
	}

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot review task")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.ReviewerID != actor {
		writeError(w, http.StatusForbidden, "only the assigned reviewer can review this task")
		return
	}
	if task.Status != "awaiting_review" {
		writeError(w, http.StatusConflict, "task must be awaiting_review")
		return
	}

	items, err := q.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: taskID})
	if err != nil || len(items) == 0 {
		writeError(w, http.StatusInternalServerError, "failed to load items")
		return
	}

	if req.Approve {
		for _, it := range items {
			if it.Status != "approved" {
				if !req.ApproveAllItems {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("image %s is not yet approved; approve all images first or pass approve_all_items=true", it.RelativePath))
					return
				}
				if _, err := q.ReviewAnnotationTaskItem(ctx, db.ReviewAnnotationTaskItemParams{
					WorkspaceID: ws, TaskID: taskID, ID: it.ID, Status: "approved", ReviewNote: strings.TrimSpace(req.Note), ReviewedBy: actor,
				}); err != nil {
					writeError(w, http.StatusInternalServerError, "failed to approve item")
					return
				}
			}
		}
		items, _ = q.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: taskID})
	}

	completed, approved := countTaskProgress(items)
	nextStatus := "returned"
	action := "return_task"
	if req.Approve {
		nextStatus = "approved"
		action = "approve_task"
	}
	updated, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: taskID, Status: nextStatus,
		TotalItems: int32(len(items)), CompletedItems: int32(completed), ApprovedItems: int32(approved),
		Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: taskID, ActorID: actor,
		Action: action, TaskRevision: updated.Revision, Note: strings.TrimSpace(req.Note),
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save review")
		return
	}
	writeJSON(w, http.StatusOK, formatAnnotationTask(updated))
}

// CancelAnnotationTask cancels an unpublished annotation task and releases all image locks.
func (h *Handler) CancelAnnotationTask(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot cancel task")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	task, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.Status == "published" || task.Status == "cancelled" {
		writeError(w, http.StatusConflict, "task cannot be cancelled")
		return
	}
	if err := q.ReleaseTaskItemLocks(ctx, db.ReleaseTaskItemLocksParams{WorkspaceID: ws, TaskID: taskID}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to release locks")
		return
	}
	updated, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: taskID, Status: "cancelled",
		TotalItems: task.TotalItems, CompletedItems: task.CompletedItems, ApprovedItems: task.ApprovedItems,
		Revision: task.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: taskID, ActorID: actor,
		Action: "cancel", TaskRevision: updated.Revision,
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit cancellation")
		return
	}
	writeJSON(w, http.StatusOK, formatAnnotationTask(updated))
}

// PublishAnnotatedVersion exports an approved annotation task into a new,
// immutable, verified, human-approved dataset asset version (derived_from the
// source version) that is immediately eligible for M3 training authorization.
func (h *Handler) PublishAnnotatedVersion(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, true) // owner/admin human only
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	var req struct {
		VersionLabel  string `json:"version_label"`
		SourceSummary string `json:"source_summary"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	label := strings.TrimSpace(req.VersionLabel)
	if label == "" || len(label) > 100 {
		writeError(w, http.StatusBadRequest, "provide a version_label (1–100 characters)")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	task, err := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: ws, ID: taskID})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if task.Status != "approved" {
		writeError(w, http.StatusConflict, "annotation task must be human-approved before publishing a labeled dataset version")
		return
	}
	items, err := h.Queries.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: task.ID})
	if err != nil || len(items) == 0 {
		writeError(w, http.StatusInternalServerError, "failed to load task items")
		return
	}
	var spec annotation.SpecPayload
	if err := json.Unmarshal(task.SpecSnapshot, &spec); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid task specification")
		return
	}

	// Verify every item has genuine human review evidence.
	exportItems := make([]annotation.ExportItem, 0, len(items))
	for _, it := range items {
		if it.Status != "approved" || !it.ReviewedBy.Valid || !it.ReviewedAt.Valid {
			writeError(w, http.StatusConflict, fmt.Sprintf("image %s lacks completed human review", it.RelativePath))
			return
		}
		var marks []annotation.Mark
		if err := json.Unmarshal(it.Marks, &marks); err != nil {
			writeError(w, http.StatusInternalServerError, "corrupt item marks")
			return
		}
		exportItems = append(exportItems, annotation.ExportItem{
			Ordinal:      int(it.Ordinal),
			AssetFileID:  uuidToString(it.AssetFileID),
			RelativePath: it.RelativePath,
			Width:        int(it.ImageWidth),
			Height:       int(it.ImageHeight),
			IsNegative:   it.IsNegative,
			Marks:        marks,
			ReviewedBy:   uuidToString(it.ReviewedBy),
			ReviewedAt:   timestampToString(it.ReviewedAt),
		})
	}

	exports, err := annotation.BuildExports(
		uuidToString(task.ID), uuidToString(task.VersionID),
		uuidToString(task.AnnotatorID), uuidToString(task.ReviewerID),
		spec, exportItems,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build dataset export: "+err.Error())
		return
	}

	// Load source files and receipts for zero-copy reuse. Page through every
	// source file: a single bounded page silently dropped images past the limit,
	// which then failed below as "lacks a verified managed object receipt".
	srcFiles, err := service.ListAllAssetFiles(ctx, h.Queries, ws, task.AssetID, task.VersionID)
	if err != nil {
		slog.Error("publish annotated version: read source files failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "version_id", uuidToString(task.VersionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read source files")
		return
	}
	srcFileByID := make(map[string]db.AssetFile, len(srcFiles))
	for _, f := range srcFiles {
		srcFileByID[uuidToString(f.ID)] = f
	}
	// Read outside the publish transaction without FOR SHARE. That is safe only
	// because the source version is published and verified (enforced when the
	// task is created) and receipts are detached solely by draft edits
	// (AssetService.retainDraftFiles). If published versions ever become
	// retractable or editable, re-read these FOR SHARE inside the transaction:
	// otherwise the sweeper could delete a source object between this read and
	// the commit that links the new version's receipts to it.
	srcReceipts, err := h.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{
		WorkspaceID: ws, AssetID: task.AssetID, VersionID: task.VersionID,
	})
	if err != nil {
		slog.Error("publish annotated version: read source receipts failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "version_id", uuidToString(task.VersionID))...)
		writeError(w, http.StatusInternalServerError, "failed to read source receipts")
		return
	}
	srcReceiptByFile := make(map[string]db.AssetObjectReceipt, len(srcReceipts))
	for _, rec := range srcReceipts {
		srcReceiptByFile[uuidToString(rec.FileID)] = rec
	}
	for _, it := range items {
		fidStr := uuidToString(it.AssetFileID)
		sf, okFile := srcFileByID[fidStr]
		sr, okRec := srcReceiptByFile[fidStr]
		if !okFile || !okRec || !sf.SizeBytes.Valid || !sf.Sha256.Valid || sf.SizeBytes.Int64 != sr.SizeBytes || sf.Sha256.String != sr.Sha256 {
			writeError(w, http.StatusConflict, fmt.Sprintf("source image %s lacks a verified managed object receipt", it.RelativePath))
			return
		}
	}

	newVersionUUID := uuid.New()
	newVersionID := pgtype.UUID{Bytes: newVersionUUID, Valid: true}

	type generatedArtifact struct {
		relPath     string
		role        string
		contentType string
		data        []byte
	}
	artifacts := []generatedArtifact{
		{relPath: "annotations/coco.json", role: "annotation", contentType: "application/json", data: exports.CocoJSON},
		{relPath: "annotations/label_map.json", role: "annotation", contentType: "application/json", data: exports.LabelMapJSON},
		{relPath: "annotations/review_receipt.json", role: "receipt", contentType: "application/json", data: exports.ReviewReceipt},
	}
	maskPaths := make([]string, 0, len(exports.MaskPNGs))
	for p := range exports.MaskPNGs {
		maskPaths = append(maskPaths, p)
	}
	slices.Sort(maskPaths)
	for _, p := range maskPaths {
		artifacts = append(artifacts, generatedArtifact{
			relPath: p, role: "mask", contentType: "image/png", data: exports.MaskPNGs[p],
		})
	}

	type storedArtifact struct {
		generatedArtifact
		fileID  pgtype.UUID
		storeID string
		key     string
		sha256  string
		size    int64
	}
	if svc.Bytes == nil {
		assetTransferError(w, service.ErrAssetStorageDisabled)
		return
	}
	// Register cleanup for every exported object before writing any of them.
	// StoreBytes runs outside the publish transaction, so without this a failure
	// anywhere before commit, or a crash, would orphan the bytes. The publish
	// transaction marks these intents complete; otherwise the sweeper reclaims
	// the objects once not_before passes. One hour comfortably exceeds the
	// 10-minute request deadline, so the sweeper never races a running publish.
	// Delete is idempotent, so intents for keys never written finish cleanly.
	type plannedArtifact struct {
		generatedArtifact
		fileID pgtype.UUID
		key    string
	}
	storeID := svc.Bytes.ID()
	cleanupNotBefore := pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}
	planned := make([]plannedArtifact, 0, len(artifacts))
	cleanupIDs := make([]pgtype.UUID, 0, len(artifacts))
	for _, art := range artifacts {
		fid := uuid.New()
		p := plannedArtifact{
			generatedArtifact: art,
			fileID:            pgtype.UUID{Bytes: fid, Valid: true},
			key:               fmt.Sprintf("assets/%s/%s/%s/%s", uuidToString(ws), uuidToString(task.AssetID), newVersionUUID.String(), fid.String()),
		}
		if err := h.Queries.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{
			ID: p.fileID, WorkspaceID: ws, StoreID: storeID, ObjectKey: p.key, NotBefore: cleanupNotBefore,
		}); err != nil {
			slog.Error("publish annotated version: schedule cleanup failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "object_key", p.key)...)
			writeError(w, http.StatusInternalServerError, "failed to reserve exported annotation artifact cleanup")
			return
		}
		planned = append(planned, p)
		cleanupIDs = append(cleanupIDs, p.fileID)
	}

	storedArtifacts := make([]storedArtifact, 0, len(planned))
	for _, p := range planned {
		receipt, err := svc.StoreBytes(ctx, p.key, p.data)
		if err != nil {
			slog.Error("publish annotated version: store artifact failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "rel_path", p.relPath)...)
			writeError(w, http.StatusInternalServerError, "failed to store exported annotation artifact")
			return
		}
		storedArtifacts = append(storedArtifacts, storedArtifact{
			generatedArtifact: p.generatedArtifact,
			fileID:            p.fileID,
			storeID:           receipt.StoreID,
			key:               receipt.Key,
			sha256:            receipt.SHA256,
			size:              receipt.Size,
		})
	}

	// Build dataset metadata reflecting reviewed labels and counts.
	classNames := make([]string, 0, len(spec.Labels))
	for _, l := range spec.Labels {
		classNames = append(classNames, l.Name)
	}
	sampleCount := int64(len(items))
	metaRaw, _ := json.Marshal(service.AssetMetadata{
		Format:      "coco",
		TaskType:    exports.Summary.TaskType,
		SampleCount: &sampleCount,
		Classes:     classNames,
		Metrics:     map[string]float64{},
	})
	summaryText := strings.TrimSpace(req.SourceSummary)
	if summaryText == "" {
		summaryText = fmt.Sprintf("Human-reviewed built-in annotation export from task %s (%d images, %d marks)", task.Title, exports.Summary.TotalImages, exports.Summary.TotalMarks)
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("publish annotated version: begin tx failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "cannot publish labeled version")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	lockedTask, err := q.LockAnnotationTask(ctx, db.LockAnnotationTaskParams{WorkspaceID: ws, ID: task.ID})
	if err != nil || lockedTask.Status != "approved" {
		writeError(w, http.StatusConflict, "annotation task status changed concurrently")
		return
	}
	if _, err := q.LockAsset(ctx, db.LockAssetParams{WorkspaceID: ws, ID: task.AssetID}); err != nil {
		slog.Error("publish annotated version: lock asset failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "asset_id", uuidToString(task.AssetID))...)
		writeError(w, http.StatusInternalServerError, "cannot lock asset")
		return
	}

	createdVersion, err := q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
		ID:            newVersionID,
		WorkspaceID:   ws,
		AssetID:       task.AssetID,
		Label:         label,
		Metadata:      metaRaw,
		SourceSummary: summaryText,
		CreatedBy:     actor,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "version label already exists; choose a unique version_label")
		return
	}

	// Zero-copy link all source images + their verified object receipts using
	// set-based batched INSERT ... SELECT queries instead of 4 round-trips per image.
	const publishSourceBatchSize = 5000
	for start := 0; start < len(items); start += publishSourceBatchSize {
		end := min(start+publishSourceBatchSize, len(items))
		batch := items[start:end]
		newFileIDs := make([]pgtype.UUID, len(batch))
		newReceiptIDs := make([]pgtype.UUID, len(batch))
		sourceFileIDs := make([]pgtype.UUID, len(batch))
		mediaWidths := make([]int32, len(batch))
		mediaHeights := make([]int32, len(batch))
		for i, it := range batch {
			newFileIDs[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
			newReceiptIDs[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
			sourceFileIDs[i] = it.AssetFileID
			mediaWidths[i] = it.ImageWidth
			mediaHeights[i] = it.ImageHeight
		}
		copiedFiles, err := q.BulkCopyAnnotatedSourceFiles(ctx, db.BulkCopyAnnotatedSourceFilesParams{
			WorkspaceID:     ws,
			AssetID:         task.AssetID,
			TargetVersionID: newVersionID,
			SourceVersionID: task.VersionID,
			NewFileIds:      newFileIDs,
			SourceFileIds:   sourceFileIDs,
			MediaWidths:     mediaWidths,
			MediaHeights:    mediaHeights,
		})
		if err != nil {
			slog.Error("publish annotated version: bulk copy source files failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "batch_size", len(batch))...)
			writeError(w, http.StatusInternalServerError, "failed to copy source image file declarations")
			return
		}
		if copiedFiles != int64(len(batch)) {
			writeError(w, http.StatusConflict, "one or more source image declarations disappeared concurrently")
			return
		}
		copiedReceipts, err := q.BulkCopyAnnotatedSourceReceipts(ctx, db.BulkCopyAnnotatedSourceReceiptsParams{
			WorkspaceID:     ws,
			AssetID:         task.AssetID,
			TargetVersionID: newVersionID,
			SourceVersionID: task.VersionID,
			NewReceiptIds:   newReceiptIDs,
			NewFileIds:      newFileIDs,
			SourceFileIds:   sourceFileIDs,
		})
		if err != nil {
			slog.Error("publish annotated version: bulk link source receipts failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "batch_size", len(batch))...)
			writeError(w, http.StatusInternalServerError, "failed to link source image receipts")
			return
		}
		if copiedReceipts != int64(len(batch)) {
			writeError(w, http.StatusConflict, "one or more source image receipts were detached concurrently")
			return
		}
	}

	// Register exported annotation files + receipts.
	for _, sa := range storedArtifacts {
		if err := q.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID:           sa.fileID,
			WorkspaceID:  ws,
			AssetID:      task.AssetID,
			VersionID:    newVersionID,
			RelativePath: sa.relPath,
			Role:         sa.role,
			SizeBytes:    pgtype.Int8{Int64: sa.size, Valid: true},
			Sha256:       pgtype.Text{String: sa.sha256, Valid: true},
			ContentType:  sa.contentType,
		}); err != nil {
			slog.Error("publish annotated version: register export file failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "rel_path", sa.relPath)...)
			writeError(w, http.StatusInternalServerError, "failed to register annotation export file")
			return
		}
		if _, err := q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, AssetID: task.AssetID, VersionID: newVersionID,
			FileID: sa.fileID, StoreID: sa.storeID, ObjectKey: sa.key, SizeBytes: sa.size, Sha256: sa.sha256,
		}); err != nil {
			slog.Error("publish annotated version: create export receipt failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "rel_path", sa.relPath)...)
			writeError(w, http.StatusInternalServerError, "failed to create annotation export receipt")
			return
		}
		if err := q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
			WorkspaceID: ws, ID: sa.fileID, SizeBytes: pgtype.Int8{Int64: sa.size, Valid: true}, Sha256: pgtype.Text{String: sa.sha256, Valid: true},
		}); err != nil {
			slog.Error("publish annotated version: verify export file failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "rel_path", sa.relPath)...)
			writeError(w, http.StatusInternalServerError, "failed to verify annotation export file")
			return
		}
	}

	// The exported objects now have live receipts; settle their pre-registered
	// cleanup in the same transaction. A count mismatch means the sweeper claimed
	// one, so its bytes may already be gone: fail closed rather than publish a
	// version that points at a deleted object.
	if n, err := q.CompleteAssetCleanupIntents(ctx, db.CompleteAssetCleanupIntentsParams{WorkspaceID: ws, Ids: cleanupIDs}); err != nil || n != int64(len(cleanupIDs)) {
		slog.Error("publish annotated version: settle artifact cleanup failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "settled", n, "expected", len(cleanupIDs))...)
		writeError(w, http.StatusInternalServerError, "failed to settle exported annotation artifact cleanup")
		return
	}

	// Establish lineage: labeled version derived_from source version.
	if err := q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, AssetID: task.AssetID,
		VersionID: newVersionID, SourceVersionID: task.VersionID, Kind: "derived_from",
	}); err != nil {
		slog.Error("publish annotated version: create lineage relation failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to record dataset lineage")
		return
	}

	// Recompute deterministic manifest digest via the shared asset manifest algorithm.
	verifiedVersion, err := service.RefreshAssetManifest(ctx, q, createdVersion)
	if err != nil || !verifiedVersion.ManifestDigest.Valid || verifiedVersion.VerificationStatus != "verified" {
		slog.Error("publish annotated version: verify manifest failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID), "verification_status", verifiedVersion.VerificationStatus)...)
		writeError(w, http.StatusInternalServerError, "failed to verify exported dataset manifest")
		return
	}

	publishedVersion, err := q.MarkAssetVersionPublishedApproved(ctx, db.MarkAssetVersionPublishedApprovedParams{
		WorkspaceID: ws, AssetID: task.AssetID, ID: newVersionID, ManifestDigest: verifiedVersion.ManifestDigest,
	})
	if err != nil {
		slog.Error("publish annotated version: finalize published version failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to finalize published dataset version")
		return
	}

	if err := q.ReleaseTaskItemLocks(ctx, db.ReleaseTaskItemLocksParams{WorkspaceID: ws, TaskID: task.ID}); err != nil {
		slog.Error("publish annotated version: release locks failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to release locks")
		return
	}
	updatedTask, err := q.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: task.ID, Status: "published",
		TotalItems: lockedTask.TotalItems, CompletedItems: lockedTask.CompletedItems, ApprovedItems: lockedTask.ApprovedItems,
		OutputVersionID: newVersionID, Revision: lockedTask.Revision,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "task changed concurrently")
		return
	}
	_, _ = q.CreateAnnotationReviewEvent(ctx, db.CreateAnnotationReviewEventParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: task.ID, ActorID: actor,
		Action: "publish_version", TaskRevision: updatedTask.Revision, Note: label,
	})
	if task.IssueID.Valid {
		if err := q.InsertAssetIssueLocation(ctx, db.InsertAssetIssueLocationParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: ws,
			AssetID:     task.AssetID,
			VersionID:   newVersionID,
			ReferenceID: task.IssueID,
			Description: "output:annotation",
		}); err != nil {
			slog.Error("publish annotated version: insert output issue location failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
			writeError(w, http.StatusInternalServerError, "failed to record annotation output location")
			return
		}
	}
	_ = q.TouchAsset(ctx, db.TouchAssetParams{WorkspaceID: ws, ID: task.AssetID})
	_ = q.CreateAssetAudit(ctx, db.CreateAssetAuditParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, AssetID: task.AssetID,
		VersionID: newVersionID, ActorID: actor, Action: "published_from_annotation", Revision: pgtype.Int8{Int64: publishedVersion.Revision, Valid: true},
	})

	if err := tx.Commit(ctx); err != nil {
		slog.Error("publish annotated version: commit tx failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to commit published version")
		return
	}
	assetEventPayload := map[string]any{
		"asset_id":   uuidToString(task.AssetID),
		"version_id": uuidToString(newVersionID),
	}
	if task.IssueID.Valid {
		assetEventPayload["issue_id"] = uuidToString(task.IssueID)
	}
	h.publish(protocol.EventAssetChanged, uuidToString(ws), "member", uuidToString(actor), assetEventPayload)
	writeJSON(w, http.StatusCreated, map[string]any{
		"task":                formatAnnotationTask(updatedTask),
		"version_id":          uuidToString(publishedVersion.ID),
		"version_label":       publishedVersion.Label,
		"publication_status":  publishedVersion.PublicationStatus,
		"verification_status": publishedVersion.VerificationStatus,
		"review_status":       publishedVersion.ReviewStatus,
		"manifest_digest":     publishedVersion.ManifestDigest.String,
		"export_summary":      exports.Summary,
	})
}

// HarnessAnnotation handles policy-scoped agent MCP calls for built-in annotation tools.
func (h *Handler) HarnessAnnotation(w http.ResponseWriter, r *http.Request) {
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

	switch req.Tool {
	case "annotation_get_spec":
		var args struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if json.Unmarshal(req.Arguments, &args) != nil {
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
		asset, err := h.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
		if err != nil || asset.Kind != "dataset" {
			writeError(w, http.StatusNotFound, "dataset asset not found")
			return
		}
		if snap != nil && snap.ProjectID != "" && uuidToString(asset.ProjectID) != snap.ProjectID {
			writeError(w, http.StatusForbidden, "dataset is outside the agent's bound project")
			return
		}
		images, _ := h.Queries.ListAllAssetVersionImageFiles(ctx, db.ListAllAssetVersionImageFilesParams{WorkspaceID: ws, AssetID: assetID, VersionID: versionID})
		locked, _ := h.Queries.ListLockedFileIDsForVersion(ctx, db.ListLockedFileIDsForVersionParams{WorkspaceID: ws, VersionID: versionID})
		var specResp any
		if row, err := h.Queries.GetAnnotationSpecByVersion(ctx, db.GetAnnotationSpecByVersionParams{WorkspaceID: ws, VersionID: versionID}); err == nil {
			specResp = formatAnnotationSpec(row)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"asset_id":        args.AssetID,
			"version_id":      args.VersionID,
			"spec":            specResp,
			"total_images":    len(images),
			"available_count": len(images) - len(locked),
		})

	case "annotation_list_tasks":
		var args struct {
			VersionID string `json:"version_id"`
			Status    string `json:"status"`
		}
		_ = json.Unmarshal(req.Arguments, &args)
		var versionID, projectID pgtype.UUID
		if args.VersionID != "" {
			id, ok := parseUUIDOrBadRequest(w, args.VersionID, "version_id")
			if !ok {
				return
			}
			versionID = id
		}
		if snap != nil && snap.ProjectID != "" {
			if id, err := uuid.Parse(snap.ProjectID); err == nil {
				projectID = pgtype.UUID{Bytes: id, Valid: true}
			}
		}
		rows, err := h.Queries.ListAnnotationTasks(ctx, db.ListAnnotationTasksParams{
			WorkspaceID: ws, VersionID: versionID, ProjectID: projectID, Status: args.Status, PageLimit: 50,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list tasks")
			return
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, formatAnnotationTaskRow(row))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})

	case "annotation_get_task":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if json.Unmarshal(req.Arguments, &args) != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		tid, ok := parseUUIDOrBadRequest(w, args.TaskID, "task_id")
		if !ok {
			return
		}
		row, err := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: ws, ID: tid})
		if err != nil {
			writeError(w, http.StatusNotFound, "annotation task not found")
			return
		}
		if snap != nil && snap.ProjectID != "" && uuidToString(row.ProjectID) != snap.ProjectID {
			writeError(w, http.StatusForbidden, "task is outside the agent's bound project")
			return
		}
		items, _ := h.Queries.ListAllAnnotationTaskItems(ctx, db.ListAllAnnotationTaskItemsParams{WorkspaceID: ws, TaskID: row.ID})
		itemOut := make([]map[string]any, 0, len(items))
		for _, it := range items {
			itemOut = append(itemOut, formatAnnotationItem(it))
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": formatAnnotationTask(row), "items": itemOut})

	case "annotation_propose_asset_import":
		var args struct {
			AttachmentID string `json:"attachment_id"`
			Name         string `json:"name"`
			VersionLabel string `json:"version_label"`
			ProjectID    string `json:"project_id"`
			AutoPublish  bool   `json:"auto_publish"`
		}
		if json.Unmarshal(req.Arguments, &args) != nil || strings.TrimSpace(args.Name) == "" {
			writeError(w, http.StatusBadRequest, "attachment_id and name are required")
			return
		}
		att, err := h.nativeAttachmentRecord(r, task, args.AttachmentID)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		data, err := h.readAttachmentBytes(ctx, att, assetZipMaxUploadSize)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		inspection, err := assetimport.InspectZip(bytes.NewReader(data), int64(len(data)), assetimport.MaxZipSingleImageBytes, "")
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		var projectID pgtype.UUID
		if snap != nil && snap.ProjectID != "" {
			pid, _ := uuid.Parse(snap.ProjectID)
			projectID = pgtype.UUID{Bytes: pid, Valid: true}
		} else if args.ProjectID != "" {
			pid, ok := parseUUIDOrBadRequest(w, args.ProjectID, "project_id")
			if !ok {
				return
			}
			projectID = pid
		}
		label := strings.TrimSpace(args.VersionLabel)
		if label == "" {
			label = "v1"
		}
		summaryRaw, _ := json.Marshal(map[string]any{
			"filename":          att.Filename,
			"archive_sha256":    inspection.ArchiveSHA256,
			"image_count":       len(inspection.Images),
			"skipped_count":     len(inspection.Skipped),
			"total_image_bytes": inspection.TotalImageBytes,
		})
		proposal, err := h.Queries.CreateAssetImportProposal(ctx, db.CreateAssetImportProposalParams{
			ID:                    pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:           ws,
			ProjectID:             projectID,
			ChatSessionID:         task.ChatSessionID,
			IssueID:               task.IssueID,
			AttachmentID:          att.ID,
			SuggestedName:         strings.TrimSpace(args.Name),
			SuggestedVersionLabel: label,
			SourceSummary:         fmt.Sprintf("Proposed from ZIP attachment %s (%d images)", att.Filename, len(inspection.Images)),
			AutoPublish:           args.AutoPublish,
			PreviewSummary:        summaryRaw,
			CreatedBy:             agent.ID,
			CreatedByType:         "agent",
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create asset import proposal")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"proposal_id":           uuidToString(proposal.ID),
			"status":                proposal.Status,
			"suggested_name":        proposal.SuggestedName,
			"suggested_version":     proposal.SuggestedVersionLabel,
			"image_count":           len(inspection.Images),
			"requires_human_action": "请等待人类成员在当前对话或工单确认卡上确认导入，确认后系统会将图片解包并校验写入资产存储。",
		})

	case "annotation_propose_task":
		var args struct {
			AssetID       string                       `json:"asset_id"`
			VersionID     string                       `json:"version_id"`
			Title         string                       `json:"title"`
			AnnotatorID   string                       `json:"annotator_id"`
			ReviewerID    string                       `json:"reviewer_id"`
			Instructions  string                       `json:"instructions"`
			GeometryTypes []string                     `json:"geometry_types"`
			AllowEmpty    *bool                        `json:"allow_empty"`
			Labels        []annotation.LabelDefinition `json:"labels"`
			FileIDs       []string                     `json:"file_ids"`
			OperationID   string                       `json:"operation_id"`
		}
		if json.Unmarshal(req.Arguments, &args) != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		var specPtr *annotation.SpecPayload
		if len(args.Labels) > 0 {
			allowEmpty := true
			if args.AllowEmpty != nil {
				allowEmpty = *args.AllowEmpty
			}
			specPtr = &annotation.SpecPayload{
				SpecVersion:   "v1",
				Instructions:  args.Instructions,
				GeometryTypes: args.GeometryTypes,
				Labels:        args.Labels,
				AllowEmpty:    allowEmpty,
			}
		}
		taskRow, _, status, errMsg := h.createAnnotationTaskInternal(ctx, ws, agent.ID, "agent", task.ChatSessionID, task.IssueID, createAnnotationTaskRequest{
			AssetID:     args.AssetID,
			VersionID:   args.VersionID,
			Title:       args.Title,
			AnnotatorID: args.AnnotatorID,
			ReviewerID:  args.ReviewerID,
			FileIDs:     args.FileIDs,
			Spec:        specPtr,
			OperationID: args.OperationID,
		}, true)
		if status != 0 {
			writeError(w, status, errMsg)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"task":                  formatAnnotationTask(taskRow),
			"requires_human_action": "请等待人类成员在当前对话或工单确认卡上确认该标注任务，确认后系统将锁定图片并开启标注工作台。",
		})

	case "annotation_save_ai_draft":
		var args struct {
			TaskID string            `json:"task_id"`
			ItemID string            `json:"item_id"`
			Marks  []annotation.Mark `json:"marks"`
			Note   string            `json:"note"`
		}
		if json.Unmarshal(req.Arguments, &args) != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		tid, ok := parseUUIDOrBadRequest(w, args.TaskID, "task_id")
		if !ok {
			return
		}
		iid, ok := parseUUIDOrBadRequest(w, args.ItemID, "item_id")
		if !ok {
			return
		}
		tRow, err := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: ws, ID: tid})
		if err != nil {
			writeError(w, http.StatusNotFound, "annotation task not found")
			return
		}
		if snap != nil && snap.ProjectID != "" && uuidToString(tRow.ProjectID) != snap.ProjectID {
			writeError(w, http.StatusForbidden, "task is outside the agent's bound project")
			return
		}
		if tRow.Status != "draft" && tRow.Status != "in_progress" && tRow.Status != "returned" {
			writeError(w, http.StatusConflict, "AI drafts can only be saved while task is draft, in_progress, or returned")
			return
		}
		iRow, err := h.Queries.GetAnnotationTaskItem(ctx, db.GetAnnotationTaskItemParams{WorkspaceID: ws, TaskID: tid, ID: iid})
		if err != nil {
			writeError(w, http.StatusNotFound, "annotation item not found")
			return
		}
		var spec annotation.SpecPayload
		if err := json.Unmarshal(tRow.SpecSnapshot, &spec); err != nil {
			writeError(w, http.StatusInternalServerError, "corrupt task spec")
			return
		}
		validated, err := annotation.ValidateMarks(spec, int(iRow.ImageWidth), int(iRow.ImageHeight), args.Marks, false, true)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		draftRaw, _ := json.Marshal(validated)
		metaRaw, _ := json.Marshal(map[string]any{
			"agent_id":     uuidToString(agent.ID),
			"run_id":       uuidToString(task.ID),
			"note":         strings.TrimSpace(args.Note),
			"generated_at": time.Now().UTC().Format(time.RFC3339),
			"mark_count":   len(validated),
		})
		updated, err := h.Queries.SaveAnnotationTaskItemAIDraft(ctx, db.SaveAnnotationTaskItemAIDraftParams{
			WorkspaceID: ws, TaskID: tid, ID: iid, AiDraft: draftRaw, AiDraftMeta: metaRaw,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save AI draft")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"item_id":    uuidToString(updated.ID),
			"mark_count": len(validated),
			"source":     annotation.OriginAIDraft,
		})

	case "annotation_find_matching_models":
		svc, ok := h.requireDataProcessingService(w)
		if !ok {
			return
		}
		var args struct {
			TaskID        string `json:"task_id"`
			MetricKey     string `json:"metric_key"`
			AllowSuperset *bool  `json:"allow_superset"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		tid, ok := parseUUIDOrBadRequest(w, args.TaskID, "task_id")
		if !ok {
			return
		}
		allowSuperset := true
		if args.AllowSuperset != nil {
			allowSuperset = *args.AllowSuperset
		}
		report, tRow, err := svc.FindMatchingModelsForTask(ctx, ws, tid, dataprocess.ModelMatchOptions{
			SelectionMode: dataprocess.ModelSelectionBestMatching,
			MetricKey:     strings.TrimSpace(args.MetricKey),
			AllowSuperset: allowSuperset,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if snap != nil && snap.ProjectID != "" && uuidToString(tRow.ProjectID) != snap.ProjectID {
			writeError(w, http.StatusForbidden, "task is outside the agent's bound project")
			return
		}
		writeJSON(w, http.StatusOK, report)

	case "annotation_propose_model_preannotate":
		var args struct {
			TaskID      string                         `json:"task_id"`
			Params      service.ModelPreannotateParams `json:"params"`
			Title       string                         `json:"title,omitempty"`
			OperationID string                         `json:"operation_id,omitempty"`
		}
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		var boundProj pgtype.UUID
		if snap != nil && snap.ProjectID != "" {
			if pid, err := uuid.Parse(snap.ProjectID); err == nil {
				boundProj = pgtype.UUID{Bytes: pid, Valid: true}
			}
		}
		prmRaw, _ := json.Marshal(args.Params)
		srcRaw, _ := json.Marshal(map[string]any{"task_id": args.TaskID})
		row, code, msg := h.createDataJobRecord(r, ws, agent.ID, "agent", createDataJobInput{
			JobType:                service.DataJobTypeModelPreannotate,
			Title:                  args.Title,
			SourceRefs:             srcRaw,
			Params:                 prmRaw,
			TargetAnnotationTaskID: args.TaskID,
			OperationID:            args.OperationID,
		}, boundProj, task.ChatSessionID, task.IssueID)
		if msg != "" {
			writeError(w, code, msg)
			return
		}
		writeJSON(w, code, service.FormatDatasetProcessingJob(row))

	default:
		writeError(w, http.StatusForbidden, "unsupported annotation tool")
	}
}

// HarnessAnnotationImage streams a managed dataset image's pixels to a
// policy-authorized vision agent so it can inspect & generate AI drafts.
func (h *Handler) HarnessAnnotationImage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim  harness.Claim `json:"claim"`
		TaskID string        `json:"task_id"`
		ItemID string        `json:"item_id"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	_, agent, snap, ok := h.verifyHarnessCapabilityRun(w, r, req.Claim, "annotation_read_image")
	if !ok {
		return
	}
	if h.AssetTransfers == nil || h.AssetTransfers.Bytes == nil {
		writeError(w, http.StatusServiceUnavailable, "asset storage is unavailable")
		return
	}
	tid, ok := parseUUIDOrBadRequest(w, req.TaskID, "task_id")
	if !ok {
		return
	}
	iid, ok := parseUUIDOrBadRequest(w, req.ItemID, "item_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tRow, err := h.Queries.GetAnnotationTask(ctx, db.GetAnnotationTaskParams{WorkspaceID: agent.WorkspaceID, ID: tid})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation task not found")
		return
	}
	if snap != nil && snap.ProjectID != "" && uuidToString(tRow.ProjectID) != snap.ProjectID {
		writeError(w, http.StatusForbidden, "task is outside the agent's bound project")
		return
	}
	iRow, err := h.Queries.GetAnnotationTaskItem(ctx, db.GetAnnotationTaskItemParams{WorkspaceID: agent.WorkspaceID, TaskID: tid, ID: iid})
	if err != nil {
		writeError(w, http.StatusNotFound, "annotation item not found")
		return
	}
	fileRow, err := h.Queries.GetAssetFile(ctx, db.GetAssetFileParams{
		WorkspaceID: agent.WorkspaceID, AssetID: tRow.AssetID, VersionID: tRow.VersionID, ID: iRow.AssetFileID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "dataset image file not found")
		return
	}
	receipt, err := h.Queries.GetActiveAssetObjectReceipt(ctx, db.GetActiveAssetObjectReceiptParams{
		WorkspaceID: agent.WorkspaceID, AssetID: tRow.AssetID, VersionID: tRow.VersionID, FileID: iRow.AssetFileID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "dataset image bytes are not managed")
		return
	}
	const maxVisionBytes = 4 << 20
	if receipt.SizeBytes > maxVisionBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "image exceeds 4 MiB inline vision limit")
		return
	}
	rc, err := h.AssetTransfers.OpenBytes(ctx, receipt.ObjectKey)
	if err != nil {
		writeError(w, http.StatusNotFound, "image bytes unavailable")
		return
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxVisionBytes+1))
	if err != nil || int64(len(data)) > maxVisionBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "image exceeds 4 MiB inline vision limit")
		return
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != receipt.Sha256 {
		writeError(w, http.StatusInternalServerError, "image integrity verification failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename":     fileRow.RelativePath,
		"content_type": fileRow.ContentType,
		"width":        iRow.ImageWidth,
		"height":       iRow.ImageHeight,
		"data_base64":  base64.StdEncoding.EncodeToString(data),
	})
}
