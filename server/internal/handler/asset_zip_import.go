package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetimport"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	assetZipPreviewTTL    = 15 * time.Minute
	assetZipMaxUploadSize = int64(256 << 20) // 256 MiB max ZIP archive
)

type assetZipPreview struct {
	Workspace     string                      `json:"workspace"`
	Asset         string                      `json:"asset"`
	Version       string                      `json:"version"`
	Actor         string                      `json:"actor"`
	AttachmentID  string                      `json:"attachment_id"`
	Fingerprint   string                      `json:"fingerprint"`
	PrefixDir     string                      `json:"prefix_dir"`
	Role          string                      `json:"role"`
	ArchiveSHA256 string                      `json:"archive_sha256"`
	ImageCount    int                         `json:"image_count"`
	TotalBytes    int64                       `json:"total_bytes"`
	Expires       int64                       `json:"expires"`
}

func assetZipPreviewSignature(payload string) []byte {
	key := sha256.Sum256(append([]byte("multica:asset-zip-import:v1\x00"), auth.JWTSecret()...))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func encodeAssetZipPreview(p assetZipPreview) string {
	raw, _ := json.Marshal(p)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(assetZipPreviewSignature(payload))
}

func decodeAssetZipPreview(token string, now time.Time) (assetZipPreview, bool) {
	var p assetZipPreview
	if len(token) > 16384 {
		return p, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return p, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(sig, assetZipPreviewSignature(parts[0])) {
		return p, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Expires <= now.Unix() || p.Expires > now.Add(assetZipPreviewTTL).Unix() {
		return p, false
	}
	return p, true
}

func (h *Handler) readAttachmentBytes(ctx context.Context, att db.Attachment, maxBytes int64) ([]byte, error) {
	reader, err := h.assetAttachmentReader(ctx, att)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("archive exceeds %d byte limit", maxBytes)
	}
	return data, nil
}

// PreviewAssetZipImport inspects a ZIP attachment (or uploaded ZIP file) safely
// and returns the list of validated images, dimensions, SHA-256 digests, and a
// signed preview_token for committing into a draft dataset version.
func (h *Handler) PreviewAssetZipImport(w http.ResponseWriter, r *http.Request) {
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
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	v, err := h.Queries.GetAssetVersion(r.Context(), db.GetAssetVersionParams{WorkspaceID: ws, AssetID: a.ID, ID: versionID})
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
		PrefixDir    string `json:"prefix_dir"`
		Role         string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if service.DecodeAssetInput(r.Body, &in) != nil {
		assetTransferError(w, service.ErrAssetInvalid)
		return
	}
	sourceID, ok := parseUUIDOrBadRequest(w, in.AttachmentID, "attachment_id")
	if !ok {
		return
	}
	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{WorkspaceID: ws, ID: sourceID})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	data, err := h.readAttachmentBytes(ctx, att, assetZipMaxUploadSize)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "data"
	}
	inspection, err := assetimport.InspectZip(bytes.NewReader(data), int64(len(data)), svc.Policy.MaxFileBytes, in.PrefixDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	expires := time.Now().Add(assetZipPreviewTTL).Truncate(time.Second)
	token := encodeAssetZipPreview(assetZipPreview{
		Workspace:     uuidToString(ws),
		Asset:         uuidToString(a.ID),
		Version:       uuidToString(versionID),
		Actor:         uuidToString(actor),
		AttachmentID:  uuidToString(sourceID),
		Fingerprint:   assetAttachmentFingerprint(att),
		PrefixDir:     in.PrefixDir,
		Role:          role,
		ArchiveSHA256: inspection.ArchiveSHA256,
		ImageCount:    len(inspection.Images),
		TotalBytes:    inspection.TotalImageBytes,
		Expires:       expires.Unix(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"preview_token": token,
		"attachment_id": uuidToString(sourceID),
		"expires_at":    expires,
		"inspection":    inspection,
	})
}

// CommitAssetZipImport extracts validated images from either a previewed ZIP
// attachment (`preview_token` JSON) OR a direct multipart ZIP file upload
// (`file`, optional `prefix_dir`, `role`) into the managed asset store,
// creating asset_file records with dimensions + verified object receipts.
func (h *Handler) CommitAssetZipImport(w http.ResponseWriter, r *http.Request) {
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
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	v, err := h.Queries.GetAssetVersion(r.Context(), db.GetAssetVersionParams{WorkspaceID: ws, AssetID: a.ID, ID: versionID})
	if err != nil {
		assetAPIError(w, err)
		return
	}
	if a.ArchivedAt.Valid || v.PublicationStatus != "draft" {
		assetTransferError(w, service.ErrAssetConflict)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()

	var archiveData []byte
	var prefixDir, role string

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, assetZipMaxUploadSize+1024*1024)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart zip upload")
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing zip file")
			return
		}
		defer file.Close()
		archiveData, err = io.ReadAll(io.LimitReader(file, assetZipMaxUploadSize+1))
		if err != nil || int64(len(archiveData)) > assetZipMaxUploadSize {
			writeError(w, http.StatusBadRequest, "zip file exceeds size limit")
			return
		}
		prefixDir = r.FormValue("prefix_dir")
		role = strings.TrimSpace(r.FormValue("role"))
	} else {
		if h.Storage == nil {
			assetTransferError(w, service.ErrAssetStorageDisabled)
			return
		}
		var in struct {
			PreviewToken string `json:"preview_token"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 20000)
		if service.DecodeAssetInput(r.Body, &in) != nil {
			assetTransferError(w, service.ErrAssetInvalid)
			return
		}
		preview, valid := decodeAssetZipPreview(in.PreviewToken, time.Now())
		if !valid || preview.Workspace != uuidToString(ws) || preview.Actor != uuidToString(actor) || preview.Asset != uuidToString(a.ID) || preview.Version != uuidToString(versionID) {
			writeError(w, http.StatusForbidden, "invalid or expired zip import preview")
			return
		}
		sourceID, ok := parseUUIDOrBadRequest(w, preview.AttachmentID, "attachment_id")
		if !ok {
			return
		}
		att, err := h.Queries.GetAttachment(ctx, db.GetAttachmentParams{WorkspaceID: ws, ID: sourceID})
		if err != nil || assetAttachmentFingerprint(att) != preview.Fingerprint {
			assetTransferError(w, service.ErrAssetConflict)
			return
		}
		archiveData, err = h.readAttachmentBytes(ctx, att, assetZipMaxUploadSize)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		prefixDir = preview.PrefixDir
		role = preview.Role
	}
	if role == "" {
		role = "data"
	}

	imported, updatedVersion, err := h.importZipBytesToDraftVersion(ctx, ws, a, v, actor, archiveData, prefixDir, role)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.publish(protocol.EventAssetChanged, uuidToString(ws), "member", uuidToString(actor), map[string]any{
		"asset_id":   uuidToString(a.ID),
		"version_id": uuidToString(v.ID),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"imported_count":      len(imported.Images),
		"skipped_count":       len(imported.Skipped),
		"total_bytes":         imported.TotalImageBytes,
		"verification_status": updatedVersion.VerificationStatus,
		"manifest_digest":     textToPtr(updatedVersion.ManifestDigest),
		"files_managed":       updatedVersion.ManifestDigest.Valid && updatedVersion.VerificationStatus == "verified",
	})
}

func (h *Handler) importZipBytesToDraftVersion(
	ctx context.Context,
	ws pgtype.UUID,
	asset db.Asset,
	version db.AssetVersion,
	actor pgtype.UUID,
	archiveData []byte,
	prefixDir string,
	role string,
) (assetimport.ZipInspection, db.AssetVersion, error) {
	type storedFile struct {
		entry   assetimport.ZipImageEntry
		fileID  pgtype.UUID
		key     string
		storeID string
	}
	var stored []storedFile
	inspection, err := assetimport.ExtractZipImages(
		bytes.NewReader(archiveData),
		int64(len(archiveData)),
		h.AssetTransfers.Policy.MaxFileBytes,
		prefixDir,
		func(entry assetimport.ZipImageEntry, data []byte) error {
			fileUUID := uuid.New()
			key := fmt.Sprintf("assets/%s/%s/%s/%s", uuidToString(ws), uuidToString(asset.ID), uuidToString(version.ID), fileUUID.String())
			receipt, err := h.AssetTransfers.StoreBytes(ctx, key, data)
			if err != nil {
				return err
			}
			stored = append(stored, storedFile{
				entry:   entry,
				fileID:  pgtype.UUID{Bytes: fileUUID, Valid: true},
				key:     receipt.Key,
				storeID: receipt.StoreID,
			})
			return nil
		},
	)
	if err != nil {
		return assetimport.ZipInspection{}, version, err
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)

	if _, err := q.LockAsset(ctx, db.LockAssetParams{WorkspaceID: ws, ID: asset.ID}); err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	cur, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset.ID, ID: version.ID})
	if err != nil || cur.PublicationStatus != "draft" {
		return assetimport.ZipInspection{}, version, service.ErrAssetConflict
	}

	existingFiles, err := q.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: ws, AssetID: asset.ID, VersionID: version.ID, PageLimit: 2001})
	if err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	existingByPath := make(map[string]bool, len(existingFiles))
	for _, ef := range existingFiles {
		existingByPath[ef.RelativePath] = true
	}
	if len(existingFiles)+len(stored) > assetimport.MaxZipImageEntries {
		return assetimport.ZipInspection{}, version, fmt.Errorf("total files in version exceed %d", assetimport.MaxZipImageEntries)
	}

	for _, sf := range stored {
		if existingByPath[sf.entry.RelativePath] {
			return assetimport.ZipInspection{}, version, fmt.Errorf("file %s already exists in draft version", sf.entry.RelativePath)
		}
		if err := q.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID:           sf.fileID,
			WorkspaceID:  ws,
			AssetID:      asset.ID,
			VersionID:    version.ID,
			RelativePath: sf.entry.RelativePath,
			Role:         role,
			SizeBytes:    pgtype.Int8{Int64: sf.entry.SizeBytes, Valid: true},
			Sha256:       pgtype.Text{String: sf.entry.SHA256, Valid: true},
			ContentType:  sf.entry.ContentType,
		}); err != nil {
			return assetimport.ZipInspection{}, version, err
		}
		if err := q.UpdateAssetFileDimensions(ctx, db.UpdateAssetFileDimensionsParams{
			WorkspaceID: ws,
			AssetID:     asset.ID,
			VersionID:   version.ID,
			ID:          sf.fileID,
			MediaWidth:  pgtype.Int4{Int32: int32(sf.entry.Width), Valid: true},
			MediaHeight: pgtype.Int4{Int32: int32(sf.entry.Height), Valid: true},
		}); err != nil {
			return assetimport.ZipInspection{}, version, err
		}
		if _, err := q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: ws,
			AssetID:     asset.ID,
			VersionID:   version.ID,
			FileID:      sf.fileID,
			StoreID:     sf.storeID,
			ObjectKey:   sf.key,
			SizeBytes:   sf.entry.SizeBytes,
			Sha256:      sf.entry.SHA256,
		}); err != nil {
			return assetimport.ZipInspection{}, version, err
		}
		if err := q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
			WorkspaceID: ws,
			ID:          sf.fileID,
			SizeBytes:   pgtype.Int8{Int64: sf.entry.SizeBytes, Valid: true},
			Sha256:      pgtype.Text{String: sf.entry.SHA256, Valid: true},
		}); err != nil {
			return assetimport.ZipInspection{}, version, err
		}
	}

	updated, err := service.RefreshAssetManifest(ctx, q, cur)
	if err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	if err := q.TouchAsset(ctx, db.TouchAssetParams{WorkspaceID: ws, ID: asset.ID}); err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	if err := q.CreateAssetAudit(ctx, db.CreateAssetAuditParams{
		ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID: ws,
		AssetID:     asset.ID,
		VersionID:   version.ID,
		ActorID:     actor,
		Action:      "zip_imported",
		Revision:    pgtype.Int8{Int64: updated.Revision, Valid: true},
	}); err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	if err := tx.Commit(ctx); err != nil {
		return assetimport.ZipInspection{}, version, err
	}
	return inspection, updated, nil
}

// HarnessInspectZipAttachment lets a policy-authorized agent inspect a ZIP
// attachment in its current conversation/issue without writing anything.
func (h *Handler) HarnessInspectZipAttachment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim        harness.Claim `json:"claim"`
		AttachmentID string        `json:"attachment_id"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, _, _, ok := h.verifyHarnessCapabilityRun(w, r, req.Claim, "multica_inspect_zip_attachment")
	if !ok {
		return
	}
	att, err := h.nativeAttachmentRecord(r, task, req.AttachmentID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	data, err := h.readAttachmentBytes(ctx, att, assetZipMaxUploadSize)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inspection, err := assetimport.InspectZip(bytes.NewReader(data), int64(len(data)), assetimport.MaxZipSingleImageBytes, "")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Cap detailed sample filenames returned to model history to stay concise.
	samplePaths := make([]string, 0, min(len(inspection.Images), 20))
	for i := 0; i < len(inspection.Images) && i < 20; i++ {
		samplePaths = append(samplePaths, fmt.Sprintf("%s (%dx%d, %s)", inspection.Images[i].RelativePath, inspection.Images[i].Width, inspection.Images[i].Height, inspection.Images[i].ContentType))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attachment_id":     uuidToString(att.ID),
		"filename":          att.Filename,
		"archive_sha256":    inspection.ArchiveSHA256,
		"image_count":       len(inspection.Images),
		"skipped_count":     len(inspection.Skipped),
		"total_image_bytes": inspection.TotalImageBytes,
		"sample_images":     samplePaths,
	})
}

func formatAssetImportProposal(row db.AssetImportProposal) map[string]any {
	var summary any = map[string]any{}
	if len(row.PreviewSummary) > 0 {
		var parsed map[string]any
		if json.Unmarshal(row.PreviewSummary, &parsed) == nil && parsed != nil {
			summary = parsed
		}
	}
	optUUID := func(id pgtype.UUID) any {
		if !id.Valid {
			return nil
		}
		return uuidToString(id)
	}
	return map[string]any{
		"id":                      uuidToString(row.ID),
		"workspace_id":            uuidToString(row.WorkspaceID),
		"project_id":              optUUID(row.ProjectID),
		"chat_session_id":         optUUID(row.ChatSessionID),
		"attachment_id":           uuidToString(row.AttachmentID),
		"suggested_name":          row.SuggestedName,
		"suggested_version_label": row.SuggestedVersionLabel,
		"source_summary":          row.SourceSummary,
		"auto_publish":            row.AutoPublish,
		"preview_summary":         summary,
		"status":                  row.Status,
		"result_asset_id":         optUUID(row.ResultAssetID),
		"result_version_id":       optUUID(row.ResultVersionID),
		"created_at":              timestampToString(row.CreatedAt),
	}
}

// ListAssetImportProposals lists pending/recent ZIP asset import proposals.
func (h *Handler) ListAssetImportProposals(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	var chatID, issueID pgtype.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("chat_session_id")); raw != "" {
		id, ok := parseUUIDOrBadRequest(w, raw, "chat_session_id")
		if !ok {
			return
		}
		chatID = id
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("issue_id")); raw != "" {
		id, ok := parseUUIDOrBadRequest(w, raw, "issue_id")
		if !ok {
			return
		}
		issueID = id
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	rows, err := h.Queries.ListAssetImportProposals(r.Context(), db.ListAssetImportProposalsParams{
		WorkspaceID:   ws,
		ChatSessionID: chatID,
		IssueID:       issueID,
		Status:        status,
		PageLimit:     50,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list asset import proposals")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, formatAssetImportProposal(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ConfirmAssetImportProposal lets a human member approve an agent-created ZIP
// import proposal, creating the dataset asset/version, extracting all images
// into managed storage, and optionally publishing when caller is admin.
func (h *Handler) ConfirmAssetImportProposal(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil || h.Storage == nil {
		assetTransferError(w, service.ErrAssetStorageDisabled)
		return
	}
	proposalID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "proposalId"), "proposal_id")
	if !ok {
		return
	}
	var overrides struct {
		Name         string `json:"name"`
		VersionLabel string `json:"version_label"`
		ProjectID    string `json:"project_id"`
		AutoPublish  *bool  `json:"auto_publish"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = service.DecodeAssetInput(http.MaxBytesReader(w, r.Body, 8192), &overrides)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()

	proposal, err := h.Queries.GetAssetImportProposal(ctx, db.GetAssetImportProposalParams{WorkspaceID: ws, ID: proposalID})
	if err != nil {
		writeError(w, http.StatusNotFound, "import proposal not found")
		return
	}
	if proposal.Status != "pending" {
		writeError(w, http.StatusConflict, "import proposal is no longer pending")
		return
	}
	att, err := h.Queries.GetAttachment(ctx, db.GetAttachmentParams{WorkspaceID: ws, ID: proposal.AttachmentID})
	if err != nil {
		writeError(w, http.StatusNotFound, "source zip attachment not found")
		return
	}
	archiveData, err := h.readAttachmentBytes(ctx, att, assetZipMaxUploadSize)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	name := strings.TrimSpace(overrides.Name)
	if name == "" {
		name = proposal.SuggestedName
	}
	label := strings.TrimSpace(overrides.VersionLabel)
	if label == "" {
		label = proposal.SuggestedVersionLabel
	}
	if label == "" {
		label = "v1"
	}
	projectID := uuidToString(proposal.ProjectID)
	if strings.TrimSpace(overrides.ProjectID) != "" {
		projectID = strings.TrimSpace(overrides.ProjectID)
	}
	sourceSummary := proposal.SourceSummary
	if sourceSummary == "" {
		sourceSummary = fmt.Sprintf("Imported from ZIP attachment %s", att.Filename)
	}

	assetRow, versionRow, err := h.assets().Register(ctx, ws, actor, service.AssetCreateInput{
		Kind:        "dataset",
		Name:        name,
		Description: sourceSummary,
		ProjectID:   projectID,
		OwnerID:     uuidToString(actor),
		Version: service.AssetVersionInput{
			Label:         label,
			SourceSummary: sourceSummary,
			Metadata:      service.AssetMetadata{Format: "images"},
		},
	})
	if err != nil {
		assetAPIError(w, err)
		return
	}

	inspection, updatedVersion, err := h.importZipBytesToDraftVersion(ctx, ws, assetRow, versionRow, actor, archiveData, "", "data")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	wantPublish := proposal.AutoPublish
	if overrides.AutoPublish != nil {
		wantPublish = *overrides.AutoPublish
	}
	if wantPublish {
		if m, err := h.getWorkspaceMember(ctx, uuidToString(actor), uuidToString(ws)); err == nil && roleAllowed(m.Role, "owner", "admin") {
			if pub, err := h.Queries.PublishAssetVersion(ctx, db.PublishAssetVersionParams{
				WorkspaceID: ws, AssetID: assetRow.ID, ID: updatedVersion.ID, Revision: updatedVersion.Revision,
			}); err == nil {
				updatedVersion = pub
			}
		}
	}

	confirmed, err := h.Queries.ConfirmAssetImportProposal(ctx, db.ConfirmAssetImportProposalParams{
		WorkspaceID:     ws,
		ID:              proposal.ID,
		ResultAssetID:   assetRow.ID,
		ResultVersionID: updatedVersion.ID,
		ConfirmedBy:     actor,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "import proposal was updated concurrently")
		return
	}

	if proposal.IssueID.Valid {
		if locErr := h.Queries.InsertAssetIssueLocation(ctx, db.InsertAssetIssueLocationParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: ws,
			AssetID:     assetRow.ID,
			VersionID:   updatedVersion.ID,
			ReferenceID: proposal.IssueID,
			Description: "output:import",
		}); locErr != nil {
			slog.Warn("insert output:import asset issue location failed",
				"workspace_id", uuidToString(ws),
				"asset_id", uuidToString(assetRow.ID),
				"version_id", uuidToString(updatedVersion.ID),
				"issue_id", uuidToString(proposal.IssueID),
				"proposal_id", uuidToString(proposal.ID),
				"error", locErr)
		}
	}

	assetEventPayload := map[string]any{
		"asset_id":   uuidToString(assetRow.ID),
		"version_id": uuidToString(updatedVersion.ID),
	}
	if proposal.IssueID.Valid {
		assetEventPayload["issue_id"] = uuidToString(proposal.IssueID)
	}
	h.publish(protocol.EventAssetChanged, uuidToString(ws), "member", uuidToString(actor), assetEventPayload)
	writeJSON(w, http.StatusOK, map[string]any{
		"proposal":            formatAssetImportProposal(confirmed),
		"asset_id":            uuidToString(assetRow.ID),
		"version_id":          uuidToString(updatedVersion.ID),
		"imported_count":      len(inspection.Images),
		"publication_status":  updatedVersion.PublicationStatus,
		"verification_status": updatedVersion.VerificationStatus,
	})
}

// DismissAssetImportProposal marks a pending proposal as dismissed.
func (h *Handler) DismissAssetImportProposal(w http.ResponseWriter, r *http.Request) {
	ws, actor, ok := h.assetAccess(w, r, true, false)
	if !ok {
		return
	}
	proposalID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "proposalId"), "proposal_id")
	if !ok {
		return
	}
	row, err := h.Queries.DismissAssetImportProposal(r.Context(), db.DismissAssetImportProposalParams{
		WorkspaceID: ws,
		ID:          proposalID,
		ConfirmedBy: actor,
	})
	if err != nil {
		writeError(w, http.StatusConflict, "import proposal is not pending")
		return
	}
	writeJSON(w, http.StatusOK, formatAssetImportProposal(row))
}
