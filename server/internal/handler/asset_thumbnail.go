package handler

import (
	"bytes"
	"container/list"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	thumbnailMaxSourceBytes  = 50 << 20    // 50 MiB
	thumbnailMaxSourcePixels = 40_000_000  // 40 megapixels
	thumbnailCacheMaxBytes   = 64 << 20    // 64 MiB in-memory LRU
	thumbnailJPEGQuality     = 82
	thumbnailMaxConcurrency  = 4
)

var (
	thumbnailDecodeSem = make(chan struct{}, thumbnailMaxConcurrency)
	globalThumbCache   = newThumbnailLRU(thumbnailCacheMaxBytes)
)

type thumbCacheEntry struct {
	key  string
	data []byte
}

type thumbnailLRU struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	order    *list.List
	items    map[string]*list.Element
}

func newThumbnailLRU(maxBytes int64) *thumbnailLRU {
	return &thumbnailLRU{
		maxBytes: maxBytes,
		order:    list.New(),
		items:    make(map[string]*list.Element),
	}
}

func (c *thumbnailLRU) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*thumbCacheEntry).data, true
}

func (c *thumbnailLRU) put(key string, data []byte) {
	size := int64(len(data))
	if size == 0 || size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		entry := el.Value.(*thumbCacheEntry)
		c.curBytes -= int64(len(entry.data))
		entry.data = data
		c.curBytes += size
		c.order.MoveToFront(el)
	} else {
		el := c.order.PushFront(&thumbCacheEntry{key: key, data: data})
		c.items[key] = el
		c.curBytes += size
	}
	for c.curBytes > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		entry := back.Value.(*thumbCacheEntry)
		c.order.Remove(back)
		delete(c.items, entry.key)
		c.curBytes -= int64(len(entry.data))
	}
}

func parseThumbnailWidth(raw string) (int, bool) {
	if raw == "" {
		return 256, true
	}
	switch raw {
	case "128":
		return 128, true
	case "256":
		return 256, true
	case "512":
		return 512, true
	default:
		return 0, false
	}
}

func isThumbnailSupportedImage(contentType, relativePath string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "image/jpeg", "image/jpg", "image/png", "image/webp":
		return true
	case "", "application/octet-stream":
		switch strings.ToLower(path.Ext(relativePath)) {
		case ".jpg", ".jpeg", ".png", ".webp":
			return true
		}
	}
	return false
}

func etagMatches(headerVal, etag string) bool {
	if headerVal == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		if tag == "*" || tag == etag {
			return true
		}
	}
	return false
}

func renderJPEGThumbnail(raw []byte, maxEdge int) ([]byte, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("cannot decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > thumbnailMaxSourcePixels {
		return nil, http.StatusUnprocessableEntity, errors.New("image dimensions exceed 40 megapixel thumbnail limit")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("cannot decode image: %w", err)
	}

	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	dstW, dstH := srcW, srcH
	if srcW > maxEdge || srcH > maxEdge {
		if srcW >= srcH {
			dstW = maxEdge
			dstH = max(1, int(int64(srcH)*int64(maxEdge)/int64(srcW)))
		} else {
			dstH = maxEdge
			dstW = max(1, int(int64(srcW)*int64(maxEdge)/int64(srcH)))
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	if dstW == srcW && dstH == srcH {
		draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Over)
	} else {
		// Scale onto a temporary NRGBA/RGBA first if source might be transparent, or composite directly.
		scaled := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), src, bounds, draw.Src, nil)
		draw.Draw(dst, dst.Bounds(), scaled, image.Point{}, draw.Over)
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: thumbnailJPEGQuality}); err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("cannot encode thumbnail: %w", err)
	}
	return buf.Bytes(), http.StatusOK, nil
}

// GetAssetFileThumbnail returns an on-the-fly resized JPEG thumbnail for an image asset file.
// Thumbnails are cached only in memory (process-wide LRU) and in the browser via immutable ETag.
func (h *Handler) GetAssetFileThumbnail(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := h.assetAccess(w, r, false, false)
	if !ok {
		return
	}
	svc := h.assetTransfers(w)
	if svc == nil || svc.Bytes == nil {
		return
	}
	width, ok := parseThumbnailWidth(r.URL.Query().Get("w"))
	if !ok {
		writeError(w, http.StatusBadRequest, "w must be 128, 256, or 512")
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
	fileID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "fileId"), "file_id")
	if !ok {
		return
	}
	file, err := h.Queries.GetAssetFile(r.Context(), db.GetAssetFileParams{
		WorkspaceID: ws, AssetID: a.ID, VersionID: versionID, ID: fileID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "asset file not found")
			return
		}
		assetAPIError(w, err)
		return
	}
	if !isThumbnailSupportedImage(file.ContentType, file.RelativePath) {
		writeError(w, http.StatusUnsupportedMediaType, "thumbnails are only supported for JPEG, PNG, and WebP images")
		return
	}
	receipt, err := h.Queries.GetActiveAssetObjectReceipt(r.Context(), db.GetActiveAssetObjectReceiptParams{
		WorkspaceID: ws, AssetID: a.ID, VersionID: versionID, FileID: fileID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "managed file object not found")
			return
		}
		assetAPIError(w, err)
		return
	}
	if !file.SizeBytes.Valid || !file.Sha256.Valid || file.SizeBytes.Int64 != receipt.SizeBytes || file.Sha256.String != receipt.Sha256 {
		writeError(w, http.StatusConflict, "file receipt does not match verified declaration")
		return
	}
	if receipt.SizeBytes > thumbnailMaxSourceBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "source image exceeds 50 MiB thumbnail limit")
		return
	}

	etag := fmt.Sprintf("\"%s-w%d\"", receipt.Sha256, width)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	cacheKey := receipt.Sha256 + ":" + strconv.Itoa(width)
	thumbBytes, hit := globalThumbCache.get(cacheKey)
	if !hit {
		select {
		case thumbnailDecodeSem <- struct{}{}:
			defer func() { <-thumbnailDecodeSem }()
		case <-r.Context().Done():
			return
		}
		// Re-check cache after acquiring semaphore in case a concurrent request populated it.
		if cached, ok := globalThumbCache.get(cacheKey); ok {
			thumbBytes = cached
		} else {
			rc, err := svc.OpenBytes(r.Context(), receipt.ObjectKey)
			if err != nil {
				writeError(w, http.StatusNotFound, "image bytes unavailable")
				return
			}
			raw, readErr := io.ReadAll(io.LimitReader(rc, thumbnailMaxSourceBytes+1))
			_ = rc.Close()
			if readErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to read image bytes")
				return
			}
			if int64(len(raw)) > thumbnailMaxSourceBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "source image exceeds 50 MiB thumbnail limit")
				return
			}
			encoded, status, renderErr := renderJPEGThumbnail(raw, width)
			if renderErr != nil {
				writeError(w, status, renderErr.Error())
				return
			}
			globalThumbCache.put(cacheKey, encoded)
			thumbBytes = encoded
		}
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(thumbBytes)))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(thumbBytes)
}
