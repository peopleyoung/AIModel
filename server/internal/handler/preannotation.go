package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

// ConfigurePreannotation binds credentials to operator-selected workspace/origin
// pairs. The feature remains unavailable when no connections are configured.
func (h *Handler) ConfigurePreannotation(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var configs []struct {
		WorkspaceID string   `json:"workspace_id"`
		Name        string   `json:"name"`
		BaseURL     string   `json:"base_url"`
		Token       string   `json:"token"`
		TaskIDs     []string `json:"task_ids"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 128<<10 || dec.Decode(&configs) != nil || dec.Decode(new(any)) != io.EOF || len(configs) > 100 {
		return errors.New("invalid preannotation connection configuration")
	}
	clients := map[string]service.PreannotationCVAT{}
	targets := map[string][]string{}
	for _, cfg := range configs {
		id, e := util.ParseUUID(cfg.WorkspaceID)
		if e != nil || cfg.Name == "" || len(cfg.Name) > 40 {
			return errors.New("invalid preannotation connection identity")
		}
		client, e := pa.NewCVATClient(cfg.BaseURL, cfg.Token, nil)
		if e != nil {
			return e
		}
		key := uuidToString(id) + ":" + cfg.Name
		if clients[key] != nil {
			return errors.New("duplicate preannotation connection")
		}
		for _, taskID := range cfg.TaskIDs {
			n, err := strconv.Atoi(taskID)
			if err != nil || n <= 0 || strconv.Itoa(n) != taskID {
				return errors.New("invalid configured CVAT task identity")
			}
		}
		clients[key] = client
		targets[key] = cfg.TaskIDs
	}
	h.Preannotation = &service.PreannotationService{Tasks: h.TaskService, Connection: func(workspace, name string) (service.PreannotationCVAT, error) {
		client := clients[workspace+":"+name]
		if client == nil {
			return nil, errors.New("preannotation connection is unavailable for this workspace")
		}
		return client, nil
	}, ValidateSource: h.validatePreannotationSource, TrainingTargetAllowed: func(workspace, connection, task string) bool {
		return slices.Contains(targets[workspace+":"+connection], task)
	}}
	if h.AssetTraining != nil {
		h.AssetTraining.ProcessPreannotation = h.Preannotation
	}
	return nil
}

func (h *Handler) preannotationSource(ctx context.Context, w db.PreannotationWorkflow, item pa.Item) (db.Attachment, []byte, error) {
	id, e := util.ParseUUID(item.AttachmentID)
	if e != nil || h.Storage == nil {
		return db.Attachment{}, nil, errors.New("preannotation: source is unavailable")
	}
	att, e := h.Queries.GetAttachment(ctx, db.GetAttachmentParams{WorkspaceID: w.WorkspaceID, ID: id})
	if e != nil || att.IssueID != w.SourceIssueID || att.Filename != item.Filename || !strings.HasPrefix(att.ContentType, "image/") || att.SizeBytes > 4<<20 {
		return db.Attachment{}, nil, errors.New("preannotation: source scope or metadata changed")
	}
	r, e := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(att.Url))
	if e != nil {
		return att, nil, errors.New("preannotation: source object is unavailable")
	}
	defer r.Close()
	data, e := readNativeAttachmentData(r, 4<<20)
	if e != nil {
		return att, nil, e
	}
	sum := sha256.Sum256(data)
	cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64_000_000 || cfg.Width != item.Width || cfg.Height != item.Height || hex.EncodeToString(sum[:]) != item.SHA256 {
		return att, nil, errors.New("preannotation: source content or dimensions changed")
	}
	return att, data, nil
}
func (h *Handler) validatePreannotationSource(ctx context.Context, w db.PreannotationWorkflow, item pa.Item) error {
	_, _, e := h.preannotationSource(ctx, w, item)
	return e
}

func (h *Handler) CreatePreannotation(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	actor, actorID := h.resolveActor(r, requestUserID(r), uuidToString(issue.WorkspaceID))
	if actor != "member" {
		writeError(w, 403, "only a member can start a preannotation workflow")
		return
	}
	if h.Preannotation == nil {
		writeError(w, 503, "preannotation connections are not configured")
		return
	}
	var in struct {
		WorkflowID   string    `json:"workflow_id"`
		AgentID      string    `json:"agent_id"`
		Connection   string    `json:"connection"`
		CVATTaskID   string    `json:"cvat_task_id"`
		Instructions string    `json:"instructions"`
		Labels       []string  `json:"labels"`
		Items        []pa.Item `json:"items"`
	}
	if !decodeNativeSessionRequest(w, r, &in) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, in.WorkflowID, "workflow_id")
	if !ok {
		return
	}
	agentID, ok := parseUUIDOrBadRequest(w, in.AgentID, "agent_id")
	if !ok {
		return
	}
	originator := h.invokeOriginatorFromRequest(r, actor, actorID)
	member, e := util.ParseUUID(originator)
	if e != nil {
		writeError(w, 403, "a human originator is required")
		return
	}
	link, e := h.Queries.GetTrainingProcessIssue(r.Context(), db.GetTrainingProcessIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if e == nil {
		process, err := h.trainingProcesses().Get(r.Context(), issue.WorkspaceID, link.ProcessID, member)
		if err != nil {
			publicationError(w, err)
			return
		}
		hasRole := slices.ContainsFunc(process.Roles, func(role service.TrainingProcessRole) bool { return role.AgentID == agentID.String() })
		allowed := h.Preannotation.TrainingTargetAllowed
		if !process.CanEdit || !hasRole || allowed == nil || !allowed(issue.WorkspaceID.String(), in.Connection, in.CVATTaskID) {
			writeError(w, 403, "training process, agent role or annotation target is unavailable")
			return
		}
		if process.BlockedReason != "" {
			writeError(w, 409, "G1 must be approved before preparing data")
			return
		}
	} else if !errors.Is(e, pgx.ErrNoRows) || in.Items == nil {
		writeError(w, 400, "automatic attachment inventory requires a linked training process issue")
		return
	}
	agent, e := h.Queries.GetAgent(r.Context(), agentID)
	if e != nil || agent.WorkspaceID != issue.WorkspaceID || !service.CanMemberInvokeAgent(r.Context(), h.Queries, agent, member, issue.WorkspaceID) {
		writeError(w, 403, "agent is unavailable")
		return
	}
	model, e := h.workspaceModelRow(r.Context(), issue.WorkspaceID, agent.Model.String)
	if e != nil || model == nil {
		writeError(w, 400, "select an enabled workspace vision model before starting preannotation")
		return
	}
	client, e := h.modelRowClient(*model)
	if e != nil {
		writeError(w, 503, "preannotation model is unavailable")
		return
	}
	caps, e := client.NativeCapabilities()
	if e != nil || !caps.ImageInput {
		writeError(w, 400, "preannotation requires a vision-capable native model")
		return
	}
	connection, e := h.Preannotation.Connection(uuidToString(issue.WorkspaceID), in.Connection)
	if e != nil {
		writeError(w, 400, e.Error())
		return
	}
	// Retried creates return their existing workflow before inspecting a target
	// which may legitimately contain the baseline from that very workflow.
	if prior, e := h.Queries.GetPreannotationWorkflow(r.Context(), db.GetPreannotationWorkflowParams{WorkspaceID: issue.WorkspaceID, ID: id}); e == nil {
		if prior.IssueID != issue.ID || prior.AgentID != agentID || prior.AccountableUserID != member || prior.CvatTaskID != in.CVATTaskID || prior.ConnectionName != in.Connection || prior.Instructions != in.Instructions {
			writeError(w, 409, "workflow identity is already used by a different specification")
			return
		}
		var baseline pa.CVATSnapshot
		if json.Unmarshal(prior.CvatBaseline, &baseline) != nil {
			writeError(w, 500, "invalid workflow baseline")
			return
		}
		if in.Items == nil {
			items, err := h.Queries.ListPreannotationItems(r.Context(), id)
			if err != nil {
				writeError(w, 500, "could not load the fixed source inventory")
				return
			}
			for _, item := range items {
				in.Items = append(in.Items, pa.Item{AttachmentID: item.AttachmentID.String(), Filename: item.Filename, SHA256: item.Sha256, Frame: int(item.FrameIndex), Width: int(item.Width), Height: int(item.Height)})
			}
		}
		pinned := prior.ModelConfig
		result, e := h.Preannotation.Create(r.Context(), service.PreannotationCreate{ID: id, WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, AgentID: agentID, AccountableUserID: member, ConnectionName: in.Connection, CVATTaskID: in.CVATTaskID, Instructions: in.Instructions, Labels: in.Labels, Items: in.Items, ModelConfig: pinned, Baseline: baseline})
		preannotationResponse(w, result, e)
		return
	}
	baseline, e := connection.Snapshot(r.Context(), in.CVATTaskID)
	if e != nil {
		writeError(w, 502, e.Error())
		return
	}
	if in.Items == nil {
		in.Items, e = h.inventoryPreannotationFrames(r.Context(), issue, baseline.Frames)
		if e != nil {
			preannotationResponse(w, nil, e)
			return
		}
	}
	raw, _ := json.Marshal(taskModelSnapshot{Model: *model, Credential: model.ApiKeyEncrypted})
	result, e := h.Preannotation.Create(r.Context(), service.PreannotationCreate{ID: id, WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, AgentID: agentID, AccountableUserID: member, ConnectionName: in.Connection, CVATTaskID: in.CVATTaskID, Instructions: in.Instructions, Labels: in.Labels, Items: in.Items, ModelConfig: raw, Baseline: baseline})
	preannotationResponse(w, result, e)
}
func preannotationResponse(w http.ResponseWriter, value any, err error) {
	if err != nil {
		if errors.Is(err, service.ErrPreannotationConflict) {
			writeError(w, 409, err.Error())
		} else if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "preannotation workflow is unavailable")
		} else {
			writeError(w, 400, err.Error())
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, value)
}
func (h *Handler) ListPreannotation(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if h.Preannotation == nil {
		writeJSON(w, 200, []any{})
		return
	}
	rows, e := h.Queries.ListIssuePreannotationWorkflows(r.Context(), db.ListIssuePreannotationWorkflowsParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if e != nil {
		writeError(w, 500, "cannot list preannotation workflows")
		return
	}
	out := []service.PreannotationProgress{}
	for _, row := range rows {
		progress, e := h.Preannotation.Status(r.Context(), issue.WorkspaceID, row.ID)
		if e != nil {
			writeError(w, 500, "cannot read preannotation progress")
			return
		}
		actor, actorID := h.resolveActor(r, requestUserID(r), uuidToString(issue.WorkspaceID))
		progress.CanControl = actor == "member" && actorID == row.AccountableUserID.String()
		out = append(out, progress)
	}
	preannotationResponse(w, out, nil)
}
func (h *Handler) ControlPreannotation(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if h.Preannotation == nil {
		writeError(w, 503, "preannotation is not configured")
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "workflowID"), "workflow_id")
	if !ok {
		return
	}
	row, e := h.Queries.GetPreannotationWorkflow(r.Context(), db.GetPreannotationWorkflowParams{WorkspaceID: issue.WorkspaceID, ID: id})
	if e != nil || row.IssueID != issue.ID {
		writeError(w, 404, "preannotation workflow is unavailable")
		return
	}
	actor, _ := h.resolveActor(r, requestUserID(r), uuidToString(issue.WorkspaceID))
	if actor != "member" {
		writeError(w, 403, "only the initiating member may control preannotation")
		return
	}
	user, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	if action == "export-delivery" {
		raw, err := h.Preannotation.ExportDelivery(r.Context(), issue.WorkspaceID, id, user)
		if err != nil {
			preannotationResponse(w, nil, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
		return
	}
	result, e := h.Preannotation.Control(r.Context(), issue.WorkspaceID, id, user, action)
	preannotationResponse(w, result, e)
}

func (h *Handler) HarnessSubmitPreannotation(w http.ResponseWriter, r *http.Request) {
	if h.Preannotation == nil {
		writeError(w, 503, "preannotation is not configured")
		return
	}
	var req pa.SubmitRequest
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), req.Claim)
	if err != nil {
		writeError(w, 403, "crop run authorization failed")
		return
	}
	batch, err := pa.TaskBatch(task.Context)
	if err != nil || batch == nil {
		writeError(w, 403, "this is not a managed crop run")
		return
	}
	digest, err := h.Preannotation.SubmitRun(r.Context(), parseUUID(middleware.DaemonWorkspaceIDFromContext(r.Context())), task.ID, req)
	preannotationResponse(w, map[string]any{"unit_id": batch.UnitID, "result_sha256": digest, "committed": err == nil}, err)
}

func (h *Handler) nativePreannotationAttachment(r *http.Request, task db.AgentTaskQueue, id string) (db.Attachment, []byte, error) {
	batch, e := pa.TaskBatch(task.Context)
	if e != nil || batch == nil || id != batch.UnitID {
		return db.Attachment{}, nil, errors.New("preannotation: attachment is outside assigned crop")
	}
	ws := parseUUID(middleware.DaemonWorkspaceIDFromContext(r.Context()))
	unit, e := h.Queries.GetPreannotationTaskUnit(r.Context(), db.GetPreannotationTaskUnitParams{WorkspaceID: ws, TaskID: task.ID})
	if e != nil || uuidToString(unit.ID) != id {
		return db.Attachment{}, nil, errors.New("preannotation: crop lease is unavailable")
	}
	flow, e := h.Queries.GetPreannotationWorkflow(r.Context(), db.GetPreannotationWorkflowParams{WorkspaceID: ws, ID: unit.WorkflowID})
	if e != nil {
		return db.Attachment{}, nil, e
	}
	item, e := h.Queries.GetPreannotationItem(r.Context(), db.GetPreannotationItemParams{WorkspaceID: ws, WorkflowID: flow.ID, AttachmentID: unit.AttachmentID})
	if e != nil {
		return db.Attachment{}, nil, e
	}
	meta := pa.Item{AttachmentID: uuidToString(item.AttachmentID), Filename: item.Filename, SHA256: item.Sha256, Width: int(item.Width), Height: int(item.Height)}
	att, data, e := h.preannotationSource(r.Context(), flow, meta)
	if e != nil {
		return att, nil, e
	}
	source, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		return att, nil, errors.New("preannotation: crop decode failed")
	}
	var region pa.Region
	if json.Unmarshal(unit.Region, &region) != nil {
		return att, nil, errors.New("preannotation: invalid crop")
	}
	bounds := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
	if region.Width <= 0 || region.Height <= 0 || region.Width > 2048 || region.Height > 2048 || !bounds.In(source.Bounds()) {
		return att, nil, errors.New("preannotation: crop exceeds source bounds")
	}
	crop := image.NewRGBA(image.Rect(0, 0, region.Width, region.Height))
	draw.Draw(crop, crop.Bounds(), source, bounds.Min, draw.Src)
	var out bytes.Buffer
	if jpeg.Encode(&out, crop, &jpeg.Options{Quality: 95}) != nil || out.Len() > 4<<20 {
		return att, nil, errors.New("preannotation: crop exceeds image transport budget")
	}
	att.ID = unit.ID
	att.ContentType = "image/jpeg"
	att.Filename = "assigned-crop.jpg"
	att.SizeBytes = int64(out.Len())
	return att, out.Bytes(), nil
}

// Keep a managed task bound to its enabled workflow on every session/model
// request, including lease watchers; old daemon behavior fails closed.
func (h *Handler) authorizePreannotationTask(r *http.Request, task db.AgentTaskQueue) error {
	batch, e := pa.TaskBatch(task.Context)
	if e != nil {
		return e
	}
	if batch == nil {
		return nil
	}
	ws, e := h.TaskService.ResolveTaskWorkspaceIDChecked(r.Context(), task)
	if e != nil {
		return e
	}
	unit, e := h.Queries.GetPreannotationTaskUnit(r.Context(), db.GetPreannotationTaskUnitParams{WorkspaceID: parseUUID(ws), TaskID: task.ID})
	if e != nil || uuidToString(unit.ID) != batch.UnitID {
		return errors.New("preannotation workflow is paused or assignment was superseded")
	}
	flow, e := h.Queries.GetPreannotationWorkflow(r.Context(), db.GetPreannotationWorkflowParams{WorkspaceID: parseUUID(ws), ID: unit.WorkflowID})
	if e != nil {
		return e
	}
	if _, e = h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{UserID: flow.AccountableUserID, WorkspaceID: flow.WorkspaceID}); e != nil {
		return errors.New("preannotation initiating member is unavailable")
	}
	if !task.DispatchedAt.Valid || time.Since(task.DispatchedAt.Time) > 30*time.Minute {
		return errors.New("preannotation crop exceeded its execution window")
	}
	return nil
}

func (h *Handler) inventoryPreannotationFrames(ctx context.Context, issue db.Issue, frames []pa.CVATFrame) ([]pa.Item, error) {
	if h.Storage == nil || len(frames) == 0 || len(frames) > 1000 {
		return nil, errors.New("preannotation: source storage or supported frame count is unavailable")
	}
	attachments, err := h.Queries.ListAttachmentsByIssue(ctx, db.ListAttachmentsByIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return nil, errors.New("preannotation: source attachments are unavailable")
	}
	byName := map[string]db.Attachment{}
	for _, att := range attachments {
		if !strings.HasPrefix(att.ContentType, "image/") {
			continue
		}
		if _, exists := byName[att.Filename]; exists {
			return nil, errors.New("preannotation: image names must be unique")
		}
		byName[att.Filename] = att
	}
	items := make([]pa.Item, 0, len(frames))
	for frameIndex, frame := range frames {
		att, exists := byName[frame.Name]
		if !exists || att.SizeBytes > 4<<20 {
			return nil, errors.New("preannotation: every CVAT frame needs a matching source image of at most 4 MiB")
		}
		reader, err := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(att.Url))
		if err != nil {
			return nil, errors.New("preannotation: source image is unavailable")
		}
		data, err := readNativeAttachmentData(reader, 4<<20)
		_ = reader.Close()
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		items = append(items, pa.Item{AttachmentID: att.ID.String(), Filename: frame.Name, SHA256: hex.EncodeToString(sum[:]), Frame: frameIndex, Width: frame.Width, Height: frame.Height})
	}
	return items, nil
}
