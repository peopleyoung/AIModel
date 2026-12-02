package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) ProposeTrainingIteration(w http.ResponseWriter, r *http.Request) {
	ws, process, run, actor, ok := h.trainingAcceptanceAccess(w, r)
	if !ok {
		return
	}
	review, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reviewId"), "review_id")
	if !ok {
		return
	}
	var input service.TrainingIterationInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().ProposeTrainingIteration(r.Context(), ws, process, run, review, actor, input)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) ConfirmTrainingIteration(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "iterationId"), "iteration_id")
	if !ok {
		return
	}
	var input service.TrainingIterationConfirmation
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().ConfirmTrainingIteration(r.Context(), ws, process, id, actor, input)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) ListTrainingIterations(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	before := parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff")
	if raw := r.URL.Query().Get("before"); raw != "" {
		before, ok = parseUUIDOrBadRequest(w, raw, "before")
		if !ok {
			return
		}
	}
	out, err := h.trainingDatasets().TrainingIterationHistory(r.Context(), ws, process, actor, before)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
