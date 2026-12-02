package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingReleases() *service.TrainingReleaseService {
	return &service.TrainingReleaseService{Datasets: h.trainingDatasets(), Targets: h.TrainingReleaseTargets}
}

func (h *Handler) GetTrainingRelease(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	out, err := h.trainingReleases().Get(r.Context(), ws, process, actor)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) SaveTrainingRelease(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var in service.TrainingReleaseInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingReleases().Save(r.Context(), ws, process, actor, in)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) RequestTrainingReleaseReview(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var in service.TrainingProcessReviewInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingReleases().Request(r.Context(), ws, process, actor, in)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) DecideTrainingReleaseReview(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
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
	out, err := h.trainingReleases().Decide(r.Context(), ws, process, review, actor, in)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
