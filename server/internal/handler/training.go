package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

type trainingWorkspaceMemberContextKey struct{}

func (h *Handler) trainingService(w http.ResponseWriter) (*service.TrainingService, bool) {
	if h.Training == nil || h.Training.Queries == nil || h.Training.TxStarter == nil {
		writeError(w, http.StatusServiceUnavailable, "training service unavailable")
		return nil, false
	}
	return h.Training, true
}

func (h *Handler) trainingWorkspace(w http.ResponseWriter, r *http.Request, write, admin bool) (pgtype.UUID, pgtype.UUID, bool) {
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return ws, pgtype.UUID{}, false
	}
	m, ok := h.requireWorkspaceMember(w, r, ws.String(), "workspace not found")
	if !ok {
		return ws, pgtype.UUID{}, false
	}
	*r = *r.WithContext(context.WithValue(r.Context(), trainingWorkspaceMemberContextKey{}, m))
	if write && isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "training writes require a human member")
		return ws, pgtype.UUID{}, false
	}
	if write {
		actorType, _ := h.resolveActor(r, requestUserID(r), ws.String())
		if actorType == "agent" {
			writeError(w, http.StatusForbidden, "training writes require a human member")
			return ws, pgtype.UUID{}, false
		}
	}
	if admin && !roleAllowed(m.Role, "owner", "admin") {
		writeError(w, http.StatusForbidden, "workspace administrator required")
		return ws, pgtype.UUID{}, false
	}
	return ws, m.UserID, true
}

func trainingWorkspaceMember(r *http.Request) (db.Member, bool) {
	member, ok := r.Context().Value(trainingWorkspaceMemberContextKey{}).(db.Member)
	return member, ok
}

func (h *Handler) TrainingCapabilities(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.trainingWorkspace(w, r, false, false); !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"frameworks": []string{"ultralytics"}, "task_types": []string{"yolo_detect", "yolo_seg"}, "models": []string{"yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"}, "recipe_schema": trainingrecipe.Schema(), "limits": map[string]any{"epochs": 300, "batch": 256, "gpu_count": 8, "cpu_count": 64, "timeout_seconds": 604800}})
}

func (h *Handler) TrainingListDatasets(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	limit, valid := trainingLimit(w, r, 50)
	if !valid {
		return
	}
	project := pgtype.UUID{}
	if raw := r.URL.Query().Get("project_id"); raw != "" {
		project, ok = parseUUIDOrBadRequest(w, raw, "project_id")
		if !ok {
			return
		}
	}
	cursor := pgtype.UUID{}
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		cursor, ok = parseUUIDOrBadRequest(w, raw, "cursor")
		if !ok {
			return
		}
	}
	items, e := s.ListDatasets(r.Context(), ws, project, cursor, limit)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_cursor": nextTrainingDatasetCursor(items, limit)})
}

func (h *Handler) TrainingDeriveYOLODataset(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	asset, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	derived, err := s.DeriveYOLODataset(r.Context(), ws, pgtype.UUID{}, actor, asset, version)
	if err != nil {
		trainingHTTPError(w, err, r)
		return
	}
	writeJSON(w, http.StatusCreated, derived)
}

func nextTrainingDatasetCursor(items []service.TrainingDatasetView, limit int32) string {
	if len(items) < int(limit) || len(items) == 0 {
		return ""
	}
	return items[len(items)-1].VersionID.String()
}

func onlineTrainingWorkers(items []service.TrainingWorkerListItem, now time.Time) []service.TrainingWorkerListItem {
	online := make([]service.TrainingWorkerListItem, 0, len(items))
	cutoff := now.Add(-60 * time.Second)
	for _, item := range items {
		if item.Worker.State == "active" && item.Worker.LastHeartbeatAt.Valid && item.Worker.LastHeartbeatAt.Time.After(cutoff) {
			online = append(online, item)
		}
	}
	return online
}

func (h *Handler) TrainingPreflight(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 96<<10)
	var in struct {
		Recipe json.RawMessage `json:"recipe"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeErrorCode(w, 400, "invalid_recipe", "invalid recipe")
		return
	}
	out, e := s.Preflight(r.Context(), ws, pgtype.UUID{}, in.Recipe)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, out)
}

func (h *Handler) TrainingListWorkers(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	items, e := s.ListWorkers(r.Context(), ws)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	member, found := trainingWorkspaceMember(r)
	if found && !roleAllowed(member.Role, "owner", "admin") {
		for i := range items {
			items[i].Worker.Hostname = ""
		}
	}
	views := make([]trainingWorkerView, 0, len(items))
	for _, item := range items {
		view, err := trainingPublicWorker(r.Context(), s, ws, item.Worker, found && roleAllowed(member.Role, "owner", "admin"), item.ActiveJobs)
		if err != nil {
			trainingHTTPError(w, err, r)
			return
		}
		views = append(views, view)
	}
	writeJSON(w, 200, map[string]any{"items": views})
}
func (h *Handler) TrainingGetWorker(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "workerId"), "worker_id")
	if !ok {
		return
	}
	item, e := s.Worker(r.Context(), ws, id)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	member, found := trainingWorkspaceMember(r)
	if found && !roleAllowed(member.Role, "owner", "admin") {
		item.Worker.Hostname = ""
	}
	view, err := trainingPublicWorker(r.Context(), s, ws, item.Worker, found && roleAllowed(member.Role, "owner", "admin"), item.ActiveJobs)
	if err != nil {
		trainingHTTPError(w, err, r)
		return
	}
	writeJSON(w, 200, view)
}

func publicTrainingWorkerListItem(item service.TrainingWorkerListItem) trainingWorkerView {
	view := publicTrainingWorker(item.Worker)
	view.ActiveJobs = item.ActiveJobs
	return view
}

func trainingPublicWorker(ctx context.Context, s *service.TrainingService, ws pgtype.UUID, worker db.TrainingWorker, administrator bool, activeJobs ...int) (trainingWorkerView, error) {
	view := publicTrainingWorker(worker, administrator)
	if len(activeJobs) > 0 {
		view.ActiveJobs = activeJobs[0]
	} else {
		active, err := s.Queries.ListWorkerActiveTrainingJobs(ctx, db.ListWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: worker.ID})
		if err != nil {
			return view, err
		}
		view.ActiveJobs = len(active)
	}
	recent, err := s.Queries.LatestTrainingWorkerError(ctx, db.LatestTrainingWorkerErrorParams{WorkspaceID: ws, WorkerID: worker.ID})
	if err == nil {
		var hardware service.TrainingHardware
		if json.Unmarshal(view.Hardware, &hardware) == nil {
			hardware.RecentError = service.RedactTrainingText(recent)
			view.Hardware, _ = json.Marshal(hardware)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return view, err
	}
	return view, nil
}

func (h *Handler) TrainingRegisterWorker(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var in service.TrainingWorkerRegistration
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid worker registration")
		return
	}
	out, e := s.RegisterWorker(r.Context(), ws, actor, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 201, trainingWorkerCredentialView{Worker: publicTrainingWorker(out.Worker, true), Token: out.Token})
}

func (h *Handler) TrainingWorkerAction(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "workerId"), "worker_id")
	if !ok {
		return
	}
	var out db.TrainingWorker
	var e error
	action := chi.URLParam(r, "action")
	if action == "drain" && r.Body != nil && r.ContentLength != 0 {
		var in struct {
			Action string `json:"action"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
			writeError(w, 400, "invalid worker action")
			return
		}
		if in.Action == "resume" {
			action = "resume"
		}
	}
	switch action {
	case "drain":
		out, e = s.DrainWorker(r.Context(), ws, id, false)
	case "resume":
		out, e = s.DrainWorker(r.Context(), ws, id, true)
	case "rotate-token":
		var c service.TrainingWorkerCredential
		c, e = s.RotateWorkerToken(r.Context(), ws, id)
		if e == nil {
			writeJSON(w, 200, trainingWorkerCredentialView{Worker: publicTrainingWorker(c.Worker, true), Token: c.Token})
			return
		}
	case "revoke":
		out, e = s.RevokeWorker(r.Context(), ws, id)
	default:
		writeError(w, 404, "unknown worker action")
		return
	}
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, publicTrainingWorker(out, true))
}

func (h *Handler) TrainingCreateProposal(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, false)
	if !ok {
		return
	}
	actorType, _ := h.resolveActor(r, requestUserID(r), ws.String())
	if actorType == "" {
		actorType = "member"
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var in service.TrainingProposalInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid training proposal")
		return
	}
	if in.AutoQueue {
		writeErrorCode(w, 403, "training_confirmation_required", "this endpoint only creates proposals")
		return
	}
	out, e := s.ProposeJob(r.Context(), ws, actor, pgtype.UUID{}, actorType, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	view, e := s.JobView(r.Context(), out)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	status := 201
	if out.Status == "queued" {
		status = 202
	}
	writeJSON(w, status, view)
}
func (h *Handler) TrainingCreateDatasetJob(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, false)
	if !ok {
		return
	}
	actorType, _ := h.resolveActor(r, requestUserID(r), ws.String())
	if actorType == "" {
		actorType = "member"
	}
	asset, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var in service.TrainingProposalInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid training proposal")
		return
	}
	var recipe service.CanonicalTrainingRecipe
	if json.Unmarshal(in.Recipe, &recipe) != nil {
		writeError(w, 400, "invalid recipe")
		return
	}
	recipeVersion, ok := parseUUIDSilent(recipe.DatasetVersionID)
	if !ok || recipeVersion != version {
		writeErrorCode(w, 409, "dataset_version_mismatch", "recipe dataset does not match route")
		return
	}
	_, _, e := s.GetDataset(r.Context(), ws, pgtype.UUID{}, asset, version)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	out, e := s.ProposeJob(r.Context(), ws, actor, pgtype.UUID{}, actorType, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	jobView, e := s.JobView(r.Context(), out)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	status := 201
	if out.Status == "queued" {
		status = 202
	}
	writeJSON(w, status, jobView)
}

func (h *Handler) TrainingListJobs(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	limit, ok := trainingLimit(w, r, 50)
	if !ok {
		return
	}
	params := r.URL.Query()
	search := strings.TrimSpace(params.Get("q"))
	device := params.Get("device_type")
	source := params.Get("created_by_type")
	if len(search) > 1024 || strings.ContainsRune(search, 0) {
		writeError(w, 400, "invalid search")
		return
	}
	if device != "" && device != "cpu" && device != "gpu" {
		writeError(w, 400, "invalid device_type")
		return
	}
	if source != "" && source != "member" && source != "agent" {
		writeError(w, 400, "invalid created_by_type")
		return
	}
	status := params.Get("status")
	if len(status) > 24 {
		writeError(w, 400, "invalid status")
		return
	}
	project := pgtype.UUID{}
	cursor := pgtype.UUID{}
	if raw := params.Get("project_id"); raw != "" {
		project, ok = parseUUIDOrBadRequest(w, raw, "project_id")
		if !ok {
			return
		}
	}
	if raw := params.Get("cursor"); raw != "" {
		cursor, ok = parseUUIDOrBadRequest(w, raw, "cursor")
		if !ok {
			return
		}
	}
	var dataset pgtype.UUID
	var session pgtype.UUID
	var issue pgtype.UUID
	if raw := params.Get("dataset_version_id"); raw != "" {
		dataset, ok = parseUUIDOrBadRequest(w, raw, "dataset_version_id")
		if !ok {
			return
		}
	}
	if raw := params.Get("chat_session_id"); raw != "" {
		session, ok = parseUUIDOrBadRequest(w, raw, "chat_session_id")
		if !ok {
			return
		}
	}
	if raw := params.Get("issue_id"); raw != "" {
		issue, ok = parseUUIDOrBadRequest(w, raw, "issue_id")
		if !ok {
			return
		}
	}
	rows, e := s.Queries.ListTrainingJobs(r.Context(), db.ListTrainingJobsParams{
		WorkspaceID: ws, ProjectID: project, DatasetVersionID: dataset, ChatSessionID: session, IssueID: issue,
		Status: status, Search: search, DeviceType: device, CreatedByType: source, Cursor: cursor, PageLimit: limit + 1,
	})
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	summary, e := s.Queries.TrainingJobSummary(r.Context(), ws)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	next := ""
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	items := make([]service.TrainingJobView, 0, len(rows))
	for _, row := range rows {
		view, e := s.JobView(r.Context(), row)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		items = append(items, view)
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_cursor": next, "summary": summary})
}

func (h *Handler) TrainingGetJob(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	row, e := s.Queries.GetTrainingJob(r.Context(), db.GetTrainingJobParams{WorkspaceID: ws, ID: id})
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	view, e := s.JobView(r.Context(), row)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, view)
}

func (h *Handler) TrainingJobAction(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	var in struct {
		Version      int64           `json:"version"`
		Reason       string          `json:"reason"`
		Recipe       json.RawMessage `json:"recipe"`
		RecipeDigest *string         `json:"recipe_digest"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			writeError(w, 400, "invalid training action")
			return
		}
	}
	var out db.TrainingJob
	var e error
	switch chi.URLParam(r, "action") {
	case "confirm":
		out, e = s.ConfirmJob(r.Context(), ws, id, actor, in.Version, service.TrainingConfirmOptions{Recipe: in.Recipe, RecipeDigest: in.RecipeDigest})
	case "dismiss":
		out, e = s.DismissJob(r.Context(), ws, id, in.Version)
	case "cancel":
		member, hasMember := trainingWorkspaceMember(r)
		canManage := hasMember && roleAllowed(member.Role, "owner", "admin")
		out, e = s.CancelJob(r.Context(), ws, id, actor, canManage, in.Version, in.Reason)
	default:
		writeError(w, 404, "unknown job action")
		return
	}
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	view, e := s.JobView(r.Context(), out)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, view)
}

func (h *Handler) TrainingCancelProposalAction(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	if action != "confirm" && action != "reject" {
		writeError(w, 404, "unknown cancel proposal action")
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	pid, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "proposalId"), "proposal_id")
	if !ok {
		return
	}
	var in struct {
		Version int64 `json:"version"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		writeError(w, 400, "invalid proposal decision")
		return
	}
	member, hasMember := trainingWorkspaceMember(r)
	canManage := hasMember && roleAllowed(member.Role, "owner", "admin")
	out, e := s.DecideCancelProposal(r.Context(), ws, id, pid, actor, canManage, in.Version, action == "confirm")
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	view, e := s.JobView(r.Context(), out)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, view)
}

func (h *Handler) TrainingJobLogs(w http.ResponseWriter, r *http.Request) {
	h.trainingJobSequence(w, r, false)
}
func (h *Handler) TrainingJobMetrics(w http.ResponseWriter, r *http.Request) {
	h.trainingJobSequence(w, r, true)
}
func (h *Handler) trainingJobSequence(w http.ResponseWriter, r *http.Request, metrics bool) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	after, e := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
	if r.URL.Query().Get("after_seq") == "" {
		after = 0
	}
	if e != nil || after < 0 {
		writeError(w, 400, "invalid after_seq")
		return
	}
	limit, ok := trainingLimit(w, r, 100)
	if !ok {
		return
	}
	if metrics {
		items, e := s.Queries.ListTrainingMetrics(r.Context(), db.ListTrainingMetricsParams{WorkspaceID: ws, JobID: id, Sequence: after, Limit: limit})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		next := after
		for _, item := range items {
			if item.Sequence > next {
				next = item.Sequence
			}
		}
		writeJSON(w, 200, map[string]any{"items": items, "next_seq": next})
		return
	}
	items, e := s.Queries.ListTrainingLogs(r.Context(), db.ListTrainingLogsParams{WorkspaceID: ws, JobID: id, Sequence: after, Limit: limit})
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	next := after
	for _, item := range items {
		if item.Sequence > next {
			next = item.Sequence
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_seq": next})
}

func trainingLimit(w http.ResponseWriter, r *http.Request, defaultValue int32) (int32, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultValue, true
	}
	n, e := strconv.Atoi(raw)
	if e != nil || n < 1 || n > 1000 {
		writeError(w, 400, "limit must be between 1 and 1000")
		return 0, false
	}
	return int32(n), true
}

var trainingHTTPSecretPattern = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)
var trainingHTTPBootstrapCodePattern = regexp.MustCompile(`(?i)(\bbootstrap[_ -]?code\s*[=:]\s*)("[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&]+)`)
var trainingHTTPPrivateKeyPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)

func trainingHTTPError(w http.ResponseWriter, e error, requests ...*http.Request) {
	if e == nil {
		return
	}
	var request *http.Request
	if len(requests) > 0 {
		request = requests[0]
		if request != nil && request.Context().Err() != nil {
			return
		}
	}
	switch {
	case errors.Is(e, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "training operation timed out")
	case errors.Is(e, context.Canceled):
		writeError(w, http.StatusInternalServerError, "training operation failed")
	case errors.Is(e, service.ErrTrainingInvalid):
		writeErrorCode(w, 400, "invalid_training_input", "training input is invalid")
	case errors.Is(e, service.ErrTrainingForbidden):
		writeErrorCode(w, 403, "training_forbidden", "training action is not permitted")
	case errors.Is(e, service.ErrTrainingLeaseLost):
		writeErrorCode(w, 409, "lease_lost", "worker lease is no longer valid")
	case errors.Is(e, service.ErrTrainingConflict):
		writeErrorCode(w, 409, "training_conflict", "training state changed; refresh and retry")
	case errors.Is(e, service.ErrTrainingDatasetIneligible):
		if payload, ok := service.TrainingDatasetIneligiblePayload(e); ok {
			writeJSON(w, 409, payload)
		} else {
			writeErrorCode(w, 409, "dataset_ineligible", "dataset is not eligible for training")
		}
	case errors.Is(e, service.ErrTrainingUnauthorized):
		writeErrorCode(w, 401, "training_unauthorized", "worker credentials are invalid")
	case errors.Is(e, service.ErrTrainingArtifactInvalid):
		writeErrorCode(w, 422, "artifact_validation_failed", "training artifacts failed control-plane validation")
	case errors.Is(e, pgx.ErrNoRows):
		writeError(w, 404, "training resource not found")
	default:
		message := trainingHTTPPrivateKeyPattern.ReplaceAllString(e.Error(), "[redacted private key]")
		message = service.RedactTrainingText(message)
		message = trainingHTTPBootstrapCodePattern.ReplaceAllString(message, "${1}[redacted]")
		message = trainingHTTPSecretPattern.ReplaceAllString(message, "[redacted]")
		attributes := []any{
			"error_type", fmt.Sprintf("%T", e),
			"error", message,
		}
		if request != nil {
			attributes = append(attributes, logger.RequestAttrs(request)...)
		}
		slog.Error("training request failed", attributes...)
		writeError(w, 500, "training operation failed")
	}
}

func decodeTrainingToolArgs(raw json.RawMessage, out any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out) == nil
}
func parseUUIDSilent(raw string) (pgtype.UUID, bool) {
	id, e := util.ParseUUID(raw)
	return id, e == nil && id.Valid
}

// HarnessTraining is the only policy-authorized entry to training tools.
func (h *Handler) HarnessTraining(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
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
	_ = task
	project := pgtype.UUID{}
	if snap != nil && snap.ProjectID != "" {
		project, _ = parseUUIDSilent(snap.ProjectID)
	}
	ws := agent.WorkspaceID
	ctx := r.Context()
	switch req.Tool {
	case "training_list_workers":
		var a struct {
			Labels             map[string]string `json:"labels"`
			ComputeType        string            `json:"compute_type"`
			MinFreeMemoryBytes int64             `json:"min_free_memory_bytes"`
			GPUCount           int32             `json:"gpu_count"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) || (a.ComputeType != "" && a.ComputeType != "cpu" && a.ComputeType != "gpu") || a.MinFreeMemoryBytes < 0 || a.GPUCount < 0 || a.GPUCount > 8 {
			writeError(w, 400, "invalid arguments")
			return
		}
		items, e := s.ListWorkers(ctx, ws)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		items = onlineTrainingWorkers(items, time.Now())
		for i := range items {
			items[i].Worker.Hostname = ""
		}
		if a.ComputeType != "" || a.MinFreeMemoryBytes > 0 || a.GPUCount > 0 || len(a.Labels) > 0 {
			requiredGPUs := a.GPUCount
			if a.MinFreeMemoryBytes > 0 && requiredGPUs == 0 {
				requiredGPUs = 1
			}
			filtered := items[:0]
			for _, item := range items {
				var workerLabels map[string]string
				if json.Unmarshal(item.Worker.Labels, &workerLabels) != nil {
					continue
				}
				labelsMatch := true
				for key, value := range a.Labels {
					if workerLabels[key] != value {
						labelsMatch = false
						break
					}
				}
				if !labelsMatch {
					continue
				}
				var hardware service.TrainingHardware
				if json.Unmarshal(item.Worker.Hardware, &hardware) != nil {
					continue
				}
				computeType := hardware.ComputeType
				if computeType == "" {
					computeType = "cpu"
					if len(hardware.GPUs) > 0 {
						computeType = "gpu"
					}
				}
				if a.ComputeType != "" && computeType != a.ComputeType {
					continue
				}
				available := make(map[int32]bool, len(hardware.AvailableIndices))
				for _, index := range hardware.AvailableIndices {
					available[index] = true
				}
				matching := int32(0)
				for _, gpu := range hardware.GPUs {
					if available[gpu.Index] && gpu.FreeMemoryBytes >= a.MinFreeMemoryBytes {
						matching++
					}
				}
				if matching >= requiredGPUs {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		workerViews := make([]trainingWorkerView, 0, len(items))
		for _, item := range items {
			workerViews = append(workerViews, publicTrainingWorkerListItem(item))
		}
		writeJSON(w, 200, map[string]any{"items": workerViews})
	case "training_list_datasets":
		var a struct {
			ProjectID  string   `json:"project_id"`
			ClassNames []string `json:"class_names"`
			TaskType   string   `json:"task_type"`
			Cursor     string   `json:"cursor"`
			Limit      int32    `json:"limit"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		cursor := pgtype.UUID{}
		if a.Cursor != "" {
			var valid bool
			cursor, valid = parseUUIDSilent(a.Cursor)
			if !valid {
				writeError(w, 400, "invalid cursor")
				return
			}
		}
		if a.ProjectID != "" {
			requestedProject, valid := parseUUIDSilent(a.ProjectID)
			if !valid {
				writeError(w, 400, "invalid project_id")
				return
			}
			if project.Valid && project != requestedProject {
				writeErrorCode(w, 403, "training_forbidden", "dataset is outside the task project")
				return
			}
			project = requestedProject
		}
		limit := a.Limit
		if limit == 0 {
			limit = 30
		}
		if limit < 1 || limit > 100 {
			writeError(w, 400, "invalid limit")
			return
		}
		items, e := s.ListDatasets(ctx, ws, project, cursor, limit)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		nextCursor := nextTrainingDatasetCursor(items, limit)
		if len(a.ClassNames) > 0 {
			wanted := map[string]bool{}
			for _, name := range a.ClassNames {
				wanted[name] = true
			}
			filtered := items[:0]
			for _, item := range items {
				match := true
				for name := range wanted {
					found := false
					for _, class := range item.Classes {
						if class == name {
							found = true
						}
					}
					if !found {
						match = false
					}
				}
				if match {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		if taskType := strings.TrimSpace(a.TaskType); taskType != "" {
			normalizedTaskType, supported := service.NormalizeTrainingTaskType(taskType)
			if !supported {
				writeError(w, 400, "invalid task_type")
				return
			}
			filtered := items[:0]
			for _, item := range items {
				if item.TaskType == normalizedTaskType {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		writeJSON(w, 200, map[string]any{"items": items, "next_cursor": nextCursor})
	case "training_get_dataset":
		var a struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		asset, valid := parseUUIDSilent(a.AssetID)
		if !valid {
			writeError(w, 400, "invalid asset_id")
			return
		}
		version, valid := parseUUIDSilent(a.VersionID)
		if !valid {
			writeError(w, 400, "invalid version_id")
			return
		}
		item, manifest, e := s.GetDataset(ctx, ws, project, asset, version)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		files := make([]map[string]any, 0, len(manifest.Files))
		for _, file := range manifest.Files {
			files = append(files, map[string]any{"relative_path": file.RelativePath, "size": file.Size, "sha256": file.SHA256, "role": file.Role})
		}
		writeJSON(w, 200, map[string]any{"dataset": item, "files_summary": map[string]any{"count": len(files), "items": files}, "split_summary": map[string]any{"split": item.Split, "manifest_digest": item.ManifestDigest}, "eligibility": item.Eligible, "blocking_reasons": item.BlockingReasons})
	case "training_derive_yolo_dataset":
		if snap == nil || !snap.IsStrict() {
			writeErrorCode(w, http.StatusForbidden, "training_forbidden", "deriving a dataset requires an explicit training tool grant")
			return
		}
		if _, granted := snap.CustomToolMaxCalls("training", req.Tool); !granted {
			writeErrorCode(w, http.StatusForbidden, "training_forbidden", "deriving a dataset requires an explicit training tool grant")
			return
		}
		var a struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return
		}
		asset, valid := parseUUIDOrBadRequest(w, a.AssetID, "asset_id")
		if !valid {
			return
		}
		version, valid := parseUUIDOrBadRequest(w, a.VersionID, "version_id")
		if !valid {
			return
		}
		derived, e := s.DeriveYOLODataset(ctx, ws, project, agent.ID, asset, version)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		writeJSON(w, http.StatusCreated, derived)
	case "training_get_capabilities":
		writeJSON(w, 200, map[string]any{"frameworks": []string{"ultralytics"}, "models": []string{"yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"}, "task_types": []string{"yolo_detect", "yolo_seg"}, "hyperparameters": trainingrecipe.Schema(), "limits": map[string]any{"epochs": 300, "batch": 256, "gpu_count": 8, "cpu_count": 64, "timeout_seconds": 604800}, "protocol_version": 1})
	case "training_preview_recipe":
		var a struct {
			Recipe json.RawMessage `json:"recipe"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		out, e := s.Preflight(ctx, ws, project, a.Recipe)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		writeJSON(w, 200, out)
	case "training_propose_job":
		var a struct {
			Recipe        json.RawMessage `json:"recipe"`
			Title         string          `json:"title"`
			IssueID       string          `json:"issue_id"`
			ChatSessionID string          `json:"chat_session_id"`
			OperationID   string          `json:"operation_id"`
			AutoQueue     bool            `json:"auto_queue"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		if a.AutoQueue {
			writeErrorCode(w, 403, "training_confirmation_required", "training proposals require human confirmation")
			return
		}
		job, e := s.ProposeJob(ctx, ws, agent.ID, project, "agent", service.TrainingProposalInput{Recipe: a.Recipe, Title: a.Title, IssueID: a.IssueID, ChatSessionID: a.ChatSessionID, OperationID: a.OperationID})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		view, e := s.JobView(ctx, job)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		writeJSON(w, 201, view)
	case "training_list_jobs":
		var a struct {
			Status           string `json:"status"`
			DatasetVersionID string `json:"dataset_version_id"`
			Cursor           string `json:"cursor"`
			Limit            int32  `json:"limit"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		cursor := pgtype.UUID{}
		dataset := pgtype.UUID{}
		var valid bool
		if a.Cursor != "" {
			cursor, valid = parseUUIDSilent(a.Cursor)
			if !valid {
				writeError(w, 400, "invalid cursor")
				return
			}
		}
		if a.DatasetVersionID != "" {
			dataset, valid = parseUUIDSilent(a.DatasetVersionID)
			if !valid {
				writeError(w, 400, "invalid dataset_version_id")
				return
			}
		}
		limit := a.Limit
		if limit == 0 {
			limit = 40
		}
		if limit < 1 || limit > 100 {
			writeError(w, 400, "invalid limit")
			return
		}
		rows, e := s.Queries.ListTrainingJobs(ctx, db.ListTrainingJobsParams{WorkspaceID: ws, ProjectID: project, DatasetVersionID: dataset, Status: a.Status, Cursor: cursor, PageLimit: limit})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		items := make([]service.TrainingJobView, 0, len(rows))
		for _, row := range rows {
			view, e := s.JobView(ctx, row)
			if e != nil {
				trainingHTTPError(w, e, r)
				return
			}
			items = append(items, view)
		}
		writeJSON(w, 200, map[string]any{"items": items})
	case "training_get_job":
		var a struct {
			JobID string `json:"job_id"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		id, valid := parseUUIDSilent(a.JobID)
		if !valid {
			writeError(w, 400, "invalid job_id")
			return
		}
		job, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: id})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		if project.Valid && job.ProjectID != project {
			writeErrorCode(w, 403, "training_forbidden", "job is outside the task project")
			return
		}
		view, e := s.JobView(ctx, job)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		writeJSON(w, 200, view)
	case "training_get_logs", "training_get_metrics":
		var a struct {
			JobID    string `json:"job_id"`
			AfterSeq int64  `json:"after_seq"`
			Limit    int32  `json:"limit"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) || a.AfterSeq < 0 {
			writeError(w, 400, "invalid arguments")
			return
		}
		id, valid := parseUUIDSilent(a.JobID)
		if !valid {
			writeError(w, 400, "invalid job_id")
			return
		}
		job, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: id})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		if project.Valid && job.ProjectID != project {
			writeErrorCode(w, 403, "training_forbidden", "job is outside the task project")
			return
		}
		limit := a.Limit
		if limit == 0 {
			limit = 100
		}
		if limit < 1 || limit > 1000 {
			writeError(w, 400, "invalid limit")
			return
		}
		if req.Tool == "training_get_logs" {
			items, e := s.Queries.ListTrainingLogs(ctx, db.ListTrainingLogsParams{WorkspaceID: ws, JobID: id, Sequence: a.AfterSeq, Limit: limit})
			if e != nil {
				trainingHTTPError(w, e, r)
				return
			}
			next := a.AfterSeq
			for _, i := range items {
				if i.Sequence > next {
					next = i.Sequence
				}
			}
			writeJSON(w, 200, map[string]any{"items": items, "next_seq": next})
			return
		}
		items, e := s.Queries.ListTrainingMetrics(ctx, db.ListTrainingMetricsParams{WorkspaceID: ws, JobID: id, Sequence: a.AfterSeq, Limit: limit})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		next := a.AfterSeq
		for _, i := range items {
			if i.Sequence > next {
				next = i.Sequence
			}
		}
		writeJSON(w, 200, map[string]any{"items": items, "next_seq": next})
	case "training_propose_cancel":
		var a struct {
			JobID       string `json:"job_id"`
			Reason      string `json:"reason"`
			OperationID string `json:"operation_id"`
		}
		if !decodeTrainingToolArgs(req.Arguments, &a) {
			writeError(w, 400, "invalid arguments")
			return
		}
		id, valid := parseUUIDSilent(a.JobID)
		if !valid {
			writeError(w, 400, "invalid job_id")
			return
		}
		job, e := s.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: id})
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		if project.Valid && job.ProjectID != project {
			writeErrorCode(w, 403, "training_forbidden", "job is outside the task project")
			return
		}
		proposal, e := s.ProposeCancel(ctx, ws, id, agent.ID, a.Reason, a.OperationID)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		writeJSON(w, 201, map[string]any{"proposal_id": proposal.ID, "status": proposal.Status, "job_id": id})
	default:
		writeErrorCode(w, 403, "training_tool_denied", "training tool is not permitted")
	}
}
