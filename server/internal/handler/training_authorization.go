package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) GetTrainingInputAuthorization(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	out, err := h.trainingDatasets().TrainingAuthorization(r.Context(), ws, id, parseUUID(user))
	if err != nil {
		publicationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}

func (h *Handler) SetTrainingInputAuthorization(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "processId"), "process_id")
	if !ok {
		return
	}
	var input service.TrainingAuthorizationInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingDatasets().SetTrainingAuthorization(r.Context(), ws, id, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}
