package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) TrainingDeploymentFeedback(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	deployment, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	var feedback pgtype.UUID
	if value := chi.URLParam(r, "feedbackId"); value != "" {
		feedback, ok = parseUUIDOrBadRequest(w, value, "feedback_id")
		if !ok {
			return
		}
	}
	svc := h.trainingDeployments()
	if r.Method == http.MethodGet {
		out, err := svc.ListFeedback(r.Context(), ws, process, deployment, feedback, actor)
		trainingPlanResponse(w, http.StatusOK, out, err)
		return
	}
	var input service.TrainingFeedbackInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := svc.WriteFeedback(r.Context(), ws, process, deployment, feedback, actor, input)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) ProposeTrainingFeedbackIteration(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	deployment, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "deploymentId"), "deployment_id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "feedbackId"), "feedback_id")
	if !ok {
		return
	}
	var input service.TrainingFeedbackIterationInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().ProposeFeedbackIteration(r.Context(), ws, process, deployment, id, actor, input)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}
