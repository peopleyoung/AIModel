package handler

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) RunTrainingMonitoring(ctx context.Context) {
	h.trainingDeployments().RunMonitoring(ctx)
}

func (h *Handler) TrainingDeploymentMonitoring(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	svc := h.trainingDeployments()
	if r.Method == http.MethodPost {
		out, err := svc.PollMonitoring(r.Context(), ws, process, id, actor)
		trainingPlanResponse(w, http.StatusOK, out, err)
		return
	}
	var input *service.TrainingMonitorInput
	if r.Method == http.MethodPut {
		input = new(service.TrainingMonitorInput)
		if !decodeCandidate(w, r, input) {
			return
		}
	}
	out, err := svc.Monitoring(r.Context(), ws, process, id, actor, input)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
