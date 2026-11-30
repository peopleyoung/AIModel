package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/auth"
)

const assetDownloadTTL = 5 * time.Minute

// A separate purpose-bound signature allows native Web/Electron downloads
// without placing an account bearer token in a URL or buffering bytes in JS.
// Membership and the active receipt are checked again on every redemption.
func assetDownloadSignature(ws, asset, version, file, actor string, expiry int64) string {
	key := sha256.Sum256(append([]byte("multica:asset-file-download:v1\x00"), auth.JWTSecret()...))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(strings.Join([]string{"v1", ws, asset, version, file, actor, strconv.FormatInt(expiry, 10)}, "|")))
	return hex.EncodeToString(mac.Sum(nil))
}
func verifyAssetDownload(ws, asset, version, file, actor, rawExp, rawSig string, now time.Time) bool {
	exp, err := strconv.ParseInt(rawExp, 10, 64)
	if err != nil || exp <= now.Unix() || exp > now.Add(assetDownloadTTL).Unix() || len(rawSig) != 64 {
		return false
	}
	got, err := hex.DecodeString(rawSig)
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(assetDownloadSignature(ws, asset, version, file, actor, exp))
	return hmac.Equal(got, want)
}
func (h *Handler) MintAssetDownload(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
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
	file, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "fileId"), "file_id")
	if !ok {
		return
	}
	if _, err := svc.AuthorizeFile(r.Context(), ws, a.ID, version, file, actor); err != nil {
		assetTransferError(w, err)
		return
	}
	expires := time.Now().Add(assetDownloadTTL).Truncate(time.Second)
	wsID, aID, vID, fID, uID := uuidToString(ws), uuidToString(a.ID), uuidToString(version), uuidToString(file), uuidToString(actor)
	query := url.Values{"actor": {uID}, "exp": {strconv.FormatInt(expires.Unix(), 10)}, "sig": {assetDownloadSignature(wsID, aID, vID, fID, uID, expires.Unix())}}
	path := "/api/workspaces/" + wsID + "/assets/" + aID + "/versions/" + vID + "/files/" + fID + "/signed-content?" + query.Encode()
	writeJSON(w, 200, map[string]any{"download_path": path, "expires_at": expires})
}
func (h *Handler) DownloadAssetFileWithCapability(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	query := r.URL.Query()
	for name, values := range query {
		if (name != "actor" && name != "exp" && name != "sig") || len(values) != 1 {
			writeError(w, 403, "invalid asset download grant")
			return
		}
	}
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	asset, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	file, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "fileId"), "file_id")
	if !ok {
		return
	}
	actor, ok := parseUUIDOrBadRequest(w, query.Get("actor"), "actor_id")
	if !ok {
		return
	}
	if !verifyAssetDownload(uuidToString(ws), uuidToString(asset), uuidToString(version), uuidToString(file), uuidToString(actor), query.Get("exp"), query.Get("sig"), time.Now()) {
		writeError(w, 403, "invalid or expired asset download grant")
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	grant, err := svc.AuthorizeFile(r.Context(), ws, asset, version, file, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	h.streamAssetFile(w, r, grant)
}
