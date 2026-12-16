package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func publishSegmentationAnnotatedVersion(t *testing.T, f *annotationPublishFixture) pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)
	ownerID := parseUUID(f.scope.owner)
	memberID := parseUUID(f.scope.member)

	spec := annotation.SpecPayload{
		SpecVersion:   "v1",
		Instructions:  "Annotate defects",
		GeometryTypes: []string{annotation.GeomBBox, annotation.GeomPolygon, annotation.GeomMask},
		Labels: []annotation.LabelDefinition{
			{ID: "copper", Name: "露铜", Color: "#ff4444"},
			{ID: "stain", Name: "Stain & Oil", Color: "#33aa55"},
		},
		AllowEmpty: true,
	}
	labelsRaw, _ := json.Marshal(spec.Labels)
	specRow, err := f.h.Queries.UpsertAnnotationSpec(ctx, db.UpsertAnnotationSpecParams{
		ID:            pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:   ws,
		AssetID:       f.assetID,
		VersionID:     f.srcVersion,
		SpecVersion:   spec.SpecVersion,
		Instructions:  spec.Instructions,
		GeometryTypes: spec.GeometryTypes,
		Labels:        labelsRaw,
		AllowEmpty:    true,
		CreatedBy:     ownerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	specSnapshot, _ := json.Marshal(spec)
	task, err := f.h.Queries.CreateAnnotationTask(ctx, db.CreateAnnotationTaskParams{
		ID:              pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:     ws,
		AssetID:         f.assetID,
		VersionID:       f.srcVersion,
		SpecID:          specRow.ID,
		Title:           "Seg export task",
		AnnotatorID:     memberID,
		ReviewerID:      ownerID,
		Status:          "approved",
		SpecSnapshot:    specSnapshot,
		ProposedFileIds: []pgtype.UUID{},
		TotalItems:      int32(len(f.srcFiles)),
		CreatedBy:       ownerID,
		CreatedByType:   "member",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Build a donut mask (64x48) so YOLO-seg exercises contour extraction + hole warning.
	w, h := 64, 48
	grid := make([]bool, w*h)
	for y := 8; y <= 36; y++ {
		for x := 10; x <= 42; x++ {
			grid[y*w+x] = true
		}
	}
	for y := 16; y <= 26; y++ {
		for x := 20; x <= 30; x++ {
			grid[y*w+x] = false
		}
	}
	var runs []int
	curVal := false
	curLen := 0
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			v := grid[y*w+x]
			if v == curVal {
				curLen++
			} else {
				runs = append(runs, curLen)
				curVal = v
				curLen = 1
			}
		}
	}
	runs = append(runs, curLen)
	rleStr := annotation.EncodeCocoRLE(runs)

	box1 := [4]float64{2, 4, 14, 12}
	boxMask := [4]float64{10, 8, 33, 29}
	img0Marks, _ := json.Marshal([]annotation.Mark{
		{ID: "m1", LabelID: "copper", Type: annotation.GeomBBox, BBox: &box1, Area: 168, Origin: annotation.OriginHuman},
		{
			ID: "m2", LabelID: "stain", Type: annotation.GeomPolygon,
			Polygons: [][][2]float64{{{4, 30}, {18, 30}, {18, 44}, {4, 44}}},
			BBox:     &[4]float64{4, 30, 14, 14}, Area: 196, Origin: annotation.OriginHuman,
		},
		{
			ID: "m3", LabelID: "copper", Type: annotation.GeomMask,
			BBox: &boxMask, Area: 800, Origin: annotation.OriginHuman,
			Mask: &annotation.MaskData{Encoding: "coco_rle", Size: [2]int{h, w}, Counts: rleStr},
		},
	})

	for idx, sf := range f.srcFiles {
		item, err := f.h.Queries.CreateAnnotationTaskItem(ctx, db.CreateAnnotationTaskItemParams{
			ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, TaskID: task.ID,
			VersionID: f.srcVersion, AssetFileID: sf.ID, Ordinal: int32(idx),
			RelativePath: sf.RelativePath, ImageWidth: int32(w), ImageHeight: int32(h),
		})
		if err != nil {
			t.Fatal(err)
		}
		isNeg := idx > 0
		marks := []byte("[]")
		if idx == 0 {
			marks = img0Marks
		}
		if _, err := f.h.Queries.UpdateAnnotationTaskItemMarks(ctx, db.UpdateAnnotationTaskItemMarksParams{
			WorkspaceID: ws, TaskID: task.ID, ID: item.ID, Status: "submitted",
			IsNegative: isNeg, Marks: marks, UpdatedBy: memberID, Revision: item.Revision,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.h.Queries.ReviewAnnotationTaskItem(ctx, db.ReviewAnnotationTaskItemParams{
			WorkspaceID: ws, TaskID: task.ID, ID: item.ID, Status: "approved",
			ReviewNote: "ok", ReviewedBy: ownerID,
		}); err != nil {
			t.Fatal(err)
		}
	}

	task, err = f.h.Queries.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID: ws, ID: task.ID, Status: "approved",
		TotalItems: int32(len(f.srcFiles)), CompletedItems: int32(len(f.srcFiles)), ApprovedItems: int32(len(f.srcFiles)),
		Revision: task.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}

	var resp struct {
		VersionID string `json:"version_id"`
	}
	testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
		"POST", "/publish-version", f.scope.owner,
		map[string]any{"version_label": "v2-seg"},
		"taskId", uuidToString(task.ID),
	)).Want(201).JSON(&resp)
	return parseUUID(resp.VersionID)
}

func readZipEntries(t *testing.T, body []byte) map[string]struct {
	data   []byte
	method uint16
} {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("invalid zip archive: %v", err)
	}
	out := make(map[string]struct {
		data   []byte
		method uint16
	}, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		out[f.Name] = struct {
			data   []byte
			method uint16
		}{data: b, method: f.Method}
	}
	return out
}

func TestDatasetExportAllFormatsAndManifest(t *testing.T) {
	f := newAnnotationPublishFixture(t, 2)
	pubVersionID := publishSegmentationAnnotatedVersion(t, f)
	aID := uuidToString(f.assetID)
	srcVID := uuidToString(f.srcVersion)
	pubVID := uuidToString(pubVersionID)

	// Source raw version has no annotations/coco.json -> dataset_export.available == false.
	var srcDetail service.AssetDetail
	testutil.Call(t, f.h.GetAsset, f.scope.request("GET", "/asset", f.scope.member, nil, "assetId", aID, "versionId", srcVID)).Want(200).JSON(&srcDetail)
	if srcDetail.DatasetExport.Available || len(srcDetail.DatasetExport.Formats) != 0 {
		t.Fatalf("raw version should not advertise dataset_export: %+v", srcDetail.DatasetExport)
	}

	// Published segmentation version advertises all 4 formats.
	var pubDetail service.AssetDetail
	testutil.Call(t, f.h.GetAsset, f.scope.request("GET", "/asset", f.scope.member, nil, "assetId", aID, "versionId", pubVID)).Want(200).JSON(&pubDetail)
	if !pubDetail.DatasetExport.Available || len(pubDetail.DatasetExport.Formats) != 4 {
		t.Fatalf("expected 4 export formats for segmentation version, got %+v", pubDetail.DatasetExport)
	}

	// Record expected source image SHA-256 digests.
	srcSHA := map[string]string{}
	for _, sf := range f.srcFiles {
		srcSHA[sf.RelativePath] = f.srcReceipts[uuidToString(sf.ID)].Sha256
	}

	mintAndFetch := func(format string, includeImages bool) (*testutil.Response, string) {
		t.Helper()
		var grant struct {
			DownloadPath string `json:"download_path"`
			URL          string `json:"url"`
			Filename     string `json:"filename"`
		}
		testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
			"POST", "/dataset-export/download", f.scope.member,
			map[string]any{"format": format, "include_images": includeImages},
			"assetId", aID, "versionId", pubVID,
		)).Want(200).JSON(&grant)
		if grant.DownloadPath == "" || grant.DownloadPath != grant.URL || !strings.HasSuffix(grant.Filename, "-"+format+".zip") {
			t.Fatalf("unexpected grant payload: %+v", grant)
		}
		u, err := url.Parse(grant.DownloadPath)
		if err != nil {
			t.Fatal(err)
		}
		// HEAD check returns headers and empty body.
		headReq := testutil.WithURLParams(
			testutil.JSONRequest("HEAD", grant.DownloadPath, nil),
			"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
		)
		headResp := testutil.Call(t, f.h.DownloadDatasetExportWithCapability, headReq).Want(200)
		if headResp.Body.Len() != 0 || headResp.Header().Get("Content-Type") != "application/zip" {
			t.Fatalf("invalid HEAD response for %s: len=%d ct=%q", format, headResp.Body.Len(), headResp.Header().Get("Content-Type"))
		}
		// GET streams full ZIP.
		getReq := testutil.WithURLParams(
			testutil.JSONRequest("GET", u.RequestURI(), nil),
			"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
		)
		return testutil.Call(t, f.h.DownloadDatasetExportWithCapability, getReq).Want(200), grant.Filename
	}

	// 1. COCO with images
	resp, _ := mintAndFetch("coco", true)
	if !strings.Contains(resp.Header().Get("Content-Disposition"), "filename*=UTF-8''") {
		t.Fatalf("missing RFC 5987 Content-Disposition: %q", resp.Header().Get("Content-Disposition"))
	}
	entries := readZipEntries(t, resp.Body.Bytes())
	for _, want := range []string{"MANIFEST.json", "annotations/instances.json", "annotations/label_map.json", "annotations/review_receipt.json", "images/images/img_001.png", "images/images/img_002.png"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("COCO zip missing entry %q", want)
		}
	}
	for _, sf := range f.srcFiles {
		e := entries["images/"+sf.RelativePath]
		if e.method != zip.Store {
			t.Fatalf("COCO image %s method=%d, want Store", sf.RelativePath, e.method)
		}
		sum := sha256.Sum256(e.data)
		if hex.EncodeToString(sum[:]) != srcSHA[sf.RelativePath] {
			t.Fatalf("COCO image %s sha256 mismatch", sf.RelativePath)
		}
	}

	// 2. VOC with images (no mask PNGs!)
	resp, _ = mintAndFetch("voc", true)
	entries = readZipEntries(t, resp.Body.Bytes())
	for name := range entries {
		if strings.HasSuffix(name, "_mask.png") || strings.Contains(name, "SegmentationClass") {
			t.Fatalf("VOC export must not include mask PNGs, found %q", name)
		}
	}
	for _, want := range []string{"MANIFEST.json", "Annotations/images/img_001.xml", "Annotations/images/img_002.xml", "ImageSets/Main/default.txt", "labels.txt", "JPEGImages/images/img_001.png", "JPEGImages/images/img_002.png"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("VOC zip missing entry %q", want)
		}
	}
	if !strings.Contains(string(entries["Annotations/images/img_001.xml"].data), "<name>露铜</name>") {
		t.Fatalf("VOC xml missing label name:\n%s", string(entries["Annotations/images/img_001.xml"].data))
	}
	if strings.Contains(string(entries["Annotations/images/img_002.xml"].data), "<object>") {
		t.Fatalf("VOC negative xml should have no <object>:\n%s", string(entries["Annotations/images/img_002.xml"].data))
	}

	// 3. YOLO detection without images
	resp, _ = mintAndFetch("yolo", false)
	entries = readZipEntries(t, resp.Body.Bytes())
	for name := range entries {
		if strings.HasPrefix(name, "images/") {
			t.Fatalf("include_images=false should not include %q", name)
		}
	}
	for _, want := range []string{"MANIFEST.json", "labels/images/img_001.txt", "labels/images/img_002.txt", "data.yaml", "classes.txt"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("YOLO zip missing entry %q", want)
		}
	}
	if len(entries["labels/images/img_002.txt"].data) != 0 {
		t.Fatalf("YOLO negative label should be empty, got %q", string(entries["labels/images/img_002.txt"].data))
	}

	// 4. YOLO-seg with images (verifies contour extraction + hole warning in MANIFEST.json)
	resp, _ = mintAndFetch("yolo_seg", true)
	entries = readZipEntries(t, resp.Body.Bytes())
	segLines := strings.Split(strings.TrimSpace(string(entries["labels/images/img_001.txt"].data)), "\n")
	if len(segLines) != 3 {
		t.Fatalf("expected 3 YOLO-seg lines (bbox, polygon, mask), got %d:\n%s", len(segLines), string(entries["labels/images/img_001.txt"].data))
	}
	var manifest struct {
		Format           string                     `json:"format"`
		ConverterVersion string                     `json:"converter_version"`
		ImageCount       int                        `json:"image_count"`
		AnnotationCount  int                        `json:"annotation_count"`
		IncludeImages    bool                       `json:"include_images"`
		Warnings         []annotation.ExportWarning `json:"warnings"`
	}
	if err := json.Unmarshal(entries["MANIFEST.json"].data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Format != "yolo_seg" || manifest.ConverterVersion != annotation.ConverterVersion || manifest.ImageCount != 2 || manifest.AnnotationCount != 3 || !manifest.IncludeImages {
		t.Fatalf("unexpected MANIFEST.json: %+v", manifest)
	}
	if len(manifest.Warnings) != 1 || manifest.Warnings[0].Code != "mask_holes_omitted" {
		t.Fatalf("expected mask_holes_omitted warning in MANIFEST.json, got %+v", manifest.Warnings)
	}
}

func TestDatasetExportSecurityAndPreflightErrors(t *testing.T) {
	f := newAnnotationPublishFixture(t, 1)
	pubVersionID := publishSegmentationAnnotatedVersion(t, f)
	aID := uuidToString(f.assetID)
	srcVID := uuidToString(f.srcVersion)
	pubVID := uuidToString(pubVersionID)

	// Invalid format -> 400
	testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
		"POST", "/download", f.scope.member,
		map[string]any{"format": "tfrecord"},
		"assetId", aID, "versionId", pubVID,
	)).Want(400)

	// Version without annotations/coco.json -> 409
	testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
		"POST", "/download", f.scope.member,
		map[string]any{"format": "coco"},
		"assetId", aID, "versionId", srcVID,
	)).Want(409)

	// Machine credentials rejected (human-only)
	for _, src := range []string{"task_token", "cloud_pat"} {
		req := f.scope.request("POST", "/download", f.scope.owner, map[string]any{"format": "coco"}, "assetId", aID, "versionId", pubVID)
		req.Header.Set("X-Actor-Source", src)
		testutil.Call(t, f.h.MintDatasetExportDownload, req).Want(403)
	}

	// Mint valid grant, then test tampering, expiry, extra query param, and revoked membership.
	var grant struct {
		DownloadPath string `json:"download_path"`
	}
	testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
		"POST", "/download", f.scope.member,
		map[string]any{"format": "coco", "include_images": false},
		"assetId", aID, "versionId", pubVID,
	)).Want(200).JSON(&grant)

	// Tampered format in query -> 403
	tampered := strings.Replace(grant.DownloadPath, "format=coco", "format=yolo", 1)
	testutil.Call(t, f.h.DownloadDatasetExportWithCapability, testutil.WithURLParams(
		testutil.JSONRequest("GET", tampered, nil),
		"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
	)).Want(403)

	// Extra query param -> 403
	testutil.Call(t, f.h.DownloadDatasetExportWithCapability, testutil.WithURLParams(
		testutil.JSONRequest("GET", grant.DownloadPath+"&extra=1", nil),
		"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
	)).Want(403)

	// Expired signature -> 403
	expiredExp := time.Now().Add(-time.Minute).Unix()
	expiredSig := datasetExportSignature(f.scope.ws, aID, pubVID, "coco", false, f.scope.member, expiredExp)
	expiredURL := fmt.Sprintf("/signed-content?actor=%s&exp=%d&format=coco&include_images=0&sig=%s", f.scope.member, expiredExp, expiredSig)
	testutil.Call(t, f.h.DownloadDatasetExportWithCapability, testutil.WithURLParams(
		testutil.JSONRequest("GET", expiredURL, nil),
		"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
	)).Want(403)

	// Revoked workspace member redeeming otherwise valid grant -> 404
	dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", f.scope.ws, f.scope.member)
	testutil.Call(t, f.h.DownloadDatasetExportWithCapability, testutil.WithURLParams(
		testutil.JSONRequest("GET", grant.DownloadPath, nil),
		"id", f.scope.ws, "assetId", aID, "versionId", pubVID,
	)).Want(404)
}

func TestDatasetExportStemConflictReturns409ForVOCAndYOLO(t *testing.T) {
	f := newAnnotationPublishFixture(t, 1)
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)

	// Create a version containing a coco.json with two colliding stems (dir/dup.jpg and dir/dup.png).
	cocoDoc := map[string]any{
		"info": map[string]any{"version": "v1"},
		"images": []any{
			map[string]any{"id": 1, "file_name": "dir/dup.jpg", "width": 64, "height": 48},
			map[string]any{"id": 2, "file_name": "dir/dup.png", "width": 64, "height": 48},
		},
		"categories":  []any{map[string]any{"id": 1, "name": "defect"}},
		"annotations": []any{},
	}
	cocoRaw, _ := json.Marshal(cocoDoc)
	vID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := f.h.Queries.CreateAssetVersion(ctx, db.CreateAssetVersionParams{
		ID: vID, WorkspaceID: ws, AssetID: f.assetID, Label: "v-stem-conflict",
		Metadata: []byte(`{"format":"coco"}`), SourceSummary: "stem conflict test", CreatedBy: parseUUID(f.scope.owner),
	}); err != nil {
		t.Fatal(err)
	}
	cocoFID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	key := fmt.Sprintf("assets/%s/%s/%s/%s", f.scope.ws, uuidToString(f.assetID), uuidToString(vID), uuidToString(cocoFID))
	stored, err := f.svc.StoreBytes(ctx, key, cocoRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.h.Queries.CreateAssetFile(ctx, db.CreateAssetFileParams{
		ID: cocoFID, WorkspaceID: ws, AssetID: f.assetID, VersionID: vID,
		RelativePath: "annotations/coco.json", Role: "annotation",
		SizeBytes: pgtype.Int8{Int64: stored.Size, Valid: true}, Sha256: pgtype.Text{String: stored.SHA256, Valid: true},
		ContentType: "application/json",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.Queries.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: ws, AssetID: f.assetID, VersionID: vID,
		FileID: cocoFID, StoreID: stored.StoreID, ObjectKey: stored.Key, SizeBytes: stored.Size, Sha256: stored.SHA256,
	}); err != nil {
		t.Fatal(err)
	}

	aID := uuidToString(f.assetID)
	vIDStr := uuidToString(vID)

	// COCO is unaffected by stem collisions (include_images=false).
	testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
		"POST", "/download", f.scope.member,
		map[string]any{"format": "coco", "include_images": false},
		"assetId", aID, "versionId", vIDStr,
	)).Want(200)

	// VOC, YOLO, YOLO-seg return 409 with structured conflicts list.
	for _, format := range []string{"voc", "yolo", "yolo_seg"} {
		var body struct {
			Error     string                    `json:"error"`
			Conflicts []annotation.StemConflict `json:"conflicts"`
		}
		testutil.Call(t, f.h.MintDatasetExportDownload, f.scope.request(
			"POST", "/download", f.scope.member,
			map[string]any{"format": format, "include_images": false},
			"assetId", aID, "versionId", vIDStr,
		)).Want(409).JSON(&body)
		if len(body.Conflicts) != 1 || body.Conflicts[0].Stem != "dir/dup" {
			t.Fatalf("format %s expected dir/dup conflict, got %+v", format, body)
		}
	}
}
