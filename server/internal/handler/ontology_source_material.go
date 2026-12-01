package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const ontologySourceMaterialPageLimit = 50

func (h *Handler) ontologySourceMaterials() *service.OntologySourceMaterialService {
	return &service.OntologySourceMaterialService{Queries: h.Queries, TxStarter: h.TxStarter}
}

func (h *Handler) ontologySourceMaterialAccess(w http.ResponseWriter, r *http.Request, write bool) (pgtype.UUID, string, db.Member, bool) {
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return workspaceID, "", db.Member{}, false
	}
	if r.Header.Get("X-Actor-Source") == "task_token" && r.Header.Get("X-Workspace-ID") != uuidToString(workspaceID) {
		writeError(w, http.StatusForbidden, "task is bound to another workspace")
		return workspaceID, "", db.Member{}, false
	}
	userID := requestUserID(r)
	member, err := h.getWorkspaceMember(r.Context(), userID, uuidToString(workspaceID))
	if err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return workspaceID, "", db.Member{}, false
	}
	if write {
		actorType, _ := h.resolveActor(r, userID, uuidToString(workspaceID))
		if actorType != "member" || isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, "ontology materials require a human member")
			return workspaceID, "", db.Member{}, false
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	return workspaceID, userID, member, true
}

func ontologyMaterialScopeAllowed(r *http.Request, member db.Member, actorType, scope string) bool {
	if scope == "workspace" {
		return true
	}
	return scope == "maintainers" && actorType == "member" && !isMachineCredentialActor(r) && roleAllowed(member.Role, "owner", "admin")
}

func ontologyMaterialScopeWritable(member db.Member, scope string) bool {
	return strings.TrimSpace(scope) != "maintainers" || roleAllowed(member.Role, "owner", "admin")
}

func (h *Handler) ListOntologySourceMaterials(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, member, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	for key, values := range r.URL.Query() {
		if (key != "cursor" && key != "limit") || len(values) != 1 {
			writeError(w, http.StatusBadRequest, "unsupported or repeated source-material query")
			return
		}
	}
	limit := ontologySourceMaterialPageLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	actorType, _ := h.resolveActor(r, userID, uuidToString(workspaceID))
	includeMaintainers := actorType == "member" && !isMachineCredentialActor(r) && roleAllowed(member.Role, "owner", "admin")
	page, err := h.ontologySourceMaterials().List(r.Context(), workspaceID, includeMaintainers, r.URL.Query().Get("cursor"), int32(limit))
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) CreateOntologySourceMaterial(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, member, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	var input service.OntologySourceMaterialInput
	r.Body = http.MaxBytesReader(w, r.Body, 6*service.OntologyMaterialMaxContentBytes+(64<<10))
	if err := service.DecodeOntologySourceMaterialInput(r.Body, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid source material")
		return
	}
	if !ontologyMaterialScopeWritable(member, input.AccessScope) {
		writeError(w, http.StatusForbidden, "maintainer-only materials require workspace admin access")
		return
	}
	material, revision, err := h.ontologySourceMaterials().Create(r.Context(), workspaceID, parseUUID(userID), input)
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"material": material, "revision": revision})
}

func (h *Handler) GetOntologySourceMaterial(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, member, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	materialID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "materialId"), "material_id")
	if !ok {
		return
	}
	material, err := h.ontologySourceMaterials().Get(r.Context(), workspaceID, materialID)
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	actorType, _ := h.resolveActor(r, userID, uuidToString(workspaceID))
	if !ontologyMaterialScopeAllowed(r, member, actorType, material.AccessScope) {
		writeError(w, http.StatusNotFound, "source material not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"material": material})
}

func (h *Handler) AddOntologySourceMaterialRevision(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, member, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	materialID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "materialId"), "material_id")
	if !ok {
		return
	}
	var input service.OntologySourceMaterialInput
	r.Body = http.MaxBytesReader(w, r.Body, 6*service.OntologyMaterialMaxContentBytes+(64<<10))
	if err := service.DecodeOntologySourceMaterialInput(r.Body, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid source material")
		return
	}
	current, err := h.ontologySourceMaterials().Get(r.Context(), workspaceID, materialID)
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	if !ontologyMaterialScopeAllowed(r, member, "member", current.AccessScope) {
		writeError(w, http.StatusNotFound, "source material not found")
		return
	}
	if !ontologyMaterialScopeWritable(member, input.AccessScope) {
		writeError(w, http.StatusForbidden, "maintainer-only materials require workspace admin access")
		return
	}
	material, revision, err := h.ontologySourceMaterials().AddRevision(r.Context(), workspaceID, materialID, parseUUID(userID), input)
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"material": material, "revision": revision})
}

func (h *Handler) GetOntologySourceMaterialRevision(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, member, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	materialID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "materialId"), "material_id")
	if !ok {
		return
	}
	parsedRevision, err := strconv.Atoi(chi.URLParam(r, "revision"))
	if err != nil || parsedRevision < 1 || parsedRevision > int(^uint32(0)>>1) {
		writeError(w, http.StatusBadRequest, "invalid revision")
		return
	}
	revision, err := h.ontologySourceMaterials().GetRevision(r.Context(), workspaceID, materialID, int32(parsedRevision))
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	actorType, _ := h.resolveActor(r, userID, uuidToString(workspaceID))
	current, err := h.ontologySourceMaterials().Get(r.Context(), workspaceID, materialID)
	if err != nil {
		h.writeOntologySourceMaterialError(w, err)
		return
	}
	if !ontologyMaterialScopeAllowed(r, member, actorType, current.AccessScope) || !ontologyMaterialScopeAllowed(r, member, actorType, revision.AccessScope) {
		writeError(w, http.StatusNotFound, "source material revision not found")
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

func (h *Handler) writeOntologySourceMaterialError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrOntologySourceMaterialInvalid):
		writeError(w, http.StatusBadRequest, "invalid source material")
	case errors.Is(err, service.ErrOntologySourceMaterialConflict):
		writeError(w, http.StatusConflict, "source material changed; reload the latest revision")
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "source material not found")
	default:
		writeError(w, http.StatusInternalServerError, "source material operation failed")
	}
}
