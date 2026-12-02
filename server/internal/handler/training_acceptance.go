package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingAcceptanceAccess(w http.ResponseWriter, r *http.Request) (ws, process, run, actor pgtype.UUID, ok bool) {
	ws, process, actor, ok = h.trainingPlanAccess(w, r)
	if ok {
		run, ok = parseUUIDOrBadRequest(w, chi.URLParam(r, "runId"), "run_id")
	}
	return
}

func (h *Handler) GetTrainingRunAcceptance(w http.ResponseWriter, r *http.Request) {
	ws, process, run, actor, ok := h.trainingAcceptanceAccess(w, r)
	if !ok {
		return
	}
	out, err := h.trainingDatasets().TrainingRunAcceptance(r.Context(), ws, process, run, actor)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) CreateTrainingEvaluation(w http.ResponseWriter, r *http.Request) {
	ws, process, run, actor, ok := h.trainingAcceptanceAccess(w, r)
	if !ok {
		return
	}
	var in service.TrainingEvaluationInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDatasets().RecordTrainingEvaluation(r.Context(), ws, process, run, actor, in)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) RequestTrainingAcceptanceReview(w http.ResponseWriter, r *http.Request) {
	ws, process, run, actor, ok := h.trainingAcceptanceAccess(w, r)
	if !ok {
		return
	}
	var in service.TrainingAcceptanceRequest
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDatasets().RequestTrainingAcceptance(r.Context(), ws, process, run, actor, in)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) DecideTrainingAcceptanceReview(w http.ResponseWriter, r *http.Request) {
	ws, process, run, actor, ok := h.trainingAcceptanceAccess(w, r)
	if !ok {
		return
	}
	review, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reviewId"), "review_id")
	if !ok {
		return
	}
	var in service.StageReviewDecision
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDatasets().DecideTrainingAcceptance(r.Context(), ws, process, run, review, actor, in)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
