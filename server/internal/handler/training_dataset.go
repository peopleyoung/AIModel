package handler

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingDatasets() *service.TrainingDatasetService {
	return &service.TrainingDatasetService{Processes: h.trainingProcesses(), Transfers: h.AssetTransfers, Executors: h.assetTraining(), Preannotation: h.Preannotation}
}
func (h *Handler) GetTrainingDataset(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	out, err := h.trainingDatasets().Get(r.Context(), ws, id, parseUUID(user))
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) SaveTrainingDataset(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	var in service.TrainingDatasetInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDatasets().Save(r.Context(), ws, id, parseUUID(user), in)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, out)
}
func (h *Handler) RequestTrainingDatasetReview(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	var in service.TrainingProcessReviewInput
	if !decodeCandidate(w, r, &in) {
		return
	}
	out, err := h.trainingDatasets().Request(r.Context(), ws, id, parseUUID(user), in)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, out)
}
func (h *Handler) DecideTrainingDatasetReview(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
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
	out, err := h.trainingDatasets().Decide(r.Context(), ws, id, review, parseUUID(user), in)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) ListTrainingDatasetHistory(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	before := int32(math.MaxInt32)
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 {
			writeError(w, 400, "invalid dataset cursor")
			return
		}
		v, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || v < 1 {
			writeError(w, 400, "invalid dataset cursor")
			return
		}
		before = int32(v)
	}
	out, err := h.trainingDatasets().History(r.Context(), ws, id, parseUUID(user), before)
	if err != nil {
		publicationError(w, err)
		return
	}
	next := int32(0)
	if len(out) > 25 {
		next = out[24].Revision
		out = out[:25]
	}
	writeJSON(w, 200, map[string]any{"items": out, "next_before": next})
}

func (h *Handler) ListTrainingDatasetReviews(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	before := time.Now().Add(time.Hour)
	beforeID := parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff")
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 {
			writeError(w, 400, "invalid review cursor")
			return
		}
		timestamp, raw, found := strings.Cut(values[0], "|")
		if !found {
			writeError(w, 400, "invalid review cursor")
			return
		}
		var err error
		before, err = time.Parse(time.RFC3339Nano, timestamp)
		if err != nil {
			writeError(w, 400, "invalid review cursor")
			return
		}
		beforeID, ok = parseUUIDOrBadRequest(w, raw, "before_id")
		if !ok {
			return
		}
	}
	out, next, err := h.trainingDatasets().ReviewHistory(r.Context(), ws, id, parseUUID(user), before, beforeID)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": out, "next_before": next})
}

func (h *Handler) SyncTrainingPreannotationReview(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	process, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	workflow, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "workflowId"), "workflow_id")
	if !ok {
		return
	}
	out, err := h.trainingDatasets().SyncPreannotationReview(r.Context(), ws, process, parseUUID(user), workflow)
	if errors.Is(err, service.ErrPreannotationUnavailable) {
		writeError(w, 503, err.Error())
	} else if err != nil {
		publicationError(w, err)
	} else {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
	}
}
