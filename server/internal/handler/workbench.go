package handler

import (
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) WorkbenchSummary(w http.ResponseWriter, r *http.Request) {
	member, ok := ctxMember(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "workspace membership required")
		return
	}
	summary, err := h.Queries.WorkbenchSummary(r.Context(), db.WorkbenchSummaryParams{WorkspaceID: member.WorkspaceID, UserID: member.UserID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workbench summary")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, summary)
}
