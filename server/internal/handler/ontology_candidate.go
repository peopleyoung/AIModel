package handler

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) ontologyCandidates() *service.OntologyCandidateService {
	return &service.OntologyCandidateService{Queries: h.Queries, TxStarter: h.TxStarter}
}

func (h *Handler) candidateActor(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, pgtype.UUID, bool) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return ws, pgtype.UUID{}, pgtype.UUID{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "extractionId"), "extraction_id")
	return ws, id, parseUUID(user), ok
}

func decodeCandidate(w http.ResponseWriter, r *http.Request, input any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(input) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid candidate request")
		return false
	}
	return true
}

func (h *Handler) GetOntologyCandidate(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	var revision int64
	if raw := chi.URLParam(r, "revision"); raw != "" {
		var err error
		revision, err = strconv.ParseInt(raw, 10, 32)
		if err != nil || revision < 1 {
			writeError(w, 400, "invalid candidate revision")
			return
		}
	}
	item, err := h.ontologyCandidates().Get(r.Context(), ws, id, actor, int32(revision))
	if err != nil {
		extractionError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"candidate": item})
}

func (h *Handler) CreateOntologyCandidate(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	var input struct{}
	if !decodeCandidate(w, r, &input) {
		return
	}
	item, err := h.ontologyCandidates().Create(r.Context(), ws, id, actor)
	if err != nil {
		extractionError(w, err)
		return
	}
	writeJSON(w, 201, item)
}

func (h *Handler) ReviseOntologyCandidate(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	var input service.OntologyCandidateRevisionInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	item, err := h.ontologyCandidates().Revise(r.Context(), ws, id, actor, input)
	if err != nil {
		extractionError(w, err)
		return
	}
	writeJSON(w, 201, item)
}

func (h *Handler) ListOntologyCandidateRevisions(w http.ResponseWriter, r *http.Request) {
	ws, id, actor, ok := h.candidateActor(w, r)
	if !ok {
		return
	}
	before, limit := int64(math.MaxInt32), int64(25)
	for key, values := range r.URL.Query() {
		if len(values) != 1 || key != "before" && key != "limit" {
			writeError(w, 400, "invalid candidate history query")
			return
		}
		value, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || value < 1 || key == "limit" && value > 100 {
			writeError(w, 400, "invalid candidate history query")
			return
		}
		if key == "before" {
			before = value
		} else {
			limit = value
		}
	}
	page, err := h.ontologyCandidates().History(r.Context(), ws, id, actor, int32(before), int32(limit))
	if err != nil {
		extractionError(w, err)
		return
	}
	writeJSON(w, 200, page)
}
