package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) assetTraining() *service.AssetTrainingService {
	if h.AssetTraining != nil {
		return h.AssetTraining
	}
	return &service.AssetTrainingService{Queries: h.Queries, TxStarter: h.TxStarter, Transfers: h.AssetTransfers}
}
func (h *Handler) AssetTrainingCapabilities(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.assetAccess(w, r, false, false); !ok {
		return
	}
	s := h.assetTraining()
	items := s.Capabilities()
	writeJSON(w, 200, map[string]any{"enabled": len(items) > 0 && s.Transfers != nil && s.Root != "", "runners": items})
}
func (h *Handler) SubmitAssetTraining(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	var in struct {
		ClientToken string               `json:"client_token"`
		Spec        service.TrainingSpec `json:"spec"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 96<<10)
	if service.DecodeAssetInput(r.Body, &in) != nil {
		assetAPIError(w, service.ErrAssetInvalid)
		return
	}
	if _, ok = parseUUIDOrBadRequest(w, in.ClientToken, "client_token"); !ok {
		return
	}
	out, err := h.assetTraining().Submit(r.Context(), ws, actor, in.ClientToken, in.Spec)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	writeJSON(w, 201, out)
	if len(out.Inputs) > 0 {
		h.publish(protocol.EventAssetChanged, ws.String(), "member", actor.String(), map[string]any{"asset_id": out.Inputs[0].AssetID, "version_id": out.Inputs[0].VersionID, "training_run_id": out.ID})
	}
}
func (h *Handler) ListAssetTraining(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	limit, ok := assetPageLimit(w, r)
	if !ok {
		return
	}
	var version pgtype.UUID
	if raw := r.URL.Query().Get("version_id"); raw != "" {
		version, ok = parseUUIDOrBadRequest(w, raw, "version_id")
		if !ok {
			return
		}
	}
	out, err := h.assetTraining().List(r.Context(), ws, version, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		assetAPIError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) ListProcessTrainingRuns(w http.ResponseWriter, r *http.Request) {
	ws, process, _, ok := h.trainingPlanAccess(w, r)
	if !ok {
		return
	}
	limit, ok := assetPageLimit(w, r)
	if !ok {
		return
	}
	page, err := h.assetTraining().ListProcessRuns(r.Context(), ws, process, r.URL.Query().Get("cursor"), limit)
	if errors.Is(err, service.ErrAssetInvalid) {
		assetAPIError(w, err)
		return
	}
	trainingPlanResponse(w, 200, struct {
		WorkspaceID pgtype.UUID `json:"workspace_id"`
		ProcessID   pgtype.UUID `json:"process_id"`
		service.AssetPage[service.TrainingRun]
	}{ws, process, page}, err)
}
func (h *Handler) GetAssetTraining(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "runId"), "run_id")
	if !ok {
		return
	}
	row, err := h.Queries.GetAssetTrainingRun(r.Context(), db.GetAssetTrainingRunParams{WorkspaceID: ws, ID: id})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	writeJSON(w, 200, service.TrainingRunDTO(row))
}
func (h *Handler) CancelAssetTraining(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "runId"), "run_id")
	if !ok {
		return
	}
	if err := h.assetTraining().Cancel(r.Context(), ws, id, actor); err != nil {
		assetAPIError(w, err)
		return
	}
	w.WriteHeader(204)
	if row, err := h.Queries.GetAssetTrainingRun(r.Context(), db.GetAssetTrainingRunParams{WorkspaceID: ws, ID: id}); err == nil {
		var inputs []service.TrainingInput
		if json.Unmarshal(row.Inputs, &inputs) == nil && len(inputs) > 0 {
			h.publish(protocol.EventAssetChanged, ws.String(), "member", actor.String(), map[string]any{"asset_id": inputs[0].AssetID, "version_id": inputs[0].VersionID, "training_run_id": id})
		}
	}
}

func (h *Handler) ReconcileProcessTrainingRun(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "runId"), "run_id")
	if !ok {
		return
	}
	if err := h.assetTraining().ReconcileProcessRunSoon(r.Context(), ws, id, actor); err != nil {
		assetAPIError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (h *Handler) AssetTrainingApproval(w http.ResponseWriter, r *http.Request) {
	write := r.Method == "POST"
	ws, actor, ok := h.assetAccess(w, r, write, write)
	if !ok {
		return
	}
	a, ok := h.assetTarget(w, r, ws)
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	v, err := h.Queries.GetAssetVersion(r.Context(), db.GetAssetVersionParams{WorkspaceID: ws, AssetID: a.ID, ID: version})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if write {
		var in struct {
			ManifestDigest string `json:"manifest_digest"`
			Rationale      string `json:"rationale"`
			Approve        bool   `json:"approve"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if service.DecodeAssetInput(r.Body, &in) != nil {
			assetAPIError(w, service.ErrAssetInvalid)
			return
		}
		out, err := h.assetTraining().Authorize(r.Context(), ws, a.ID, version, actor, in.ManifestDigest, in.Rationale, in.Approve)
		if err != nil {
			assetTransferError(w, err)
			return
		}
		h.publish(protocol.EventAssetChanged, ws.String(), "member", actor.String(), map[string]any{"asset_id": a.ID, "version_id": version})
		writeJSON(w, 200, map[string]any{"approval": out})
		return
	}
	row, err := h.Queries.GetAssetTrainingApproval(r.Context(), db.GetAssetTrainingApprovalParams{WorkspaceID: ws, VersionID: version, ManifestDigest: v.ManifestDigest.String})
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, map[string]any{"approval": nil})
		return
	}
	if err != nil {
		assetAPIError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"approval": row})
}
func (h *Handler) ListAssetEvaluations(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	a, ok := h.assetTarget(w, r, ws)
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	if _, err := h.Queries.GetAssetVersion(r.Context(), db.GetAssetVersionParams{WorkspaceID: ws, AssetID: a.ID, ID: version}); err != nil {
		assetAPIError(w, err)
		return
	}
	items, err := h.Queries.ListAssetEvaluations(r.Context(), db.ListAssetEvaluationsParams{WorkspaceID: ws, ModelVersionID: version})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
