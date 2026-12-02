package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingPlanAccess(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, pgtype.UUID, bool) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return ws, pgtype.UUID{}, pgtype.UUID{}, false
	}
	process, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	return ws, process, parseUUID(user), ok
}

func trainingPlanResponse(w http.ResponseWriter, code int, out any, err error) {
	if err != nil {
		publicationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, out)
}

func (h *Handler) GetTrainingPlan(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	out, err := h.trainingDatasets().TrainingPlan(r.Context(), ws, process, actor)
	trainingPlanResponse(w, 200, out, err)
}

func (h *Handler) SaveTrainingPlan(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var input service.TrainingPlanInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().SaveTrainingPlan(r.Context(), ws, process, actor, input)
	trainingPlanResponse(w, 201, out, err)
}

func (h *Handler) RequestTrainingPlanReview(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var input service.TrainingProcessReviewInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().RequestTrainingPlanReview(r.Context(), ws, process, actor, input)
	trainingPlanResponse(w, 201, out, err)
}

func (h *Handler) DecideTrainingPlanReview(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	review, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reviewId"), "review_id")
	if !ok {
		return
	}
	var input service.StageReviewDecision
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().DecideTrainingPlanReview(r.Context(), ws, process, review, actor, input)
	trainingPlanResponse(w, 200, out, err)
}
