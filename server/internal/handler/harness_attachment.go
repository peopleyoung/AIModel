package handler

import (
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/pkg/harness"
	"net/http"
)

// HarnessReadAttachment returns authorized original bytes. Media interpretation
// and durable image admission belong to the official Harness adapter.
func (h *Handler) HarnessReadAttachment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim harness.Claim `json:"claim"`
		ID    string        `json:"id"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), req.Claim)
	if err != nil {
		writeError(w, 403, "run attachment authorization failed")
		return
	}
	attachment, data, err := h.nativeAttachment(r, task, req.ID)
	if err != nil {
		if errors.Is(err, ErrAttachmentTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "attachment exceeds inline read limit; use multica_inspect_zip_attachment for ZIP archives")
			return
		}
		writeError(w, 403, "run attachment unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"id": req.ID, "filename": attachment.Filename, "content_type": attachment.ContentType, "data": data})
}
