package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func makeBrowserTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8((x * 255) / max(1, w)), G: 120, B: uint8((y * 255) / max(1, h)), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makeBrowserTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			alpha := uint8(255)
			if x < w/2 {
				alpha = 0 // transparent half to exercise white-background compositing
			}
			img.Set(x, y, color.NRGBA{R: 40, G: 180, B: 90, A: alpha})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// makeMinimalPNGHeader creates a tiny valid PNG header claiming arbitrary (w, h)
// so we can test the 40MP DecodeConfig guard without allocating huge buffers.
func makeMinimalPNGHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestAssetFilesSummaryAndFilteredPagination(t *testing.T) {
	ctx := t.Context()
	scope := newAssetTestScope(t)
	store, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "browser-assets"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &service.AssetTransferService{
		Queries:   testHandler.Queries,
		TxStarter: testHandler.TxStarter,
		Bytes:     store,
		Policy:    service.DefaultAssetStoragePolicy(),
	}
	h := *testHandler
	h.AssetTransfers = svc

	wsID := parseUUID(scope.ws)
	userID := parseUUID(scope.owner)
	assetID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := h.Queries.CreateAsset(ctx, db.CreateAssetParams{
		ID: assetID, WorkspaceID: wsID, Kind: "dataset", Name: "Browser Dataset",
		Description: "PR2 summary and filter test", OwnerID: userID, Tags: []string{},
	}); err != nil {
		t.Fatalf("create asset: %v", err)
	}
	verID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := h.Queries.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
		ID: verID, WorkspaceID: wsID, AssetID: assetID, Label: "v1",
		Metadata: []byte(`{"format":"coco"}`), SourceSummary: "seed", CreatedBy: userID,
	}); err != nil {
		t.Fatalf("create version: %v", err)
	}

	type seedFile struct {
		path        string
		role        string
		contentType string
		data        []byte
		managed     bool
	}
	jpgData := makeBrowserTestJPEG(t, 400, 200)
	pngData := makeBrowserTestPNG(t, 120, 80)
	cocoData := []byte(`{"images":[],"annotations":[],"categories":[]}`)
	readmeData := []byte("dataset notes")

	seeds := []seedFile{
		{path: "images/train/a.jpg", role: "data", contentType: "image/jpeg", data: jpgData, managed: true},
		{path: "images/train/100%_sample.png", role: "data", contentType: "image/png", data: pngData, managed: true},
		{path: "images/val/b.jpg", role: "data", contentType: "image/jpeg", data: jpgData, managed: true},
		{path: "annotations/coco.json", role: "annotation", contentType: "application/json", data: cocoData, managed: true},
		{path: "notes/readme.txt", role: "metadata", contentType: "text/plain", data: readmeData, managed: false},
	}

	var expectedTotalBytes int64
	for _, s := range seeds {
		fid := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		sum := sha256.Sum256(s.data)
		shaHex := hex.EncodeToString(sum[:])
		size := int64(len(s.data))
		expectedTotalBytes += size
		if err := h.Queries.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID: fid, WorkspaceID: wsID, AssetID: assetID, VersionID: verID,
			RelativePath: s.path, Role: s.role,
			SizeBytes: pgtype.Int8{Int64: size, Valid: true},
			Sha256:    pgtype.Text{String: shaHex, Valid: true},
			ContentType: s.contentType,
		}); err != nil {
			t.Fatalf("create file %s: %v", s.path, err)
		}
		if s.managed {
			key := "assets/" + scope.ws + "/" + uuid.UUID(assetID.Bytes).String() + "/" + uuid.UUID(verID.Bytes).String() + "/" + uuid.UUID(fid.Bytes).String()
			rec, err := svc.StoreBytes(ctx, key, s.data)
			if err != nil {
				t.Fatalf("store bytes %s: %v", s.path, err)
			}
			if _, err := h.Queries.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
				ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: wsID,
				AssetID: assetID, VersionID: verID, FileID: fid,
				StoreID: rec.StoreID, ObjectKey: rec.Key, SizeBytes: rec.Size, Sha256: rec.SHA256,
			}); err != nil {
				t.Fatalf("create receipt %s: %v", s.path, err)
			}
			if err := h.Queries.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
				WorkspaceID: wsID, ID: fid,
				SizeBytes: pgtype.Int8{Int64: size, Valid: true},
				Sha256:    pgtype.Text{String: shaHex, Valid: true},
			}); err != nil {
				t.Fatalf("verify file %s: %v", s.path, err)
			}
		}
	}

	assetIDStr := uuid.UUID(assetID.Bytes).String()
	verIDStr := uuid.UUID(verID.Bytes).String()

	// 1. Summary endpoint
	req := scope.request(http.MethodGet, "/api/workspaces/"+scope.ws+"/assets/"+assetIDStr+"/versions/"+verIDStr+"/files/summary", scope.owner, nil, "assetId", assetIDStr, "versionId", verIDStr)
	var summary service.AssetFilesSummary
	testutil.Call(t, h.GetAssetFilesSummary, req).Want(http.StatusOK).JSON(&summary)
	if summary.TotalFiles != 5 || summary.TotalBytes != expectedTotalBytes || summary.ImageFiles != 3 || summary.AnnotationFiles != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(summary.ByRole) != 3 || len(summary.ByVerification) != 2 {
		t.Fatalf("unexpected buckets: role=%+v verification=%+v", summary.ByRole, summary.ByVerification)
	}

	// 2. Filtered list: role=data, limit=2, keyset pagination across 2 pages
	listFiles := func(rawQuery string) (int, service.AssetPage[service.AssetFileResponse]) {
		u := "/api/workspaces/" + scope.ws + "/assets/" + assetIDStr + "/versions/" + verIDStr + "/files"
		if rawQuery != "" {
			u += "?" + rawQuery
		}
		r := scope.request(http.MethodGet, u, scope.owner, nil, "assetId", assetIDStr, "versionId", verIDStr)
		w := httptest.NewRecorder()
		h.ListAssetFiles(w, r)
		var out service.AssetPage[service.AssetFileResponse]
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode files: %v", err)
			}
		}
		return w.Code, out
	}

	code, page1 := listFiles("role=data&limit=2")
	if code != http.StatusOK || len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 code=%d items=%d cursor=%q", code, len(page1.Items), page1.NextCursor)
	}
	if !page1.Items[0].Managed {
		t.Fatalf("expected managed=true on page1[0]")
	}
	code, page2 := listFiles("role=data&limit=2&cursor=" + page1.NextCursor)
	if code != http.StatusOK || len(page2.Items) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2 code=%d items=%d cursor=%q", code, len(page2.Items), page2.NextCursor)
	}

	// Changing filter while reusing cursor from previous filter must fail 400.
	code, _ = listFiles("role=annotation&cursor=" + page1.NextCursor)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on cursor scope mismatch, got %d", code)
	}

	// 3. path_prefix filter
	code, trainOnly := listFiles("path_prefix=images/train/")
	if code != http.StatusOK || len(trainOnly.Items) != 2 {
		t.Fatalf("path_prefix code=%d items=%d", code, len(trainOnly.Items))
	}

	// 4. q filter with SQL wildcard chars (% and _) properly escaped
	code, wildcardHit := listFiles("q=100%25_sample")
	if code != http.StatusOK || len(wildcardHit.Items) != 1 || wildcardHit.Items[0].RelativePath != "images/train/100%_sample.png" {
		t.Fatalf("escaped q filter failed: code=%d items=%+v", code, wildcardHit.Items)
	}
	code, wildcardMiss := listFiles("q=100Xsample")
	if code != http.StatusOK || len(wildcardMiss.Items) != 0 {
		t.Fatalf("expected 0 hits for 100Xsample, got code=%d items=%d", code, len(wildcardMiss.Items))
	}

	// 5. Invalid limit & unknown param
	if code, _ = listFiles("limit=201"); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for limit=201, got %d", code)
	}
	if code, _ = listFiles("unknown=1"); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown filter, got %d", code)
	}
}

func TestAssetFileThumbnailFormatsGuardsAndCache(t *testing.T) {
	ctx := t.Context()
	scope := newAssetTestScope(t)
	store, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "thumb-assets"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &service.AssetTransferService{
		Queries:   testHandler.Queries,
		TxStarter: testHandler.TxStarter,
		Bytes:     store,
		Policy:    service.DefaultAssetStoragePolicy(),
	}
	h := *testHandler
	h.AssetTransfers = svc

	wsID := parseUUID(scope.ws)
	userID := parseUUID(scope.owner)
	assetID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := h.Queries.CreateAsset(ctx, db.CreateAssetParams{
		ID: assetID, WorkspaceID: wsID, Kind: "dataset", Name: "Thumb Dataset",
		Description: "PR2 thumbnail test", OwnerID: userID, Tags: []string{},
	}); err != nil {
		t.Fatalf("create asset: %v", err)
	}
	verID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := h.Queries.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
		ID: verID, WorkspaceID: wsID, AssetID: assetID, Label: "v1",
		Metadata: []byte(`{}`), SourceSummary: "seed", CreatedBy: userID,
	}); err != nil {
		t.Fatalf("create version: %v", err)
	}

	storeFile := func(relPath, contentType string, data []byte) string {
		fid := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		sum := sha256.Sum256(data)
		shaHex := hex.EncodeToString(sum[:])
		size := int64(len(data))
		if err := h.Queries.CreateAssetFile(ctx, db.CreateAssetFileParams{
			ID: fid, WorkspaceID: wsID, AssetID: assetID, VersionID: verID,
			RelativePath: relPath, Role: "data",
			SizeBytes: pgtype.Int8{Int64: size, Valid: true},
			Sha256:    pgtype.Text{String: shaHex, Valid: true},
			ContentType: contentType,
		}); err != nil {
			t.Fatalf("create file %s: %v", relPath, err)
		}
		key := "assets/" + scope.ws + "/" + uuid.UUID(assetID.Bytes).String() + "/" + uuid.UUID(verID.Bytes).String() + "/" + uuid.UUID(fid.Bytes).String()
		rec, err := svc.StoreBytes(ctx, key, data)
		if err != nil {
			t.Fatalf("store bytes %s: %v", relPath, err)
		}
		if _, err := h.Queries.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: wsID,
			AssetID: assetID, VersionID: verID, FileID: fid,
			StoreID: rec.StoreID, ObjectKey: rec.Key, SizeBytes: rec.Size, Sha256: rec.SHA256,
		}); err != nil {
			t.Fatalf("create receipt %s: %v", relPath, err)
		}
		return uuid.UUID(fid.Bytes).String()
	}

	jpgID := storeFile("images/wide.jpg", "image/jpeg", makeBrowserTestJPEG(t, 600, 300))
	pngID := storeFile("images/small.png", "image/png", makeBrowserTestPNG(t, 80, 60))
	jsonID := storeFile("annotations/coco.json", "application/json", []byte(`{}`))

	assetIDStr := uuid.UUID(assetID.Bytes).String()
	verIDStr := uuid.UUID(verID.Bytes).String()

	callThumb := func(fileID, query, ifNoneMatch string) *httptest.ResponseRecorder {
		u := "/api/workspaces/" + scope.ws + "/assets/" + assetIDStr + "/versions/" + verIDStr + "/files/" + fileID + "/thumbnail"
		if query != "" {
			u += "?" + query
		}
		req := scope.request(http.MethodGet, u, scope.owner, nil, "assetId", assetIDStr, "versionId", verIDStr, "fileId", fileID)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		h.GetAssetFileThumbnail(rec, req)
		return rec
	}

	// 1. Downscale 600x300 JPEG to w=256 -> 256x128 JPEG with immutable cache headers & ETag
	rec := callThumb(jpgID, "w=256", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("jpg thumb status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control %q", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("missing ETag header")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || format != "jpeg" || cfg.Width != 256 || cfg.Height != 128 {
		t.Fatalf("unexpected resized thumb: err=%v format=%q %dx%d", err, format, cfg.Width, cfg.Height)
	}

	// 2. If-None-Match returns 304 Not Modified
	if rec304 := callThumb(jpgID, "w=256", etag); rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", rec304.Code)
	}

	// 3. Small transparent PNG (80x60) at w=512 is NOT upscaled and composites onto white
	recPNG := callThumb(pngID, "w=512", "")
	if recPNG.Code != http.StatusOK {
		t.Fatalf("png thumb status=%d body=%s", recPNG.Code, recPNG.Body.String())
	}
	imgPNG, err := jpeg.Decode(bytes.NewReader(recPNG.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode png thumb: %v", err)
	}
	if imgPNG.Bounds().Dx() != 80 || imgPNG.Bounds().Dy() != 60 {
		t.Fatalf("small image should not be upscaled, got %dx%d", imgPNG.Bounds().Dx(), imgPNG.Bounds().Dy())
	}
	r, g, b, _ := imgPNG.At(5, 5).RGBA()
	if r < 60000 || g < 60000 || b < 60000 {
		t.Fatalf("expected transparent region composited onto white, got rgb=(%d,%d,%d)", r, g, b)
	}

	// 4. Invalid width -> 400
	if badW := callThumb(jpgID, "w=300", ""); badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid width, got %d", badW.Code)
	}

	// 5. Non-image file -> 415
	if nonImg := callThumb(jsonID, "w=128", ""); nonImg.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for json file, got %d", nonImg.Code)
	}

	// 6. 40MP header guard -> 422 without allocating 40MP buffer
	_, status, err := renderJPEGThumbnail(makeMinimalPNGHeader(10000, 5000), 256)
	if err == nil || status != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for 50MP PNG header, got status=%d err=%v", status, err)
	}

	// 7. LRU eviction honors byte cap
	lru := newThumbnailLRU(10)
	lru.put("a", []byte("12345"))
	lru.put("b", []byte("67890"))
	if _, ok := lru.get("a"); !ok { // promote "a" so "b" is LRU
		t.Fatalf("expected cache hit for a")
	}
	lru.put("c", []byte("abcde")) // evicts "b"
	if _, ok := lru.get("b"); ok {
		t.Fatalf("expected b to be evicted")
	}
	if _, ok := lru.get("a"); !ok {
		t.Fatalf("expected a to remain cached")
	}
	if _, ok := lru.get("c"); !ok {
		t.Fatalf("expected c to be cached")
	}
}
