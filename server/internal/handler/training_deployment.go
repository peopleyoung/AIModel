package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingDeployments() *service.TrainingDeploymentService {
	return &service.TrainingDeploymentService{Releases: h.trainingReleases(), Connector: h.TrainingDeploymentConnector}
}

func (h *Handler) ListTrainingDeployments(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	out, err := h.trainingDeployments().List(r.Context(), ws, process, actor)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) SubmitTrainingDeployment(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var in service.TrainingDeploymentInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDeployments().Submit(r.Context(), ws, process, actor, in)
	trainingPlanResponse(w, http.StatusAccepted, out, err)
}

func (h *Handler) ObserveTrainingDeployment(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	out, err := h.trainingDeployments().Observe(r.Context(), ws, process, id, actor)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) AdvanceTrainingDeployment(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	var in service.TrainingDeploymentInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDeployments().Advance(r.Context(), ws, process, id, actor, in)
	trainingPlanResponse(w, http.StatusAccepted, out, err)
}

func (h *Handler) PauseTrainingRelease(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	var in service.TrainingReleasePauseInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDeployments().Pause(r.Context(), ws, process, id, actor, in)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}
