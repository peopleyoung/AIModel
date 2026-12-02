package handler

import (
	"net/http"

	"github.com/multica-ai/multica/server/internal/service"
)

func (h *Handler) PreviewTrainingMigration(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var input service.TrainingMigrationRequest
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingProcesses().PreviewMigration(r.Context(), ws, process, actor, input)
	trainingPlanResponse(w, http.StatusOK, out, err)
}

func (h *Handler) ConfirmTrainingMigration(w http.ResponseWriter, r *http.Request) {
	ws, process, actor, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	var input service.TrainingMigrationConfirmation
	if !decodeCandidate(w, r, &input) {
		return
	}
	out, err := h.trainingProcesses().ConfirmMigration(r.Context(), ws, process, actor, input)
	trainingPlanResponse(w, http.StatusOK, out, err)
}
