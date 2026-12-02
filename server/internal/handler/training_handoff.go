package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) CreateTrainingHandoff(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var input service.TrainingHandoffInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingProcesses().CreateHandoff(r.Context(), ws, process, actor, input)
	trainingPlanResponse(w, http.StatusCreated, out, err)
}

func (h *Handler) ListTrainingHandoffs(w http.ResponseWriter, r *http.Request) {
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
	items, err := h.trainingProcesses().ListHandoffs(r.Context(), ws, process, actor, before)
	next := ""
	if len(items) > 25 {
		items = items[:25]
		next = items[len(items)-1].ID
	}
	trainingPlanResponse(w, http.StatusOK, map[string]any{
		"workspace_id": ws.String(), "process_id": process.String(), "items": items, "next_before": next,
	}, err)
}

func (h *Handler) DecideTrainingHandoff(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "handoffId"), "handoff_id")
	if !ok {
		return
	}
	var input service.TrainingHandoffDecision
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingProcesses().DecideHandoff(r.Context(), ws, process, id, actor, input)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
