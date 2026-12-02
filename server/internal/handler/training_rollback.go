package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) TrainingDeploymentRollbacks(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	deployment, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	svc := h.trainingDeployments()
	if r.Method == http.MethodPost {
		out, err := svc.ProposeRollback(r.Context(), ws, process, deployment, actor)
		trainingPlanResponse(w, http.StatusCreated, out, err)
		return
	}
	out, err := svc.ListRollbacks(r.Context(), ws, process, deployment, actor)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) TrainingRollbackOperation(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	deployment, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "rollbackId"), "rollback_id")
	if !ok {
		return
	}
	svc := h.trainingDeployments()
	switch chi.URLParam(r, "rollbackAction") {
	case "observation":
		out, err := svc.ObserveRollback(r.Context(), ws, process, deployment, id, actor)
		trainingPlanResponse(w, http.StatusOK, out, err)
	case "confirm", "resume":
		var input service.TrainingRollbackDecision
		if !decodeCandidate(w, r, &input) {
			return
		}
		if chi.URLParam(r, "rollbackAction") == "resume" {
			out, err := svc.ResumeRelease(r.Context(), ws, process, deployment, id, actor, input)
			trainingPlanResponse(w, http.StatusOK, out, err)
			return
		}
		out, err := svc.ConfirmRollback(r.Context(), ws, process, deployment, id, actor, input)
		trainingPlanResponse(w, http.StatusAccepted, out, err)
	default:
		http.NotFound(w, r)
	}
}
