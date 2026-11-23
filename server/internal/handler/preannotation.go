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
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agentstate"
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
		WorkspaceID string `json:"workspace_id"`
		Name        string `json:"name"`
		BaseURL     string `json:"base_url"`
		Token       string `json:"token"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 128<<10 || dec.Decode(&configs) != nil || dec.Decode(new(any)) != io.EOF || len(configs) > 100 {
		return errors.New("invalid preannotation connection configuration")
	}
	clients := map[string]service.PreannotationCVAT{}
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
		clients[key] = client
	}
	h.Preannotation = &service.PreannotationService{Tasks: h.TaskService, Connection: func(workspace, name string) (service.PreannotationCVAT, error) {
		client := clients[workspace+":"+name]
		if client == nil {
			return nil, errors.New("preannotation connection is unavailable for this workspace")
		}
		return client, nil
	}, ValidateSource: h.validatePreannotationSource}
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
	actor, actorID := h.resolveActor(r, requestUserID(r), uuidToString(issue.WorkspaceID))
	originator := h.invokeOriginatorFromRequest(r, actor, actorID)
	member, e := util.ParseUUID(originator)
	if e != nil {
		writeError(w, 403, "a human originator is required")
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
	result, e := h.Preannotation.Control(r.Context(), issue.WorkspaceID, id, user, chi.URLParam(r, "action"))
	preannotationResponse(w, result, e)
}

func (h *Handler) NativeSubmitPreannotation(w http.ResponseWriter, r *http.Request) {
	if h.Preannotation == nil {
		writeError(w, 503, "preannotation is not configured")
		return
	}
	var req pa.SubmitRequest
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, session, e := h.authorizeNativeInferenceLease(r, chi.URLParam(r, "taskId"), req.Claim)
	if e != nil {
		writeError(w, 403, "native crop submission authorization failed")
		return
	}
	batch, e := pa.TaskBatch(task.Context)
	if e != nil || batch == nil {
		writeError(w, 403, "this is not a managed crop run")
		return
	}
	var cp agentstate.Checkpoint
	if json.Unmarshal(session.Checkpoint, &cp) != nil {
		writeError(w, 409, "invalid crop checkpoint")
		return
	}
	call, ok := nativeWriteCall(cp, req.CallID, false)
	if !ok || call.Name != pa.SubmitToolName {
		writeError(w, 409, "crop result must belong to a started submission tool")
		return
	}
	var expected pa.Result
	if e = pa.DecodeResult(call.Arguments, &expected); e != nil {
		writeError(w, 400, e.Error())
		return
	}
	a, _ := json.Marshal(expected)
	b, _ := json.Marshal(req.Result)
	if !bytes.Equal(a, b) {
		writeError(w, 409, "crop result differs from the started tool arguments")
		return
	}
	inspected := false
	for _, message := range cp.ModelMessages() {
		for _, ref := range message.Attachments {
			inspected = inspected || ref.ID == batch.UnitID
		}
	}
	if !inspected {
		writeError(w, 409, "crop pixels were not selected in this run")
		return
	}
	digest, e := h.Preannotation.SubmitNative(r.Context(), session.WorkspaceID, task.ID, req)
	preannotationResponse(w, map[string]any{"unit_id": batch.UnitID, "result_sha256": digest, "committed": e == nil}, e)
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
