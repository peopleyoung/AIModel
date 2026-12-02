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

func (h *Handler) stageReviews() *service.StageReviewService {
	return &service.StageReviewService{Queries: h.Queries, TxStarter: h.TxStarter}
}
func (h *Handler) publications() *service.OntologyPublicationService {
	return &service.OntologyPublicationService{Queries: h.Queries, TxStarter: h.TxStarter}
}
func publicationError(w http.ResponseWriter, err error) {
	if errors.Is(err, service.ErrStageReviewForbidden) {
		writeError(w, 403, "an assigned human reviewer is required")
		return
	}
	extractionError(w, err)
}
func (h *Handler) GetStageReviewPolicies(w http.ResponseWriter, r *http.Request) {
	ws, _, member, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	items, err := h.stageReviews().Policies(r.Context(), ws)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "can_manage": roleAllowed(member.Role, "owner", "admin")})
}
func (h *Handler) SetStageReviewPolicy(w http.ResponseWriter, r *http.Request) {
	ws, actor, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	var input service.StageReviewPolicyInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	item, err := h.stageReviews().SetPolicy(r.Context(), ws, parseUUID(actor), chi.URLParam(r, "checkpoint"), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, item)
}
func (h *Handler) RequestOntologyPublication(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	var input service.OntologyPublicationRequest
	if !decodeCandidate(w, r, &input) {
		return
	}
	item, err := h.publications().Request(r.Context(), ws, id, actor, input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, item)
}
func (h *Handler) DecideOntologyPublication(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	reviewID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reviewId"), "review_id")
	if !ok {
		return
	}
	var input service.StageReviewDecision
	if !decodeCandidate(w, r, &input) {
		return
	}
	item, err := h.publications().Decide(r.Context(), ws, id, reviewID, actor, input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, item)
}
func (h *Handler) ListOntologyPublicationReviews(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	before := time.Now().Add(time.Hour)
	beforeID := parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff")
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 {
			writeError(w, 400, "invalid review history query")
			return
		}
		timestamp, rawID, hasID := strings.Cut(values[0], "|")
		if !hasID {
			writeError(w, 400, "invalid review cursor")
			return
		}
		var valid bool
		beforeID, valid = parseUUIDOrBadRequest(w, rawID, "before_id")
		if !valid {
			return
		}
		parsed, err := time.Parse(time.RFC3339Nano, timestamp)
		if err != nil {
			writeError(w, 400, "invalid review cursor")
			return
		}
		before = parsed
	}
	items, err := h.publications().Reviews(r.Context(), ws, id, actor, before, beforeID)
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
func (h *Handler) ListOntologyPublications(w http.ResponseWriter, r *http.Request) {
	h.ontologyPublicationRead(w, r, false)
}
func (h *Handler) GetOntologyPublication(w http.ResponseWriter, r *http.Request) {
	h.ontologyPublicationRead(w, r, true)
}
func (h *Handler) ontologyPublicationRead(w http.ResponseWriter, r *http.Request, detail bool) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "extractionId"), "extraction_id")
	if !ok {
		return
	}
	before, version := int32(math.MaxInt32), int32(0)
	if detail {
		value, err := strconv.ParseInt(chi.URLParam(r, "version"), 10, 32)
		if err != nil || value < 1 {
			writeError(w, 400, "invalid publication version")
			return
		}
		version = int32(value)
	}
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 || detail {
			writeError(w, 400, "invalid version history query")
			return
		}
		value, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || value < 1 {
			writeError(w, 400, "invalid version cursor")
			return
		}
		before = int32(value)
	}
	items, err := h.publications().Publications(r.Context(), ws, id, parseUUID(user), before, version)
	if err != nil {
		publicationError(w, err)
		return
	}
	if detail {
		writeJSON(w, 200, items[0])
		return
	}
	next := int32(0)
	if len(items) > 25 {
		next = items[24].Version
		items = items[:25]
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_before": next})
}

func (h *Handler) ListOntologyPublicationLibrary(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	before := parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff")
	for key, values := range r.URL.Query() {
		if key != "before" || len(values) != 1 {
			writeError(w, 400, "invalid library cursor")
			return
		}
		var valid bool
		before, valid = parseUUIDOrBadRequest(w, values[0], "before")
		if !valid {
			return
		}
	}
	items, err := h.publications().Library(r.Context(), ws, parseUUID(user), before)
	if err != nil {
		publicationError(w, err)
		return
	}
	next := ""
	if len(items) > 25 {
		next = items[24].ExtractionID
		items = items[:25]
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_before": next})
}
