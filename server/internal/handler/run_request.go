package handler

import (
	"context"
	"encoding/json"
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"io"
	"net/http"
)

func (h *Handler) nativeInputTaskID(ctx context.Context, task db.AgentTaskQueue) (string, error) {
	for range 32 {
		if !task.RetryOfTaskID.Valid {
			return uuidToString(task.ID), nil
		}
		previous, err := h.Queries.GetAgentTask(ctx, task.RetryOfTaskID)
		if err != nil || !rerunSourceMatchesTaskScope(task, previous) {
			return "", errors.New("native retry source is unavailable or outside the run scope")
		}
		task = previous
	}
	return "", errors.New("native retry lineage exceeds the supported limit")
}

func decodeNativeSessionRequest(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		writeError(w, http.StatusBadRequest, "invalid run request")
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "expected one request object")
		return false
	}
	return true
}
