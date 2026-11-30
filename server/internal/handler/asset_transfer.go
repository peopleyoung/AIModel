package handler

import (
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func assetTransferError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrAssetStorageDisabled):
		writeError(w, 503, "asset storage is unavailable")
	case errors.Is(err, service.ErrAssetUploadBusy):
		w.Header().Set("Retry-After", "2")
		writeError(w, 409, "asset transfer is busy; retry after the current operation")
	case errors.Is(err, service.ErrAssetQuota):
		writeError(w, 409, "asset storage or upload limit reached")
	case errors.Is(err, assetstore.ErrInvalid):
		writeError(w, 400, "invalid asset transfer input")
	case errors.Is(err, assetstore.ErrIntegrity):
		writeError(w, 422, "asset bytes do not match the declared size or SHA-256")
	case errors.Is(err, assetstore.ErrNotFound):
		writeError(w, 404, "asset file or upload is unavailable")
	default:
		assetAPIError(w, err)
	}
}
func (h *Handler) assetTransfers(w http.ResponseWriter) *service.AssetTransferService {
	if h.AssetTransfers == nil {
		assetTransferError(w, service.ErrAssetStorageDisabled)
	}
	return h.AssetTransfers
}
func (h *Handler) AssetStorageCapabilities(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.assetAccess(w, r, false, false); !ok {
		return
	}
	if h.AssetTransfers == nil {
		writeJSON(w, 200, map[string]any{"enabled": false})
		return
	}
	p := h.AssetTransfers.Policy
	writeJSON(w, 200, map[string]any{"enabled": true, "max_file_bytes": p.MaxFileBytes, "quota_bytes": p.QuotaBytes, "max_active_uploads": p.MaxActiveUploads, "max_parallel_parts": p.MaxParallelParts, "session_ttl_seconds": int64(p.SessionTTL.Seconds())})
}
func (h *Handler) ReserveAssetUpload(w http.ResponseWriter, r *http.Request) {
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
	var in struct {
		service.AssetUploadInput
		AttachmentPreviewToken string `json:"attachment_preview_token"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 20000)
	if err := service.DecodeAssetInput(r.Body, &in); err != nil {
		assetTransferError(w, err)
		return
	}
	if _, ok := parseUUIDOrBadRequest(w, in.FileID, "file_id"); !ok {
		return
	}
	if _, ok := parseUUIDOrBadRequest(w, in.ClientToken, "client_token"); !ok {
		return
	}
	if in.AttachmentPreviewToken != "" {
		preview, valid := decodeAssetAttachmentPreview(in.AttachmentPreviewToken, time.Now())
		if !valid || preview.Workspace != uuidToString(ws) || preview.Actor != uuidToString(actor) || preview.Asset != uuidToString(a.ID) || preview.Version != uuidToString(version) {
			writeError(w, 403, "invalid or expired import preview")
			return
		}
		source, valid := parseUUIDOrBadRequest(w, preview.Attachment, "attachment_id")
		if !valid {
			return
		}
		fileID, _ := parseUUIDOrBadRequest(w, in.FileID, "file_id")
		file, err := h.Queries.GetAssetFile(r.Context(), db.GetAssetFileParams{WorkspaceID: ws, AssetID: a.ID, VersionID: version, ID: fileID})
		if err != nil {
			assetAPIError(w, err)
			return
		}
		if preview.File.SizeBytes == nil || !file.SizeBytes.Valid || !file.Sha256.Valid || file.SizeBytes.Int64 != *preview.File.SizeBytes || file.Sha256.String != preview.File.SHA256 || file.RelativePath != preview.File.RelativePath || file.Role != preview.File.Role {
			assetTransferError(w, service.ErrAssetConflict)
			return
		}
		in.AttachmentSource = source
	}
	out, err := svc.Reserve(r.Context(), ws, a.ID, version, actor, in.AssetUploadInput)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	writeJSON(w, 201, out)
}
func (h *Handler) uploadAccess(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, pgtype.UUID, bool) {
	// Byte access and transfers are human-only until M3 introduces run-scoped
	// execution grants. Ordinary agent tools retain their metadata-only scope.
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return ws, actor, pgtype.UUID{}, false
	}
	if h.assetTransfers(w) == nil {
		return ws, actor, pgtype.UUID{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "uploadId"), "upload_id")
	return ws, actor, id, ok
}
func (h *Handler) ListAssetUploads(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	asset, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("asset_id"), "asset_id")
	if !ok {
		return
	}
	version, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("version_id"), "version_id")
	if !ok {
		return
	}
	limit, ok := assetPageLimit(w, r)
	if !ok {
		return
	}
	out, err := svc.List(r.Context(), ws, asset, version, actor, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) GetAssetUpload(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	out, err := h.AssetTransfers.State(r.Context(), ws, id, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) InitializeAssetUpload(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	if _, err := h.AssetTransfers.Initialize(r.Context(), ws, id, actor); err != nil {
		assetTransferError(w, err)
		return
	}
	// Include the actual persisted completed-part set on initialization retries.
	out, err := h.AssetTransfers.State(r.Context(), ws, id, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	writeJSON(w, 200, out)
}
func (h *Handler) PutAssetUploadPart(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	number, err := strconv.ParseInt(chi.URLParam(r, "partNumber"), 10, 32)
	if err != nil || number < 1 || number > assetstore.MaxParts || r.ContentLength < 0 || r.ContentLength > assetstore.MaxPartSize {
		writeError(w, 400, "asset part number or content length is invalid")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, assetstore.MaxPartSize+1)
	err = h.AssetTransfers.PutPart(r.Context(), ws, id, actor, int32(number), assetstore.ObjectSpec{Size: r.ContentLength, SHA256: r.Header.Get("X-Asset-Part-SHA256")}, r.Body)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (h *Handler) CompleteAssetUpload(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	out, err := h.AssetTransfers.Complete(r.Context(), ws, id, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	h.publish(protocol.EventAssetChanged, uuidToString(ws), "member", uuidToString(actor), map[string]any{"asset_id": uuidToString(out.AssetID)})
	writeJSON(w, 200, out)
}
func (h *Handler) CancelAssetUpload(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	if err := h.AssetTransfers.Cancel(r.Context(), ws, id, actor); err != nil {
		assetTransferError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// A single range keeps memory and provider requests bounded. Multipart byte
// ranges are intentionally unsupported; suffix/open-ended ranges are resolved
// against the authorized receipt before the private adapter is invoked.
func assetHTTPRange(raw string, size int64) (*assetstore.ByteRange, error) {
	if raw == "" {
		return nil, nil
	}
	if size <= 0 || len(raw) > 128 || !strings.HasPrefix(raw, "bytes=") || strings.Contains(raw, ",") {
		return nil, service.ErrAssetInvalid
	}
	left, right, ok := strings.Cut(strings.TrimPrefix(raw, "bytes="), "-")
	if !ok {
		return nil, service.ErrAssetInvalid
	}
	parse := func(v string) (int64, error) {
		if v == "" {
			return 0, service.ErrAssetInvalid
		}
		for _, c := range v {
			if c < '0' || c > '9' {
				return 0, service.ErrAssetInvalid
			}
		}
		return strconv.ParseInt(v, 10, 64)
	}
	if left == "" {
		suffix, e := parse(right)
		if e != nil || suffix < 1 {
			return nil, service.ErrAssetInvalid
		}
		length := min(size, suffix)
		return &assetstore.ByteRange{Offset: size - length, Length: length}, nil
	}
	start, e := parse(left)
	if e != nil || start >= size {
		return nil, service.ErrAssetInvalid
	}
	end := size - 1
	if right != "" {
		end, e = parse(right)
		if e != nil || end < start {
			return nil, service.ErrAssetInvalid
		}
		end = min(end, size-1)
	}
	return &assetstore.ByteRange{Offset: start, Length: end - start + 1}, nil
}
func (h *Handler) DownloadAssetFile(w http.ResponseWriter, r *http.Request) {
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
	grant, err := svc.AuthorizeFile(r.Context(), ws, a.ID, version, file, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	h.streamAssetFile(w, r, grant)
}

func (h *Handler) streamAssetFile(w http.ResponseWriter, r *http.Request, grant service.ManagedFile) {
	svc := h.AssetTransfers
	etag := `"sha256-` + grant.SHA256 + `"`
	rawRange := r.Header.Get("Range")
	if ir := r.Header.Get("If-Range"); ir != "" && ir != etag {
		rawRange = ""
	}
	span, err := assetHTTPRange(rawRange, grant.Size)
	if err != nil {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(grant.Size, 10))
		writeError(w, 416, "requested asset range is not satisfiable")
		return
	}
	body, err := svc.OpenFile(r.Context(), grant, span)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	defer body.Close()
	status, length := http.StatusOK, grant.Size
	if span != nil {
		status, length = http.StatusPartialContent, span.Length
		w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(span.Offset, 10)+"-"+strconv.FormatInt(span.Offset+span.Length-1, 10)+"/"+strconv.FormatInt(grant.Size, 10))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(grant.File.RelativePath)}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("ETag", etag)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if _, err = io.CopyN(w, body, length); err != nil {
		slog.Warn("asset download interrupted", "asset_id", uuidToString(grant.File.AssetID), "file_id", uuidToString(grant.File.ID))
	}
}
