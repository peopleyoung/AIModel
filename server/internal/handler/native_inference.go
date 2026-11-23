package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agentstate"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

type nativeAuthorizationDisposition uint8

const (
	nativeAuthorizationDenied nativeAuthorizationDisposition = iota + 1
	nativeAuthorizationUnavailable
)

type nativeAuthorizationError struct {
	disposition nativeAuthorizationDisposition
	stage       string
	err         error
}

func (e *nativeAuthorizationError) Error() string { return e.err.Error() }
func (e *nativeAuthorizationError) Unwrap() error { return e.err }

func nativeAuthorizationQueryError(stage string, err error, deniedMessage string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return &nativeAuthorizationError{disposition: nativeAuthorizationDenied, stage: stage, err: errors.New(deniedMessage)}
	}
	return &nativeAuthorizationError{disposition: nativeAuthorizationUnavailable, stage: stage, err: err}
}

func nativeAuthorizationDeniedError(stage, message string) error {
	return &nativeAuthorizationError{disposition: nativeAuthorizationDenied, stage: stage, err: errors.New(message)}
}

func (h *Handler) validateNativeAgentModel(w http.ResponseWriter, r *http.Request, workspace pgtype.UUID, provider, model string) bool {
	if provider != "native" || model == "" {
		return true
	}
	if _, err := h.workspaceModelClient(r.Context(), workspace, model); err != nil {
		writeError(w, http.StatusBadRequest, "select an enabled model from this workspace")
		return false
	}
	return true
}

// NativeModelConfig exposes capabilities only, never endpoint or credentials.
func (h *Handler) NativeModelConfig(w http.ResponseWriter, r *http.Request) {
	if middleware.DaemonWorkspaceIDFromContext(r.Context()) == "" && r.Header.Get("X-User-ID") == "" {
		writeError(w, http.StatusUnauthorized, "daemon authentication required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	client := h.LLM
	workspace := middleware.DaemonWorkspaceIDFromContext(r.Context())
	if taskID := r.URL.Query().Get("task_id"); taskID != "" {
		id, ok := parseUUIDOrBadRequest(w, taskID, "task_id")
		if !ok {
			return
		}
		task, err := h.Queries.GetAgentTask(r.Context(), id)
		if err != nil {
			writeError(w, 403, "native run authorization failed")
			return
		}
		claim := llm.NativeRequest{Attempt: task.Attempt, DispatchedAt: task.DispatchedAt.Time.Format(time.RFC3339Nano)}
		if _, err = h.loadNativeInferenceRun(r, taskID, claim); err != nil {
			writeError(w, 403, "native run authorization failed")
			return
		}
		client, err = h.nativeTaskModel(r.Context(), task)
		if err != nil {
			writeError(w, 503, "selected model is unavailable")
			return
		}
	} else if workspace != "" {
		var err error
		client, err = h.workspaceModelClient(r.Context(), parseUUID(workspace), "")
		if err != nil {
			writeError(w, 503, "default model is unavailable")
			return
		}
	}
	caps, err := client.NativeCapabilities()
	writeJSON(w, 200, llm.Deployment{Configured: err == nil, Model: client.DefaultModel(), Capabilities: caps, ContextKey: client.ContextKey()})
}

// authorizeNativeInference deliberately avoids membership/runtime/auth caches:
// a paid model step must still belong to this daemon and claim generation now.
func (h *Handler) loadNativeInferenceRun(r *http.Request, taskID string, req llm.NativeRequest) (db.AgentTaskQueue, error) {
	ctx := r.Context()
	workspace := middleware.DaemonWorkspaceIDFromContext(ctx)
	daemonID := middleware.DaemonIDFromContext(ctx)
	if workspace == "" || daemonID == "" {
		return db.AgentTaskQueue{}, errors.New("daemon token required")
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(token, "mdt_") {
		return db.AgentTaskQueue{}, errors.New("daemon token required")
	}
	credential, err := h.Queries.GetDaemonTokenByHash(ctx, auth.HashToken(token))
	if err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationQueryError("credential", err, "daemon credential no longer valid")
	}
	if uuidToString(credential.WorkspaceID) != workspace || credential.DaemonID != daemonID {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("credential", "daemon credential no longer valid")
	}
	taskUUID, err := util.ParseUUID(taskID)
	if err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("task_claim", "run is unavailable")
	}
	task, err := h.Queries.GetAgentTask(ctx, taskUUID)
	if err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationQueryError("task_claim", err, "run is unavailable")
	}
	dispatched, err := time.Parse(time.RFC3339Nano, req.DispatchedAt)
	if err != nil || task.Status != "running" || task.Attempt != req.Attempt || !task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(dispatched) || !task.RuntimeID.Valid {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("task_claim", "run is not an active claim")
	}
	runtime, err := h.Queries.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{ID: task.RuntimeID, WorkspaceID: credential.WorkspaceID})
	if err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationQueryError("runtime", err, "run is not owned by this native runtime")
	}
	if runtime.Provider != "native" || !runtime.DaemonID.Valid || runtime.DaemonID.String != daemonID || runtime.Status != "online" {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("runtime", "run is not owned by this native runtime")
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: runtime.OwnerID, WorkspaceID: credential.WorkspaceID}); err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationQueryError("membership", err, "runtime owner is no longer a member")
	}
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationQueryError("agent", err, "agent is unavailable")
	}
	if agent.WorkspaceID != credential.WorkspaceID {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("agent", "agent is unavailable")
	}
	resolved, err := h.TaskService.ResolveTaskWorkspaceIDChecked(ctx, task)
	if err != nil {
		return db.AgentTaskQueue{}, &nativeAuthorizationError{disposition: nativeAuthorizationUnavailable, stage: "scope", err: err}
	}
	if resolved == "" || resolved != workspace {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("scope", "run workspace is unavailable")
	}
	if err := h.authorizePreannotationTask(r, task); err != nil {
		return db.AgentTaskQueue{}, nativeAuthorizationDeniedError("preannotation", err.Error())
	}
	return task, nil
}

func (h *Handler) authorizeNativeInference(r *http.Request, taskID string, req llm.NativeRequest) error {
	_, row, err := h.authorizeNativeInferenceLease(r, taskID, req)
	if err != nil {
		return err
	}
	var checkpoint agentstate.Checkpoint
	if json.Unmarshal(row.Checkpoint, &checkpoint) != nil || !nativeInferenceHistoryMatches(checkpoint, req.Input.Messages) {
		return nativeAuthorizationDeniedError("checkpoint_history", "native inference must use the durable model history")
	}
	return nil
}

func (h *Handler) authorizeNativeInferenceLease(r *http.Request, taskID string, req llm.NativeRequest) (db.AgentTaskQueue, db.NativeSession, error) {
	task, err := h.loadNativeInferenceRun(r, taskID, req)
	if err != nil {
		return db.AgentTaskQueue{}, db.NativeSession{}, err
	}
	sessionID, err := util.ParseUUID(req.SessionID)
	if err != nil {
		return db.AgentTaskQueue{}, db.NativeSession{}, nativeAuthorizationDeniedError("session_lease", "native inference requires a session")
	}
	lease, err := util.ParseUUID(req.LeaseToken)
	if err != nil {
		return db.AgentTaskQueue{}, db.NativeSession{}, nativeAuthorizationDeniedError("session_lease", "native inference requires a lease")
	}
	row, err := h.Queries.GetNativeSessionForClaim(r.Context(), db.GetNativeSessionForClaimParams{
		ID: sessionID, WorkspaceID: parseUUID(middleware.DaemonWorkspaceIDFromContext(r.Context())),
		AgentID: task.AgentID, TaskID: task.ID, DispatchedAt: task.DispatchedAt, LeaseToken: lease, ExpectedVersion: req.SessionVersion,
	})
	if err != nil {
		return db.AgentTaskQueue{}, db.NativeSession{}, nativeAuthorizationQueryError("session_lease", err, "native inference lease is no longer current")
	}
	return task, row, nil
}

// Image bytes are transient transport data; durable references remain the
// history authority and each active payload must match its reference digest.
func nativeInferenceHistoryMatches(checkpoint agentstate.Checkpoint, messages []llm.ModelMessage) bool {
	latestImageBatch := -1
	for i := range messages {
		if strings.HasPrefix(messages[i].Content, "Analyze image batch ") {
			latestImageBatch = i
		}
	}
	for _, durable := range [][]llm.ModelMessage{checkpoint.ModelMessages(), checkpoint.Messages} {
		if len(durable) != len(messages) {
			continue
		}
		projected := append([]llm.ModelMessage(nil), messages...)
		valid := true
		for i := range projected {
			projected[i].Images = nil
			if len(messages[i].Images) == 0 {
				if i < latestImageBatch && strings.HasPrefix(messages[i].Content, "Analyze image batch ") {
					if len(projected[i].ImageRefs) == 0 {
						projected[i].ImageRefs = durable[i].ImageRefs
					}
					continue
				}
				if len(messages[i].ImageRefs) != 0 || len(durable[i].ImageRefs) != 0 {
					valid = false
					break
				}
				continue
			}
			refs := messages[i].ImageRefs
			if len(refs) == 0 {
				refs = durable[i].ImageRefs
			}
			if len(refs) != len(messages[i].Images) {
				valid = false
				break
			}
			for j, image := range messages[i].Images {
				digest := sha256.Sum256(image.Data)
				if hex.EncodeToString(digest[:]) != refs[j].SHA256 {
					valid = false
					break
				}
			}
			if !valid {
				break
			}
			projected[i].ImageRefs = refs
		}
		if valid && checkpoint.MatchesMessages(projected) {
			return true
		}
	}
	return false
}

// NativeInference is a constrained model-step endpoint, never an arbitrary
// OpenAI proxy. It accepts no upstream headers, endpoint or model overrides.
func (h *Handler) NativeInference(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	if _, ok := parseUUIDOrBadRequest(w, taskID, "task_id"); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req llm.NativeRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid native model request")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "expected one request object")
		return
	}
	if err := h.authorizeNativeInference(r, taskID, req); err != nil {
		writeError(w, http.StatusForbidden, "native run authorization failed")
		return
	}
	task, err := h.loadNativeInferenceRun(r, taskID, req)
	if err != nil {
		writeError(w, 403, "native run authorization failed")
		return
	}
	client, err := h.nativeTaskModel(r.Context(), task)
	if err != nil {
		writeError(w, 503, "selected model is unavailable")
		return
	}
	caps, err := client.NativeCapabilities()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "native model is not configured")
		return
	}
	if batch, _ := pa.TaskBatch(task.Context); batch != nil {
		if !caps.ImageInput || len(req.Input.Tools) != 1 || !reflect.DeepEqual(req.Input.Tools[0], pa.SubmitTool()) {
			writeError(w, 403, "managed preannotation requires its restricted native tool inventory")
			return
		}
		for _, message := range req.Input.Messages {
			if len(message.Images) > 0 || len(message.ImageRefs) > 0 {
				writeError(w, 403, "managed crop images must be hydrated by the server")
				return
			}
			for _, ref := range message.Attachments {
				if ref.ID != batch.UnitID {
					writeError(w, 403, "image is outside managed crop")
					return
				}
			}
		}
	}
	if err := req.Input.Validate(caps); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	ctx = llm.WithCallScope(ctx, llm.CallScope{WorkspaceID: middleware.DaemonWorkspaceIDFromContext(r.Context()), TaskID: taskID, SessionID: req.SessionID, Purpose: "execution"})
	watch := h.watchNativeInference(ctx, cancel, r, taskID, req, "execution")
	defer watch.Stop(cancel)
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(frame llm.Frame) error {
		_ = controller.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err := encoder.Encode(frame); err != nil {
			return err
		}
		return controller.Flush()
	}
	input, err := h.hydrateNativeAttachments(r.WithContext(ctx), taskID, req)
	if err != nil {
		code := nativeAttachmentFailureCode(err)
		slog.Warn("native attachment input failed", "task_id", taskID, "failure_code", code)
		_ = send(llm.Frame{Error: code})
		return
	}
	for i := range input.Messages {
		input.Messages[i].ImageRefs = nil
	}
	response, err := client.Complete(ctx, input, func(event llm.Event) error { return send(llm.Frame{Event: &event}) })
	if err != nil {
		// Upstream errors may contain private prompts or gateway diagnostics.
		// Only stable, credential-free codes cross the daemon protocol.
		code := llm.FailureCode(err)
		reason, limit, usage := llm.FailureDetails(err)
		slog.Warn("native model step failed", "task_id", taskID, "failure_code", code, "termination", reason, "max_output_tokens", limit, "usage", usage, "cancel_reason", watch.Cause())
		_ = send(llm.Frame{Error: code})
		return
	}
	if err := h.authorizeNativeInference(r.WithContext(ctx), taskID, req); err != nil {
		check := nativeAuthorizationCheckFor(err)
		slog.Warn("native model response discarded after authorization check", "task_id", taskID, "failure_code", "model_step_cancelled", "authorization_stage", check.stage, "authorization_result", check.reason)
		_ = send(llm.Frame{Error: "model_step_cancelled"})
		return
	}
	_ = send(llm.Frame{Response: response})
}

const (
	nativeInferenceAuthorizationPollInterval = 2 * time.Second
	nativeInferenceAuthorizationMaxFailures  = 3
)

type nativeAuthorizationCheck struct {
	reason string
	stage  string
}

func nativeAuthorizationCheckFor(err error) nativeAuthorizationCheck {
	if err == nil {
		return nativeAuthorizationCheck{reason: "authorized"}
	}
	var failure *nativeAuthorizationError
	if errors.As(err, &failure) {
		reason := "authorization_check_unavailable"
		if failure.disposition == nativeAuthorizationDenied {
			reason = "authorization_revoked"
		}
		return nativeAuthorizationCheck{reason: reason, stage: failure.stage}
	}
	return nativeAuthorizationCheck{reason: "authorization_check_unavailable", stage: "authorization"}
}

type nativeInferenceWatchEvent struct {
	reason              string
	stage               string
	consecutiveFailures int
}

type nativeInferenceWatchHandle struct {
	done  chan struct{}
	mu    sync.Mutex
	stop  bool
	cause string
}

func (w *nativeInferenceWatchHandle) Stop(cancel context.CancelFunc) {
	w.mu.Lock()
	w.stop = true
	w.mu.Unlock()
	cancel()
	<-w.done
}

func (w *nativeInferenceWatchHandle) Cause() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cause
}

func (w *nativeInferenceWatchHandle) setCause(reason string) {
	w.mu.Lock()
	if w.cause == "" {
		w.cause = reason
	}
	w.mu.Unlock()
}

// Both execution and summary requests stop paying for upstream generation
// when authorization is denied. Transient lookup failures are retried a
// bounded number of times because a failed query is not proof of revocation.
func (h *Handler) watchNativeInference(ctx context.Context, cancel context.CancelFunc, r *http.Request, taskID string, req llm.NativeRequest, purpose string) *nativeInferenceWatchHandle {
	return h.watchNativeModel(ctx, cancel, r, taskID, req, purpose, h.authorizeNativeInference)
}

func (h *Handler) watchNativeCompaction(ctx context.Context, cancel context.CancelFunc, r *http.Request, taskID string, req llm.NativeRequest) *nativeInferenceWatchHandle {
	return h.watchNativeModel(ctx, cancel, r, taskID, req, "summary", func(r *http.Request, taskID string, req llm.NativeRequest) error {
		_, _, err := h.authorizeNativeInferenceLease(r, taskID, req)
		return err
	})
}

func (h *Handler) watchNativeModel(ctx context.Context, cancel context.CancelFunc, r *http.Request, taskID string, req llm.NativeRequest, purpose string, authorize func(*http.Request, string, llm.NativeRequest) error) *nativeInferenceWatchHandle {
	return watchNativeInferenceWithProbe(ctx, cancel, nativeInferenceAuthorizationPollInterval, nativeInferenceAuthorizationMaxFailures,
		func() nativeAuthorizationCheck {
			return nativeAuthorizationCheckFor(authorize(r.WithContext(ctx), taskID, req))
		},
		func(event nativeInferenceWatchEvent) {
			if event.reason == "authorization_restored" {
				slog.Info("native model authorization check recovered", "task_id", taskID, "purpose", purpose, "authorization_stage", event.stage, "consecutive_failures", event.consecutiveFailures)
				return
			}
			level := slog.LevelWarn
			message := "native model authorization check failed"
			if event.reason == "request_context_cancelled" || event.reason == "request_deadline_exceeded" {
				level = slog.LevelInfo
				message = "native model request context ended"
			}
			slog.Log(ctx, level, message, "task_id", taskID, "purpose", purpose, "cancel_reason", event.reason, "authorization_stage", event.stage, "consecutive_failures", event.consecutiveFailures)
		})
}

func watchNativeInferenceWithProbe(ctx context.Context, cancel context.CancelFunc, interval time.Duration, maxFailures int, check func() nativeAuthorizationCheck, observe func(nativeInferenceWatchEvent)) *nativeInferenceWatchHandle {
	watch := &nativeInferenceWatchHandle{done: make(chan struct{})}
	go func() {
		defer close(watch.done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		failures := 0
		lastStage := ""
		for {
			select {
			case <-ctx.Done():
				watch.mu.Lock()
				stopping := watch.stop
				watch.mu.Unlock()
				if !stopping {
					reason := "request_context_cancelled"
					if errors.Is(ctx.Err(), context.DeadlineExceeded) {
						reason = "request_deadline_exceeded"
					}
					watch.setCause(reason)
					observe(nativeInferenceWatchEvent{reason: reason})
				}
				return
			case <-tick.C:
				result := check()
				if result.reason == "authorized" {
					if failures > 0 {
						observe(nativeInferenceWatchEvent{reason: "authorization_restored", stage: lastStage, consecutiveFailures: failures})
					}
					failures = 0
					lastStage = ""
					continue
				}
				if result.reason == "authorization_revoked" {
					watch.setCause(result.reason)
					observe(nativeInferenceWatchEvent{reason: result.reason, stage: result.stage})
					cancel()
					return
				}
				failures++
				lastStage = result.stage
				observe(nativeInferenceWatchEvent{reason: "authorization_check_unavailable", stage: result.stage, consecutiveFailures: failures})
				if failures >= maxFailures {
					watch.setCause("authorization_check_unavailable")
					cancel()
					return
				}
			}
		}
	}()
	return watch
}
