package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const assetAttachmentPreviewTTL = 15 * time.Minute
const assetAttachmentImportMaxBytes = int64(100 << 20)

type assetAttachmentPreview struct {
	Workspace   string                 `json:"workspace"`
	Asset       string                 `json:"asset"`
	Version     string                 `json:"version"`
	Actor       string                 `json:"actor"`
	Attachment  string                 `json:"attachment"`
	Fingerprint string                 `json:"fingerprint"`
	File        service.AssetFileInput `json:"file"`
	Expires     int64                  `json:"expires"`
}

func assetAttachmentFingerprint(a db.Attachment) string {
	raw, _ := json.Marshal([]any{a.ID, a.WorkspaceID, a.Url, a.SizeBytes, a.ContentType, a.Filename})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func assetAttachmentPreviewSignature(payload string) []byte {
	key := sha256.Sum256(append([]byte("multica:asset-attachment-import:v1\x00"), auth.JWTSecret()...))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}
func encodeAssetAttachmentPreview(preview assetAttachmentPreview) string {
	raw, _ := json.Marshal(preview)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(assetAttachmentPreviewSignature(payload))
}
func decodeAssetAttachmentPreview(token string, now time.Time) (assetAttachmentPreview, bool) {
	var preview assetAttachmentPreview
	if len(token) > 16384 {
		return preview, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return preview, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(signature, assetAttachmentPreviewSignature(parts[0])) {
		return preview, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(raw, &preview) != nil || preview.Expires <= now.Unix() || preview.Expires > now.Add(assetAttachmentPreviewTTL).Unix() {
		return preview, false
	}
	return preview, service.ValidateAssetImportFile(preview.File) == nil
}
func (h *Handler) assetAttachmentReader(ctx context.Context, a db.Attachment) (io.ReadCloser, error) {
	key := h.Storage.KeyFromURL(a.Url)
	if key == "" {
		return nil, assetstore.ErrNotFound
	}
	return h.Storage.GetReader(ctx, key)
}
func (h *Handler) PreviewAssetAttachmentImport(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	if h.Storage == nil {
		assetTransferError(w, service.ErrAssetStorageDisabled)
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
	if a.ArchivedAt.Valid || v.PublicationStatus != "draft" {
		assetTransferError(w, service.ErrAssetConflict)
		return
	}
	var in struct {
		AttachmentID string `json:"attachment_id"`
		RelativePath string `json:"relative_path"`
		Role         string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if service.DecodeAssetInput(r.Body, &in) != nil {
		assetTransferError(w, service.ErrAssetInvalid)
		return
	}
	source, ok := parseUUIDOrBadRequest(w, in.AttachmentID, "attachment_id")
	if !ok {
		return
	}
	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{WorkspaceID: ws, ID: source})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if att.SizeBytes < 0 || att.SizeBytes > min(assetAttachmentImportMaxBytes, svc.Policy.MaxFileBytes) {
		assetTransferError(w, service.ErrAssetQuota)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	reader, err := h.assetAttachmentReader(ctx, att)
	if err != nil {
		assetTransferError(w, assetstore.ErrNotFound)
		return
	}
	defer reader.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(reader, att.SizeBytes+1))
	if err != nil || n != att.SizeBytes {
		assetTransferError(w, assetstore.ErrIntegrity)
		return
	}
	if in.RelativePath == "" {
		in.RelativePath = path.Base(strings.ReplaceAll(att.Filename, "\\", "/"))
	}
	if in.Role == "" {
		in.Role = "data"
	}
	file := service.AssetFileInput{RelativePath: in.RelativePath, Role: in.Role, SizeBytes: &n, SHA256: hex.EncodeToString(hash.Sum(nil)), ContentType: att.ContentType}
	if err = service.ValidateAssetImportFile(file); err != nil {
		assetTransferError(w, err)
		return
	}
	expires := time.Now().Add(assetAttachmentPreviewTTL).Truncate(time.Second)
	preview := assetAttachmentPreview{Workspace: uuidToString(ws), Asset: uuidToString(a.ID), Version: uuidToString(version), Actor: uuidToString(actor), Attachment: uuidToString(source), Fingerprint: assetAttachmentFingerprint(att), File: file, Expires: expires.Unix()}
	writeJSON(w, 200, map[string]any{"preview_token": encodeAssetAttachmentPreview(preview), "file": file, "attachment_id": source, "expires_at": expires, "human_review": "unknown", "source_files_copied": false})
}
func (h *Handler) ImportAssetAttachment(w http.ResponseWriter, r *http.Request) {
	ws, actor, id, ok := h.uploadAccess(w, r)
	if !ok {
		return
	}
	if h.Storage == nil {
		assetTransferError(w, service.ErrAssetStorageDisabled)
		return
	}
	var in struct {
		Token string `json:"preview_token"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 20000)
	if service.DecodeAssetInput(r.Body, &in) != nil {
		assetTransferError(w, service.ErrAssetInvalid)
		return
	}
	preview, valid := decodeAssetAttachmentPreview(in.Token, time.Now())
	if !valid || preview.Workspace != uuidToString(ws) || preview.Actor != uuidToString(actor) {
		writeError(w, 403, "invalid or expired import preview")
		return
	}
	state, err := h.AssetTransfers.State(r.Context(), ws, id, actor)
	if err != nil {
		assetTransferError(w, err)
		return
	}
	if preview.Asset != uuidToString(state.AssetID) || preview.Version != uuidToString(state.VersionID) || preview.File.SizeBytes == nil || *preview.File.SizeBytes != state.SizeBytes || preview.File.SHA256 != state.SHA256 {
		assetTransferError(w, service.ErrAssetConflict)
		return
	}
	source, ok := parseUUIDOrBadRequest(w, preview.Attachment, "attachment_id")
	if !ok {
		return
	}
	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{WorkspaceID: ws, ID: source})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if att.SizeBytes < 0 || att.SizeBytes > min(assetAttachmentImportMaxBytes, h.AssetTransfers.Policy.MaxFileBytes) || assetAttachmentFingerprint(att) != preview.Fingerprint {
		assetTransferError(w, service.ErrAssetConflict)
		return
	}
	// Confirm the destination path and role as well as its bytes. The reserve
	// protocol already binds the declaration's revision to this upload.
	file, err := h.Queries.GetAssetFile(r.Context(), db.GetAssetFileParams{WorkspaceID: ws, AssetID: state.AssetID, VersionID: state.VersionID, ID: state.FileID})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if file.RelativePath != preview.File.RelativePath || file.Role != preview.File.Role {
		assetTransferError(w, service.ErrAssetConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	out, err := h.AssetTransfers.ImportAttachment(ctx, ws, id, actor, source, assetstore.ObjectSpec{Size: state.SizeBytes, SHA256: state.SHA256}, func(ctx context.Context) (io.ReadCloser, error) { return h.assetAttachmentReader(ctx, att) })
	if err != nil {
		assetTransferError(w, err)
		return
	}
	h.publish(protocol.EventAssetChanged, uuidToString(ws), "member", uuidToString(actor), map[string]any{"asset_id": state.AssetID, "version_id": state.VersionID})
	writeJSON(w, 200, out)
}
