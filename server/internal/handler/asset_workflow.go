package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var validCollaborationFlowTemplates = map[string]bool{
	"process":     true,
	"annotate":    true,
	"train":       true,
	"eval":        true,
	"convert":     true,
	"preannotate": true,
	"custom":      true,
}

type createAssetCollaborationIssueRequest struct {
	VersionID      string   `json:"version_id"`
	FlowTemplate   string   `json:"flow_template"`
	Title          string   `json:"title"`
	Description    *string  `json:"description"`
	Status         string   `json:"status"`
	Priority       string   `json:"priority"`
	AssigneeType   *string  `json:"assignee_type"`
	AssigneeID     *string  `json:"assignee_id"`
	ParentIssueID  *string  `json:"parent_issue_id"`
	ProjectID      *string  `json:"project_id"`
	Stage          *int32   `json:"stage"`
	LabelIDs       []string `json:"label_ids"`
	AllowDuplicate bool     `json:"allow_duplicate"`
}

type collaborationLocationResponse struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	ReferenceID  string `json:"reference_id"`
	AssetID      string `json:"asset_id"`
	VersionID    string `json:"version_id"`
	Availability string `json:"availability"`
	Description  string `json:"description"`
}

type createAssetCollaborationIssueResponse struct {
	Issue          IssueResponse                 `json:"issue"`
	Location       collaborationLocationResponse `json:"location"`
	EnqueuedTaskID *string                       `json:"enqueued_task_id"`
}

// GetAssetWorkflow aggregates bounded bidirectional lineage, linked issues,
// workflow activities, and model evaluation summaries for an asset version.
// GET /api/workspaces/{id}/assets/{assetId}/workflow
func (h *Handler) GetAssetWorkflow(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	actorType, _ := h.resolveActor(r, requestUserID(r), uuidToString(ws))
	if actorType == "agent" {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}

	assetID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}

	q := r.URL.Query()
	var versionID pgtype.UUID
	if rawVer := strings.TrimSpace(q.Get("version_id")); rawVer != "" {
		v, ok := parseUUIDOrBadRequest(w, rawVer, "version_id")
		if !ok {
			return
		}
		versionID = v
	}

	var lineageDepth int32 = 3
	if rawDepth := strings.TrimSpace(q.Get("lineage_depth")); rawDepth != "" {
		d, err := strconv.Atoi(rawDepth)
		if err != nil || d < 1 || d > 5 {
			writeError(w, http.StatusBadRequest, "lineage_depth must be between 1 and 5")
			return
		}
		lineageDepth = int32(d)
	}

	var activityLimit int32 = 50
	if rawLimit := strings.TrimSpace(q.Get("activity_limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 || n > 100 {
			writeError(w, http.StatusBadRequest, "activity_limit must be between 1 and 100")
			return
		}
		activityLimit = int32(n)
	}

	out, err := h.assets().GetWorkflow(r.Context(), ws, assetID, versionID, lineageDepth, activityLimit)
	if err != nil {
		assetAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// CreateAssetCollaborationIssue atomically creates an issue and binds it to an
// asset version via asset_location(kind='issue', availability='available').
// POST /api/workspaces/{id}/assets/{assetId}/collaboration-issues
func (h *Handler) CreateAssetCollaborationIssue(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	r = h.withWakeupActor(r)
	wsStr := uuidToString(ws)

	assetID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var req createAssetCollaborationIssueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}

	flowTemplate := strings.TrimSpace(req.FlowTemplate)
	if flowTemplate == "" {
		flowTemplate = "custom"
	}
	if !validCollaborationFlowTemplates[flowTemplate] {
		writeError(w, http.StatusBadRequest, "unsupported flow_template")
		return
	}

	// Pre-flight read for fast 404/409 and context summary; authoritative check
	// runs under LockAsset inside IssueService.Create after AllocateIssueNumber.
	asset, err := h.Queries.GetAsset(r.Context(), db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "asset not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load asset")
		return
	}
	if asset.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "cannot create collaboration issue for an archived asset")
		return
	}

	var targetVersion db.AssetVersion
	if strings.TrimSpace(req.VersionID) != "" {
		verUUID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(req.VersionID), "version_id")
		if !ok {
			return
		}
		targetVersion, err = h.Queries.GetAssetVersion(r.Context(), db.GetAssetVersionParams{
			WorkspaceID: ws, AssetID: assetID, ID: verUUID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "asset version not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load asset version")
			return
		}
	} else {
		versions, verr := h.Queries.ListAssetVersions(r.Context(), db.ListAssetVersionsParams{
			WorkspaceID: ws, AssetID: assetID, PageLimit: 1,
		})
		if verr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load asset versions")
			return
		}
		if len(versions) == 0 {
			writeError(w, http.StatusNotFound, "asset version not found")
			return
		}
		targetVersion = versions[0]
	}

	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = issuestatus.Todo
	}
	status, ok = h.resolveIssueStatusKey(w, r, ws, status)
	if !ok {
		return
	}
	// Reject terminal statuses (done / closed) explicitly before opening tx.
	statusCat := issuestatus.Category(r.Context(), h.Queries, ws, status)
	if statusCat == issuestatus.CategoryDone || statusCat == issuestatus.CategoryClosed {
		writeError(w, http.StatusBadRequest, "initial status cannot be a terminal status (done or closed)")
		return
	}

	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = "none"
	}
	if !validateIssueEnum(w, "priority", priority, validIssuePriorities) {
		return
	}
	if req.Stage != nil && *req.Stage < 1 {
		writeError(w, http.StatusBadRequest, "stage must be >= 1")
		return
	}

	var assigneeType pgtype.Text
	var assigneeID pgtype.UUID
	if req.AssigneeType != nil && strings.TrimSpace(*req.AssigneeType) != "" {
		assigneeType = pgtype.Text{String: strings.TrimSpace(*req.AssigneeType), Valid: true}
	}
	if req.AssigneeID != nil && strings.TrimSpace(*req.AssigneeID) != "" {
		id, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(*req.AssigneeID), "assignee_id")
		if !ok {
			return
		}
		assigneeID = id
	}

	var parentIssueID pgtype.UUID
	if req.ParentIssueID != nil && strings.TrimSpace(*req.ParentIssueID) != "" {
		id, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(*req.ParentIssueID), "parent_issue_id")
		if !ok {
			return
		}
		parentIssueID = id
		parent, perr := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
			ID:          parentIssueID,
			WorkspaceID: ws,
		})
		if perr != nil || !parent.ID.Valid {
			writeError(w, http.StatusBadRequest, "parent issue not found in this workspace")
			return
		}
	}

	if code, msg := h.validateAssigneePair(r.Context(), r, wsStr, assigneeType, assigneeID); code != 0 {
		writeError(w, code, msg)
		return
	}

	var projectID pgtype.UUID
	if req.ProjectID != nil && strings.TrimSpace(*req.ProjectID) != "" {
		id, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(*req.ProjectID), "project_id")
		if !ok {
			return
		}
		projectID = id
	} else if !parentIssueID.Valid && asset.ProjectID.Valid {
		projectID = asset.ProjectID
	}

	labelIDs, ok := parseUUIDSliceOrBadRequest(w, req.LabelIDs, "label_ids")
	if !ok {
		return
	}

	// Append structured read-only asset context reference so agents do not need to search for IDs.
	assetRefFooter := fmt.Sprintf(
		"---\nBound Asset: %s (%s, version %s)\n- asset_id: `%s`\n- version_id: `%s`\n- flow_template: `%s`",
		asset.Name, asset.Kind, targetVersion.Label, uuidToString(asset.ID), uuidToString(targetVersion.ID), flowTemplate,
	)
	var fullDesc string
	if req.Description != nil && strings.TrimSpace(*req.Description) != "" {
		fullDesc = strings.TrimSpace(*req.Description) + "\n\n" + assetRefFooter
	} else {
		fullDesc = assetRefFooter
	}

	prefix := h.getIssuePrefix(r.Context(), ws)
	fillCreated := h.newStatusCategoryFiller(r.Context(), ws)
	actorStr := uuidToString(actor)
	analyticsAgentID := ""
	if assigneeType.Valid && assigneeType.String == "agent" {
		analyticsAgentID = uuidToString(assigneeID)
	}

	res, err := h.IssueService.Create(r.Context(), service.IssueCreateParams{
		WorkspaceID:          ws,
		Title:                title,
		Description:          pgtype.Text{String: fullDesc, Valid: true},
		Status:               status,
		Priority:             priority,
		AssigneeType:         assigneeType,
		AssigneeID:           assigneeID,
		CreatorType:          "member",
		CreatorID:            actor,
		ParentIssueID:        parentIssueID,
		ProjectID:            projectID,
		Stage:                ptrToInt4(req.Stage),
		LabelIDs:             labelIDs,
		AllowDuplicate:       req.AllowDuplicate,
		RejectTerminalStatus: true,
		AssetBindings: []service.IssueAssetBinding{
			{
				AssetID:     asset.ID,
				VersionID:   targetVersion.ID,
				Description: "input:" + flowTemplate,
				ActorID:     actor,
			},
		},
	}, service.IssueCreateOpts{
		ActorID:          actorStr,
		AnalyticsAgentID: analyticsAgentID,
		Platform:         func() string { p, _, _ := middleware.ClientMetadataFromContext(r.Context()); return p }(),
		BroadcastPayload: func(issue db.Issue, atts []db.Attachment, labels []db.IssueLabel) map[string]any {
			payload := issueToResponse(issue, prefix)
			fillCreated(&payload)
			labelResponses := labelsToResponse(labels)
			payload.Labels = &labelResponses
			return map[string]any{"issue": payload}
		},
	})

	if errors.Is(err, service.ErrActiveDuplicate) {
		dup := *res.DuplicateIssue
		existing := issueToResponse(dup, h.getIssuePrefix(r.Context(), dup.WorkspaceID))
		h.fillStatusCategory(r.Context(), dup.WorkspaceID, &existing)
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":  "active_duplicate_issue",
			"error": duplicateIssueMessage(existing),
			"issue": existing,
		})
		return
	}
	if errors.Is(err, service.ErrTerminalIssueStatus) {
		writeError(w, http.StatusBadRequest, "initial status cannot be a terminal status (done or closed)")
		return
	}
	if errors.Is(err, service.ErrAssetNotFound) {
		writeError(w, http.StatusNotFound, "asset not found")
		return
	}
	if errors.Is(err, service.ErrAssetVersionNotFound) {
		writeError(w, http.StatusNotFound, "asset version not found")
		return
	}
	if errors.Is(err, service.ErrAssetArchived) {
		writeError(w, http.StatusConflict, "cannot create collaboration issue for an archived asset")
		return
	}
	if errors.Is(err, service.ErrParentIssueNotFound) {
		writeError(w, http.StatusBadRequest, "parent issue not found in this workspace")
		return
	}
	if errors.Is(err, service.ErrProjectNotFound) {
		writeError(w, http.StatusBadRequest, "project not found in this workspace")
		return
	}
	if errors.Is(err, service.ErrIssueLabelNotFound) {
		writeError(w, http.StatusBadRequest, "one or more labels not found in this workspace")
		return
	}
	if errors.Is(err, service.ErrIssueStatusUnavailable) {
		writeError(w, http.StatusConflict, "issue status is no longer available")
		return
	}
	if writeIssueLimitReached(w, err) {
		return
	}
	if err != nil {
		slog.Warn("create asset collaboration issue failed",
			"workspace_id", wsStr,
			"asset_id", uuidToString(asset.ID),
			"version_id", uuidToString(targetVersion.ID),
			"actor_id", actorStr,
			"error", err)
		writeError(w, http.StatusInternalServerError, "failed to create collaboration issue")
		return
	}

	var locResp collaborationLocationResponse
	if len(res.AssetLocations) > 0 {
		loc := res.AssetLocations[0]
		locResp = collaborationLocationResponse{
			ID:           uuidToString(loc.ID),
			Kind:         loc.Kind,
			ReferenceID:  uuidToString(loc.ReferenceID),
			AssetID:      uuidToString(loc.AssetID),
			VersionID:    uuidToString(loc.VersionID),
			Availability: loc.Availability,
			Description:  loc.Description,
		}
	}

	h.publish(protocol.EventAssetChanged, wsStr, "member", actorStr, map[string]any{
		"asset_id":   uuidToString(asset.ID),
		"version_id": locResp.VersionID,
		"issue_id":   uuidToString(res.Issue.ID),
		"action":     "collaboration_issue_created",
	})

	issueResp := issueToResponse(res.Issue, prefix)
	fillCreated(&issueResp)
	labelResponses := labelsToResponse(res.Labels)
	issueResp.Labels = &labelResponses

	var enqueuedTaskID *string
	if res.AssignedTaskID.Valid {
		s := uuidToString(res.AssignedTaskID)
		enqueuedTaskID = &s
	}

	writeJSON(w, http.StatusCreated, createAssetCollaborationIssueResponse{
		Issue:          issueResp,
		Location:       locResp,
		EnqueuedTaskID: enqueuedTaskID,
	})
}

// GetIssueAssets returns deduplicated input and output assets associated with an issue.
// GET /api/issues/{id}/assets
func (h *Handler) GetIssueAssets(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	out, err := h.assets().GetIssueAssets(r.Context(), issue)
	if err != nil {
		assetAPIError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
