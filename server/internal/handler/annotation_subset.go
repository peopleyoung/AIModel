package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/pkg/annotationsubset"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

type annotationTool struct {
	action, description string
	fields              map[string]string
}

var annotationTools = map[string]annotationTool{
	"annotation_datasets":  {"list", "List annotation datasets and their asset version IDs in the run project.", nil},
	"annotation_preview":   {"preview", "Check and preview explicit image IDs. Show the user the image IDs, preview ID and inherited specification. The human confirms the preview from the project chat panel.", map[string]string{"image_ids": "array"}},
	"annotation_create":    {"create", "Create the confirmed subset atomically. The annotator and reviewer are different workspace user UUIDs. Supply a stable operation UUID for retries.", map[string]string{"preview_id": "string", "annotator": "string", "reviewer": "string", "operation_id": "string"}},
	"annotation_submit":    {"submit", "Submit a completed subset for review. The caller is the assigned annotator. Use the current task revision.", map[string]string{"task_id": "string", "revision": "integer"}},
	"annotation_writeback": {"writeback", "Write an approved annotation revision back to the dataset. Copy the review_revision from the task and pass it as revision. Use the same operation UUID for retries.", map[string]string{"task_id": "string", "revision": "integer", "operation_id": "string"}},
	"annotation_task":      {"task", "Read the subset task, marks, review revision and writeback receipt.", map[string]string{"task_id": "string"}},
}

func isAnnotationTool(name string) bool {
	_, ok := annotationTools[name]
	return ok
}

func annotationToolInventory(binding ontologyBinding) []nuwa.Tool {
	out := make([]nuwa.Tool, 0, len(binding.Tools))
	names := make([]string, 0, len(binding.Tools))
	for behavior := range binding.Tools {
		names = append(names, behavior)
	}
	slices.Sort(names)
	for _, behavior := range names {
		name := binding.Tools[behavior]
		definition, ok := annotationTools[name]
		if !ok {
			continue
		}
		properties := map[string]any{}
		required := []string{}
		if definition.action != "list" {
			properties["version_id"] = map[string]string{"type": "string"}
			required = append(required, "version_id")
		}
		for field, kind := range definition.fields {
			property := map[string]any{"type": kind}
			if kind == "array" {
				property["items"] = map[string]string{"type": "string"}
			}
			properties[field] = property
			required = append(required, field)
		}
		slices.Sort(required)
		schema, _ := json.Marshal(map[string]any{
			"type": "object", "properties": properties, "required": required, "additionalProperties": false,
		})
		out = append(out, nuwa.Tool{Name: name, Description: behavior + ". " + definition.description, InputSchema: schema})
	}
	return out
}

func (h *Handler) HarnessAnnotation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim     harness.Claim            `json:"claim"`
		Tool      string                   `json:"tool"`
		Arguments annotationsubset.Command `json:"arguments"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	chat, snapshot, ok := h.harnessOntologyBinding(w, r, req.Claim)
	if !ok {
		return
	}
	definition, known := annotationTools[req.Tool]
	if !known || !slices.ContainsFunc(annotationToolInventory(snapshot.Binding), func(tool nuwa.Tool) bool {
		return req.Tool == tool.Name
	}) {
		writeError(w, 403, "tool is unavailable in the pinned ontology")
		return
	}
	req.Arguments.Action = definition.action
	h.applyAnnotation(w, r, chat, req.Arguments, &snapshot)
}

func (h *Handler) harnessOntologyBinding(w http.ResponseWriter, r *http.Request, claim harness.Claim) (db.ChatSession, pinnedOntology, bool) {
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), claim)
	var snapshot pinnedOntology
	if err != nil || !task.ChatSessionID.Valid || json.Unmarshal(task.OntologyBinding, &snapshot) != nil || snapshot.Binding.VersionID == "" {
		writeError(w, 403, "active ontology-bound run required")
		return db.ChatSession{}, snapshot, false
	}
	ctx := r.Context()
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		writeError(w, 403, "bound agent is unavailable")
		return db.ChatSession{}, snapshot, false
	}
	chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: task.ChatSessionID, WorkspaceID: agent.WorkspaceID})
	if err != nil || chat.AgentID != agent.ID || !chat.ProjectID.Valid || uuidToString(chat.ProjectID) != snapshot.Binding.ProjectID {
		writeError(w, 403, "ontology is unavailable in this project")
		return db.ChatSession{}, snapshot, false
	}
	if _, err = h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: chat.CreatorID, WorkspaceID: chat.WorkspaceID,
	}); err != nil {
		writeError(w, 403, "chat creator is no longer a workspace member")
		return db.ChatSession{}, snapshot, false
	}
	if !h.canAccessPrivateAgent(ctx, agent, "member", uuidToString(chat.CreatorID), uuidToString(chat.WorkspaceID)) {
		writeError(w, 403, "chat creator can no longer use this agent")
		return db.ChatSession{}, snapshot, false
	}
	return chat, snapshot, true
}

func (h *Handler) ChatAnnotation(w http.ResponseWriter, r *http.Request) {
	chat, ok := h.chatOntology(w, r)
	if !ok {
		return
	}
	var command annotationsubset.Command
	if !decodeNativeSessionRequest(w, r, &command) {
		return
	}
	switch command.Action {
	case "list", "dataset", "preview", "get_preview", "confirm", "task", "record", "submit", "review":
		h.applyAnnotation(w, r, chat, command, nil)
	default:
		writeError(w, 400, "unknown annotation operation")
	}
}

func (h *Handler) applyAnnotation(w http.ResponseWriter, r *http.Request, chat db.ChatSession, command annotationsubset.Command, binding *pinnedOntology) {
	if !chat.ProjectID.Valid {
		writeError(w, 400, "select a project for this chat")
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot open annotation dataset")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	version := ""
	if binding != nil {
		if !h.currentOntologyBinding(w, ctx, q, chat, *binding) {
			return
		}
		version = binding.Binding.VersionID
	}
	w.Header().Set("Cache-Control", "no-store")
	if command.Action == "list" {
		rows, err := q.ListAnnotationDatasets(ctx, db.ListAnnotationDatasetsParams{WorkspaceID: chat.WorkspaceID, ProjectID: chat.ProjectID})
		if err != nil {
			writeError(w, 500, "cannot list annotation datasets")
			return
		}
		writeJSON(w, 200, rows)
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, command.VersionID, "version_id")
	if !ok {
		return
	}
	dataset, err := q.LockAnnotationDataset(ctx, db.LockAnnotationDatasetParams{
		WorkspaceID: chat.WorkspaceID, ProjectID: chat.ProjectID, VersionID: versionID,
	})
	if err != nil {
		writeError(w, 404, "annotation dataset not found in this project")
		return
	}
	asset, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: chat.WorkspaceID, ID: dataset.AssetID})
	if err != nil || asset.ArchivedAt.Valid || asset.ProjectID != chat.ProjectID {
		writeError(w, 409, "dataset asset is no longer available in this project")
		return
	}
	if command.Action == "create" {
		for _, userID := range []string{command.Annotator, command.Reviewer} {
			id, ok := parseUUIDOrBadRequest(w, userID, "assignee_id")
			if !ok {
				return
			}
			if _, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
				UserID: id, WorkspaceID: chat.WorkspaceID,
			}); err != nil {
				writeError(w, 400, "annotation assignees must be workspace members")
				return
			}
		}
	}
	records, err := annotationsubset.Decode(dataset.Records)
	if err != nil {
		writeError(w, 500, "cannot read annotation records")
		return
	}
	result, err := records.Apply(command, uuidToString(chat.CreatorID), version)
	if err != nil {
		status := 400
		switch {
		case errors.Is(err, annotationsubset.ErrConflict):
			status = 409
		case errors.Is(err, annotationsubset.ErrUnavailable):
			status = 404
		case errors.Is(err, annotationsubset.ErrForbidden):
			status = 403
		}
		writeError(w, status, err.Error())
		return
	}
	if command.Action != "dataset" && command.Action != "get_preview" && command.Action != "task" {
		raw, err := json.Marshal(records)
		if err != nil || q.UpdateAnnotationDataset(ctx, db.UpdateAnnotationDatasetParams{
			WorkspaceID: chat.WorkspaceID, ProjectID: chat.ProjectID, VersionID: versionID, Records: raw,
		}) != nil || tx.Commit(ctx) != nil {
			writeError(w, 500, "cannot save annotation records")
			return
		}
	}
	writeJSON(w, 200, result)
}

func (h *Handler) RegisterAnnotationDataset(w http.ResponseWriter, r *http.Request) {
	workspace, _, ok := h.assetAccess(w, r, true, true)
	if !ok {
		return
	}
	asset, ok := h.assetTarget(w, r, workspace)
	if !ok {
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	ctx := r.Context()
	version, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: workspace, AssetID: asset.ID, ID: versionID})
	if err != nil || !asset.ProjectID.Valid || asset.ArchivedAt.Valid || asset.Kind != "dataset" || version.PublicationStatus != "published" {
		writeError(w, 400, "select a published project dataset version")
		return
	}
	var req struct {
		Specification annotationsubset.Specification `json:"specification"`
		Images        map[string]struct {
			FileID string                  `json:"file_id"`
			State  string                  `json:"state"`
			Valid  bool                    `json:"valid"`
			Formal []annotationsubset.Mark `json:"formal,omitempty"`
		} `json:"images"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	if len(req.Images) == 0 || len(req.Images) > 2000 || len(req.Specification.Labels) == 0 || strings.TrimSpace(req.Specification.Version) == "" {
		writeError(w, 400, "provide a specification and 1–2000 dataset images")
		return
	}
	dataset := annotationsubset.Dataset{
		Name: asset.Name, Specification: req.Specification, Images: map[string]annotationsubset.Image{},
		Tasks: map[string]annotationsubset.Task{}, Previews: map[string]annotationsubset.Preview{},
	}
	ids := make(map[string]bool, len(req.Images))
	for id, image := range req.Images {
		if strings.TrimSpace(id) != id || id == "" || len(id) > 100 ||
			!slices.Contains([]string{annotationsubset.Unannotated, annotationsubset.Annotated, annotationsubset.AwaitingReview, annotationsubset.Returned}, image.State) {
			writeError(w, 400, fmt.Sprintf("invalid dataset image %s", id))
			return
		}
		fileID, ok := parseUUIDOrBadRequest(w, image.FileID, "file_id")
		if !ok {
			return
		}
		canonicalID := uuidToString(fileID)
		if ids[canonicalID] {
			writeError(w, 400, "each dataset image must reference a different file")
			return
		}
		file, err := h.Queries.GetAssetFile(ctx, db.GetAssetFileParams{WorkspaceID: workspace, AssetID: asset.ID, VersionID: version.ID, ID: fileID})
		if err != nil || file.AssetID != asset.ID || !strings.HasPrefix(file.ContentType, "image/") {
			writeError(w, 400, fmt.Sprintf("image %s must reference a dataset image file", id))
			return
		}
		ids[canonicalID] = true
		dataset.Images[id] = annotationsubset.Image{
			FileID: canonicalID, Filename: file.RelativePath, Valid: image.Valid, State: image.State, Revision: 1, Formal: image.Formal,
		}
	}
	records, _ := json.Marshal(dataset)
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot open dataset registration")
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, workspace); err != nil {
		writeError(w, 404, "workspace is unavailable")
		return
	}
	_, err = q.CreateAnnotationDataset(ctx, db.CreateAnnotationDatasetParams{
		WorkspaceID: workspace, ProjectID: asset.ProjectID, AssetID: asset.ID, VersionID: version.ID, Records: records,
	})
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 409, "cannot register this annotation dataset version")
		return
	}
	writeJSON(w, 201, map[string]any{"version_id": uuidToString(version.ID)})
}
