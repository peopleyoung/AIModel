package handler

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) trainingProcesses() *service.TrainingProcessService {
	return &service.TrainingProcessService{Queries: h.Queries, TxStarter: h.TxStarter}
}
func (h *Handler) CreateTrainingProcess(w http.ResponseWriter, r *http.Request) {
	h.saveTrainingProcess(w, r, false)
}
func (h *Handler) ReviseTrainingProcess(w http.ResponseWriter, r *http.Request) {
	h.saveTrainingProcess(w, r, true)
}
func (h *Handler) saveTrainingProcess(w http.ResponseWriter, r *http.Request, revision bool) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id := pgtype.UUID{}
	if revision {
		id, ok = parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
		if !ok {
			return
		}
	}
	var input service.TrainingProcessInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	result, err := h.trainingProcesses().Save(r.Context(), ws, id, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (h *Handler) GetTrainingProcess(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	result, err := h.trainingProcesses().Get(r.Context(), ws, id, parseUUID(user))
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (h *Handler) ListTrainingProcesses(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	before := parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff")
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 {
			writeError(w, 400, "invalid process cursor")
			return
		}
		before, ok = parseUUIDOrBadRequest(w, values[0], "before")
		if !ok {
			return
		}
	}
	items, err := h.trainingProcesses().List(r.Context(), ws, parseUUID(user), before)
	if err != nil {
		publicationError(w, err)
		return
	}
	next := ""
	if len(items) > 25 {
		next = items[24].ID
		items = items[:25]
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_before": next})
}
func (h *Handler) RequestTrainingProcessReview(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	var input service.TrainingProcessReviewInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	result, err := h.trainingProcesses().Request(r.Context(), ws, id, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (h *Handler) DecideTrainingProcessReview(w http.ResponseWriter, r *http.Request) {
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
	var input service.StageReviewDecision
	if !decodeCandidate(w, r, &input) {
		return
	}
	result, err := h.trainingProcesses().Decide(r.Context(), ws, id, review, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (h *Handler) LinkTrainingProcessTask(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	var input service.TrainingProcessLinkInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	result, err := h.trainingProcesses().LinkTask(r.Context(), ws, id, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (h *Handler) ListTrainingProcessHistory(w http.ResponseWriter, r *http.Request) {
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
			writeError(w, 400, "invalid revision cursor")
			return
		}
		v, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || v < 1 {
			writeError(w, 400, "invalid revision cursor")
			return
		}
		before = int32(v)
	}
	items, err := h.trainingProcesses().History(r.Context(), ws, id, parseUUID(user), before)
	if err != nil {
		publicationError(w, err)
		return
	}
	next := int32(0)
	if len(items) > 25 {
		next = items[24].Revision
		items = items[:25]
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_before": next})
}

func (h *Handler) ListTrainingProcessReviews(w http.ResponseWriter, r *http.Request) {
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
	items, err := h.trainingProcesses().ReviewHistory(r.Context(), ws, id, parseUUID(user), before, beforeID)
	if err != nil {
		publicationError(w, err)
		return
	}
	next := ""
	if len(items) > 25 {
		next = items[24].Events[0].CreatedAt + "|" + items[24].ID
		items = items[:25]
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_before": next})
}
