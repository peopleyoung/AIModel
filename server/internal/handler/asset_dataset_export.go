package handler

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	datasetExportTTL          = 5 * time.Minute
	maxDatasetExportCocoBytes = 64 << 20 // 64 MiB safety cap for annotations/coco.json
)

func datasetExportSignature(ws, asset, version, format string, includeImages bool, actor string, expiry int64) string {
	inc := "0"
	if includeImages {
		inc = "1"
	}
	key := sha256.Sum256(append([]byte("multica:asset-dataset-export:v1\x00"), auth.JWTSecret()...))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(strings.Join([]string{"v1", ws, asset, version, format, inc, actor, strconv.FormatInt(expiry, 10)}, "|")))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyDatasetExportGrant(ws, asset, version, format, rawInclude, actor, rawExp, rawSig string, now time.Time) (bool, bool) {
	if !annotation.IsValidExportFormat(format) {
		return false, false
	}
	var includeImages bool
	switch rawInclude {
	case "1":
		includeImages = true
	case "0":
		includeImages = false
	default:
		return false, false
	}
	exp, err := strconv.ParseInt(rawExp, 10, 64)
	if err != nil || exp <= now.Unix() || exp > now.Add(datasetExportTTL).Unix() || len(rawSig) != 64 {
		return false, false
	}
	got, err := hex.DecodeString(rawSig)
	if err != nil {
		return false, false
	}
	want, _ := hex.DecodeString(datasetExportSignature(ws, asset, version, format, includeImages, actor, exp))
	return hmac.Equal(got, want), includeImages
}

type datasetExportPlan struct {
	asset          db.Asset
	version        db.AssetVersion
	format         string
	includeImages  bool
	filename       string
	cocoBytes      []byte
	cocoSHA256     string
	cocoDoc        annotation.CocoDoc
	imageReceipts  map[string]db.AssetObjectReceipt // cleaned relPath -> active receipt
	companionFiles map[string]db.AssetObjectReceipt // relPath -> active receipt (label_map, review_receipt, masks/**)
}

type datasetExportHTTPError struct {
	status    int
	message   string
	conflicts []annotation.StemConflict
}

func (e *datasetExportHTTPError) Error() string { return e.message }

func (h *Handler) writeDatasetExportError(w http.ResponseWriter, r *http.Request, err error) {
	var httpErr *datasetExportHTTPError
	if errors.As(err, &httpErr) {
		if len(httpErr.conflicts) > 0 {
			writeJSON(w, httpErr.status, map[string]any{
				"error":     httpErr.message,
				"conflicts": httpErr.conflicts,
			})
			return
		}
		writeError(w, httpErr.status, httpErr.message)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "dataset version not found")
		return
	}
	slog.Error("dataset export failed", append(logger.RequestAttrs(r), "error", err)...)
	assetTransferError(w, err)
}

func (h *Handler) prepareDatasetExport(
	ctx context.Context,
	svc *service.AssetTransferService,
	ws, assetID, versionID pgtype.UUID,
	format string,
	includeImages bool,
) (*datasetExportPlan, error) {
	if svc == nil || svc.Bytes == nil {
		return nil, service.ErrAssetStorageDisabled
	}
	if !annotation.IsValidExportFormat(format) {
		return nil, &datasetExportHTTPError{status: http.StatusBadRequest, message: "unsupported export format; choose coco, voc, yolo, or yolo_seg"}
	}
	asset, err := h.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil {
		return nil, err
	}
	if asset.Kind != "dataset" {
		return nil, &datasetExportHTTPError{status: http.StatusConflict, message: "dataset export is only available for dataset assets"}
	}
	version, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: versionID})
	if err != nil {
		return nil, err
	}

	files, err := service.ListAllAssetFiles(ctx, h.Queries, ws, assetID, versionID)
	if err != nil {
		return nil, err
	}
	receipts, err := h.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{
		WorkspaceID: ws, AssetID: assetID, VersionID: versionID,
	})
	if err != nil {
		return nil, err
	}

	receiptByFile := make(map[string]db.AssetObjectReceipt, len(receipts))
	for _, rec := range receipts {
		receiptByFile[uuidToString(rec.FileID)] = rec
	}

	fileByPath := make(map[string]db.AssetFile, len(files))
	companion := make(map[string]db.AssetObjectReceipt)
	for _, f := range files {
		clean := annotation.CleanRelativePath(f.RelativePath)
		fileByPath[clean] = f
		if rec, ok := receiptByFile[uuidToString(f.ID)]; ok {
			if clean == "annotations/label_map.json" || clean == "annotations/review_receipt.json" || strings.HasPrefix(clean, "annotations/masks/") {
				companion[clean] = rec
			}
		}
	}

	cocoFile, ok := fileByPath["annotations/coco.json"]
	if !ok {
		return nil, &datasetExportHTTPError{status: http.StatusConflict, message: "version does not contain annotations/coco.json"}
	}
	cocoRec, ok := receiptByFile[uuidToString(cocoFile.ID)]
	if !ok {
		return nil, &datasetExportHTTPError{status: http.StatusConflict, message: "annotations/coco.json lacks a managed object receipt"}
	}
	if cocoRec.SizeBytes > maxDatasetExportCocoBytes {
		return nil, &datasetExportHTTPError{status: http.StatusConflict, message: "annotations/coco.json exceeds export size limit"}
	}

	rc, err := svc.OpenBytes(ctx, cocoRec.ObjectKey)
	if err != nil {
		return nil, err
	}
	cocoBytes, readErr := io.ReadAll(io.LimitReader(rc, maxDatasetExportCocoBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return nil, readErr
	}
	if int64(len(cocoBytes)) > maxDatasetExportCocoBytes {
		return nil, &datasetExportHTTPError{status: http.StatusConflict, message: "annotations/coco.json exceeds export size limit"}
	}
	sum := sha256.Sum256(cocoBytes)
	cocoSHA := hex.EncodeToString(sum[:])
	if cocoSHA != cocoRec.Sha256 || int64(len(cocoBytes)) != cocoRec.SizeBytes {
		return nil, &datasetExportHTTPError{status: http.StatusInternalServerError, message: "annotations/coco.json integrity verification failed"}
	}

	doc, err := annotation.ParseCocoDoc(cocoBytes)
	if err != nil {
		return nil, &datasetExportHTTPError{status: http.StatusUnprocessableEntity, message: "invalid annotations/coco.json: " + err.Error()}
	}

	if format == annotation.FormatVOC || format == annotation.FormatYOLO || format == annotation.FormatYOLOSeg {
		if conflicts := annotation.CheckStemConflicts(doc); len(conflicts) > 0 {
			return nil, &datasetExportHTTPError{
				status:    http.StatusConflict,
				message:   fmt.Sprintf("filename stem conflict across %d group(s); rename colliding images or export as COCO", len(conflicts)),
				conflicts: conflicts,
			}
		}
	}

	imageReceipts := make(map[string]db.AssetObjectReceipt, len(doc.Images))
	if includeImages {
		for _, img := range doc.Images {
			clean := annotation.CleanRelativePath(img.FileName)
			sf, okFile := fileByPath[clean]
			if !okFile {
				return nil, &datasetExportHTTPError{status: http.StatusConflict, message: fmt.Sprintf("image %s referenced in coco.json is missing from version", clean)}
			}
			rec, okRec := receiptByFile[uuidToString(sf.ID)]
			if !okRec {
				return nil, &datasetExportHTTPError{status: http.StatusConflict, message: fmt.Sprintf("image %s lacks a verified managed object receipt", clean)}
			}
			imageReceipts[clean] = rec
		}
	}

	return &datasetExportPlan{
		asset:          asset,
		version:        version,
		format:         format,
		includeImages:  includeImages,
		filename:       datasetExportFilename(asset.Name, version.Label, format),
		cocoBytes:      cocoBytes,
		cocoSHA256:     cocoSHA,
		cocoDoc:        doc,
		imageReceipts:  imageReceipts,
		companionFiles: companion,
	}, nil
}

// MintDatasetExportDownload validates export prerequisites and returns a
// short-lived HMAC capability URL for streaming the requested dataset ZIP.
func (h *Handler) MintDatasetExportDownload(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		Format        string `json:"format"`
		IncludeImages *bool  `json:"include_images"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	includeImages := true
	if req.IncludeImages != nil {
		includeImages = *req.IncludeImages
	}
	format := strings.TrimSpace(req.Format)

	plan, err := h.prepareDatasetExport(r.Context(), svc, ws, a.ID, version, format, includeImages)
	if err != nil {
		h.writeDatasetExportError(w, r, err)
		return
	}

	expires := time.Now().Add(datasetExportTTL).Truncate(time.Second)
	wsID, aID, vID, uID := uuidToString(ws), uuidToString(a.ID), uuidToString(version), uuidToString(actor)
	inc := "0"
	if includeImages {
		inc = "1"
	}
	query := url.Values{
		"actor":          {uID},
		"exp":            {strconv.FormatInt(expires.Unix(), 10)},
		"format":         {format},
		"include_images": {inc},
		"sig":            {datasetExportSignature(wsID, aID, vID, format, includeImages, uID, expires.Unix())},
	}
	downloadPath := "/api/workspaces/" + wsID + "/assets/" + aID + "/versions/" + vID + "/dataset-export/signed-content?" + query.Encode()
	writeJSON(w, http.StatusOK, map[string]any{
		"download_path": downloadPath,
		"url":           downloadPath,
		"expires_at":    expires,
		"filename":      plan.filename,
	})
}

// DownloadDatasetExportWithCapability streams a deterministic on-the-fly ZIP
// archive in COCO, Pascal VOC, YOLO, or YOLO-seg format using a signed grant.
func (h *Handler) DownloadDatasetExportWithCapability(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	query := r.URL.Query()
	for name, values := range query {
		if (name != "actor" && name != "exp" && name != "format" && name != "include_images" && name != "sig") || len(values) != 1 {
			writeError(w, http.StatusForbidden, "invalid dataset export download grant")
			return
		}
	}
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	assetID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "assetId"), "asset_id")
	if !ok {
		return
	}
	versionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "versionId"), "version_id")
	if !ok {
		return
	}
	actor, ok := parseUUIDOrBadRequest(w, query.Get("actor"), "actor_id")
	if !ok {
		return
	}

	format := query.Get("format")
	valid, includeImages := verifyDatasetExportGrant(
		uuidToString(ws), uuidToString(assetID), uuidToString(versionID),
		format, query.Get("include_images"), uuidToString(actor),
		query.Get("exp"), query.Get("sig"), time.Now(),
	)
	if !valid {
		writeError(w, http.StatusForbidden, "invalid or expired dataset export download grant")
		return
	}

	// Re-check live workspace membership on every redemption.
	if _, err := h.getWorkspaceMember(r.Context(), uuidToString(actor), uuidToString(ws)); err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}

	svc := h.assetTransfers(w)
	if svc == nil {
		return
	}
	plan, err := h.prepareDatasetExport(r.Context(), svc, ws, assetID, versionID, format, includeImages)
	if err != nil {
		h.writeDatasetExportError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", formatContentDispositionAttachment(plan.filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	if err := streamDatasetExportZIP(r.Context(), w, svc, ws, plan); err != nil {
		// Response headers have already been sent; omitting zw.Close() ensures
		// the client sees an incomplete ZIP instead of accepting corrupted data.
		slog.Error("dataset export zip stream aborted",
			append(logger.RequestAttrs(r),
				"error", err,
				"asset_id", uuidToString(assetID),
				"version_id", uuidToString(versionID),
				"format", format,
			)...)
	}
}

func streamDatasetExportZIP(
	ctx context.Context,
	w io.Writer,
	svc *service.AssetTransferService,
	ws pgtype.UUID,
	plan *datasetExportPlan,
) error {
	zw := zip.NewWriter(w)
	modTime := time.Now().UTC()
	if plan.version.PublishedAt.Valid {
		modTime = plan.version.PublishedAt.Time.UTC()
	} else if plan.version.CreatedAt.Valid {
		modTime = plan.version.CreatedAt.Time.UTC()
	}

	writeDeflate := func(name string, fn func(io.Writer) error) error {
		fh := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modTime}
		entry, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		return fn(entry)
	}

	copyVerifiedObject := func(zipPath string, rec db.AssetObjectReceipt, method uint16) error {
		rc, err := svc.OpenBytes(ctx, rec.ObjectKey)
		if err != nil {
			return fmt.Errorf("open object %s: %w", zipPath, err)
		}
		defer rc.Close()

		fh := &zip.FileHeader{Name: zipPath, Method: method, Modified: modTime}
		entry, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		h := sha256.New()
		written, err := io.Copy(io.MultiWriter(entry, h), rc)
		if err != nil {
			return fmt.Errorf("stream object %s: %w", zipPath, err)
		}
		digest := hex.EncodeToString(h.Sum(nil))
		if written != rec.SizeBytes || digest != rec.Sha256 {
			return fmt.Errorf("integrity mismatch for %s: got size=%d sha256=%s, want size=%d sha256=%s",
				zipPath, written, digest, rec.SizeBytes, rec.Sha256)
		}
		return nil
	}

	var warnings []annotation.ExportWarning
	cats := annotation.SortedCategories(plan.cocoDoc)
	annsByImage := annotation.GroupAnnotationsByImage(plan.cocoDoc)

	switch plan.format {
	case annotation.FormatCOCO:
		if err := writeDeflate("annotations/instances.json", func(out io.Writer) error {
			_, err := out.Write(plan.cocoBytes)
			return err
		}); err != nil {
			return err
		}
		compPaths := make([]string, 0, len(plan.companionFiles))
		for p := range plan.companionFiles {
			compPaths = append(compPaths, p)
		}
		slices.Sort(compPaths)
		for _, p := range compPaths {
			method := zip.Deflate
			if strings.HasPrefix(p, "annotations/masks/") {
				method = zip.Store
			}
			if err := copyVerifiedObject(p, plan.companionFiles[p], method); err != nil {
				return err
			}
		}
		if plan.includeImages {
			for _, img := range plan.cocoDoc.Images {
				rel := annotation.CleanRelativePath(img.FileName)
				if err := copyVerifiedObject("images/"+rel, plan.imageReceipts[rel], zip.Store); err != nil {
					return err
				}
			}
		}

	case annotation.FormatVOC:
		catNames := make(map[int]string, len(cats))
		for _, c := range cats {
			catNames[c.ID] = c.Name
		}
		for _, img := range plan.cocoDoc.Images {
			stem := annotation.ImageStem(img.FileName)
			if err := writeDeflate("Annotations/"+stem+".xml", func(out io.Writer) error {
				return annotation.WriteVOCAnnotationXML(out, img, annsByImage[img.ID], catNames)
			}); err != nil {
				return err
			}
		}
		if err := writeDeflate("ImageSets/Main/default.txt", func(out io.Writer) error {
			return annotation.WriteVOCImageSet(out, plan.cocoDoc.Images)
		}); err != nil {
			return err
		}
		if err := writeDeflate("labels.txt", func(out io.Writer) error {
			return annotation.WriteLabelsTxt(out, cats)
		}); err != nil {
			return err
		}
		if plan.includeImages {
			for _, img := range plan.cocoDoc.Images {
				rel := annotation.CleanRelativePath(img.FileName)
				if err := copyVerifiedObject("JPEGImages/"+rel, plan.imageReceipts[rel], zip.Store); err != nil {
					return err
				}
			}
		}

	case annotation.FormatYOLO, annotation.FormatYOLOSeg:
		catIdx := make(map[int]int, len(cats))
		for i, c := range cats {
			catIdx[c.ID] = i
		}
		maskPrefix := "annotation-masks/" + uuidToString(ws) + "/"
		maskLoader := func(objectKey string) ([]byte, error) {
			if !strings.HasPrefix(objectKey, maskPrefix) {
				return nil, errors.New("mask object key outside workspace")
			}
			rc, err := svc.OpenBytes(ctx, objectKey)
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxExternalMaskBytes+1))
		}
		for _, img := range plan.cocoDoc.Images {
			stem := annotation.ImageStem(img.FileName)
			if plan.format == annotation.FormatYOLO {
				if err := writeDeflate("labels/"+stem+".txt", func(out io.Writer) error {
					return annotation.WriteYOLODetectionLabel(out, img, annsByImage[img.ID], catIdx)
				}); err != nil {
					return err
				}
			} else {
				var imgWarnings []annotation.ExportWarning
				if err := writeDeflate("labels/"+stem+".txt", func(out io.Writer) error {
					var err error
					imgWarnings, err = annotation.WriteYOLOSegLabel(out, img, annsByImage[img.ID], catIdx, maskLoader)
					return err
				}); err != nil {
					return err
				}
				warnings = append(warnings, imgWarnings...)
			}
		}
		if err := writeDeflate("data.yaml", func(out io.Writer) error {
			return annotation.WriteYOLODataYAML(out, cats)
		}); err != nil {
			return err
		}
		if err := writeDeflate("classes.txt", func(out io.Writer) error {
			return annotation.WriteLabelsTxt(out, cats)
		}); err != nil {
			return err
		}
		if plan.includeImages {
			for _, img := range plan.cocoDoc.Images {
				rel := annotation.CleanRelativePath(img.FileName)
				if err := copyVerifiedObject("images/"+rel, plan.imageReceipts[rel], zip.Store); err != nil {
					return err
				}
			}
		}
	}

	if warnings == nil {
		warnings = []annotation.ExportWarning{}
	}
	manifest := map[string]any{
		"format":            plan.format,
		"asset_id":          uuidToString(plan.asset.ID),
		"version_id":        uuidToString(plan.version.ID),
		"version_label":     plan.version.Label,
		"coco_sha256":       plan.cocoSHA256,
		"converter_version": annotation.ConverterVersion,
		"generated_at":      time.Now().UTC().Format(time.RFC3339),
		"include_images":    plan.includeImages,
		"image_count":       len(plan.cocoDoc.Images),
		"annotation_count":  len(plan.cocoDoc.Annotations),
		"warnings":          warnings,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := writeDeflate("MANIFEST.json", func(out io.Writer) error {
		_, err := out.Write(manifestBytes)
		return err
	}); err != nil {
		return err
	}

	return zw.Close()
}

func datasetExportFilename(assetName, versionLabel, format string) string {
	a := sanitizeFilenamePart(assetName, "dataset")
	v := sanitizeFilenamePart(versionLabel, "version")
	return fmt.Sprintf("%s-%s-%s.zip", a, v, format)
}

func sanitizeFilenamePart(raw, fallback string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case strings.ContainsRune(`/\"':*?<>|`, r):
			b.WriteByte('-')
		case unicode.IsSpace(r):
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.Trim(b.String(), "-.")
	if s == "" {
		return fallback
	}
	// Limit length to keep filenames cross-platform safe.
	if runes := []rune(s); len(runes) > 64 {
		s = string(runes[:64])
	}
	return s
}

func formatContentDispositionAttachment(utf8Name string) string {
	var ascii strings.Builder
	for _, r := range utf8Name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	fallback := ascii.String()
	if fallback == "" || strings.Trim(fallback, "._") == "" {
		fallback = "dataset-export.zip"
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, url.PathEscape(utf8Name))
}
