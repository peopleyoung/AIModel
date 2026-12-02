package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/service"
)

func ontologyBehaviorError(w http.ResponseWriter, err error) {
	if errors.Is(err, service.ErrOntologyBehaviorForbidden) {
		writeError(w, 403, "current task claim required")
		return
	}
	if errors.Is(err, service.ErrAssetConflict) || errors.Is(err, service.ErrAssetInvalid) || errors.Is(err, service.ErrAssetQuota) || errors.Is(err, service.ErrAssetStorageDisabled) {
		assetTransferError(w, err)
		return
	}
	publicationError(w, err)
}

func (h *Handler) ontologyBehaviors() *service.OntologyBehaviorService {
	return &service.OntologyBehaviorService{Queries: h.Queries, TxStarter: h.TxStarter, Preannotation: h.Preannotation, Training: h.assetTraining()}
}
func (h *Handler) ExecuteOntologyBehavior(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	if r.Header.Get("X-Actor-Source") != "task_token" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer mat_") {
		writeError(w, 403, "active task credential required")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "unsupported behavior query")
		return
	}
	var input service.OntologyBehaviorRequest
	if !decodeCandidate(w, r, &input) {
		return
	}
	result, err := h.ontologyBehaviors().Execute(r.Context(), ws, auth.HashToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), input)
	if err != nil {
		ontologyBehaviorError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (h *Handler) GetOntologyBehaviorOperation(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	if r.Header.Get("X-Actor-Source") != "task_token" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer mat_") {
		writeError(w, 403, "active task credential required")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "unsupported operation query")
		return
	}
	result, err := h.ontologyBehaviors().Get(r.Context(), ws, auth.HashToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), chi.URLParam(r, "operationId"))
	if err != nil {
		ontologyBehaviorError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

// RestrictOntologyTask is installed after authentication on all task-token
// business route groups, including plugin actions. The execution endpoint is
// the only business mutation path; it revalidates the live claim transactionally.
func (h *Handler) RestrictOntologyTask(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Actor-Source") != "task_token" {
			next.ServeHTTP(w, r)
			return
		}
		id, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task_id")
		if !ok {
			return
		}
		ws, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Workspace-ID"), "workspace_id")
		if !ok {
			return
		}
		task, err := h.Queries.GetAgentTask(r.Context(), id)
		if err != nil {
			writeError(w, 403, "task unavailable")
			return
		}
		restricted, err := service.OntologyTaskRestricted(r.Context(), h.Queries, ws, task)
		if err != nil {
			writeError(w, 503, "task policy unavailable")
			return
		}
		if !restricted {
			next.ServeHTTP(w, r)
			return
		}
		base := "/api/workspaces/" + ws.String() + "/ontology/"
		allowed := r.Method == "GET" && r.URL.Path == base+"role-consumer" || r.Method == "POST" && r.URL.Path == base+"behavior-operations"
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, base+"behavior-operations/") {
			suffix := strings.TrimPrefix(r.URL.Path, base+"behavior-operations/")
			allowed = suffix != "" && !strings.Contains(suffix, "/")
		}
		if !allowed {
			writeJSON(w, 403, map[string]any{"error": "ontology run requires an explicitly authorized behavior", "blocked_reason": "raw_business_api_disabled"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
