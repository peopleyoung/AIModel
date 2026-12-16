package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type annotationPublishFixture struct {
	scope       assetTestScope
	h           Handler
	svc         *service.AssetTransferService
	store       *assetstore.Store
	assetID     pgtype.UUID
	srcVersion  pgtype.UUID
	srcFiles    []db.AssetFile
	srcReceipts map[string]db.AssetObjectReceipt
	imageBytes  int64
	spec        annotation.SpecPayload
}

func makeSyntheticPNG(t *testing.T, w, h int, seed byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: seed + byte(x), G: seed + byte(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func newAnnotationPublishFixture(t *testing.T, imageCount int) *annotationPublishFixture {
	t.Helper()
	scope := newAssetTestScope(t)
	for _, table := range []string{"annotation_review_event", "annotation_task_item", "annotation_task", "annotation_spec"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", scope.ws)
	}

	store, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "annotation-assets"))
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

	ctx := context.Background()
	ws := parseUUID(scope.ws)

	fileInputs := make([]service.AssetFileInput, 0, imageCount)
	payloads := make(map[string][]byte, imageCount)
	var totalImageBytes int64
	for i := 0; i < imageCount; i++ {
		rel := fmt.Sprintf("images/img_%03d.png", i+1)
		data := makeSyntheticPNG(t, 64, 48, byte(i+1))
		sum := sha256.Sum256(data)
		sz := int64(len(data))
		totalImageBytes += sz
		payloads[rel] = data
		fileInputs = append(fileInputs, service.AssetFileInput{
			RelativePath: rel,
			Role:         "data",
			SizeBytes:    &sz,
			SHA256:       hex.EncodeToString(sum[:]),
			ContentType:  "image/png",
		})
	}

	record := scope.create(t, "PCB Inspection Dataset", service.AssetVersionInput{
		Label:         "v1-raw",
		SourceSummary: "synthetic source images",
		Metadata:      service.AssetMetadata{Format: "images"},
		Files:         fileInputs,
	})
	assetID := record.Asset.ID
	srcVersionID := record.Version.ID

	srcFiles, err := service.ListAllAssetFiles(ctx, h.Queries, ws, assetID, srcVersionID)
	if err != nil || len(srcFiles) != imageCount {
		t.Fatalf("list source files: got %d err=%v", len(srcFiles), err)
	}

	srcReceipts := make(map[string]db.AssetObjectReceipt, len(srcFiles))
	for _, f := range srcFiles {
		data := payloads[f.RelativePath]
		key := fmt.Sprintf("assets/%s/%s/%s/%s", scope.ws, uuidToString(assetID), uuidToString(srcVersionID), uuidToString(f.ID))
		stored, err := svc.StoreBytes(ctx, key, data)
		if err != nil {
			t.Fatalf("store source image %s: %v", f.RelativePath, err)
		}
		rec, err := h.Queries.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{
			ID:          pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID: ws,
			AssetID:     assetID,
			VersionID:   srcVersionID,
			FileID:      f.ID,
			StoreID:     stored.StoreID,
			ObjectKey:   stored.Key,
			SizeBytes:   stored.Size,
			Sha256:      stored.SHA256,
		})
		if err != nil {
			t.Fatalf("create source receipt %s: %v", f.RelativePath, err)
		}
		if err := h.Queries.VerifyAssetFile(ctx, db.VerifyAssetFileParams{
			WorkspaceID: ws,
			ID:          f.ID,
			SizeBytes:   pgtype.Int8{Int64: stored.Size, Valid: true},
			Sha256:      pgtype.Text{String: stored.SHA256, Valid: true},
		}); err != nil {
			t.Fatalf("verify source file %s: %v", f.RelativePath, err)
		}
		if err := h.Queries.UpdateAssetFileDimensions(ctx, db.UpdateAssetFileDimensionsParams{
			WorkspaceID: ws,
			AssetID:     assetID,
			VersionID:   srcVersionID,
			ID:          f.ID,
			MediaWidth:  pgtype.Int4{Int32: 64, Valid: true},
			MediaHeight: pgtype.Int4{Int32: 48, Valid: true},
		}); err != nil {
			t.Fatalf("set source file dimensions %s: %v", f.RelativePath, err)
		}
		srcReceipts[uuidToString(f.ID)] = rec
	}

	vRow, err := h.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: srcVersionID})
	if err != nil {
		t.Fatalf("get source version: %v", err)
	}
	vRow, err = service.RefreshAssetManifest(ctx, h.Queries, vRow)
	if err != nil || vRow.VerificationStatus != "verified" || !vRow.ManifestDigest.Valid {
		t.Fatalf("refresh source manifest: status=%s err=%v", vRow.VerificationStatus, err)
	}
	var published service.AssetVersionResponse
	testutil.Call(t, h.PublishAssetVersion, scope.request(
		"POST", "/publish", scope.owner, map[string]any{"revision": vRow.Revision},
		"assetId", uuidToString(assetID), "versionId", uuidToString(srcVersionID),
	)).Want(200).JSON(&published)

	spec := annotation.SpecPayload{
		SpecVersion:   "v1",
		Instructions:  "Box defects",
		GeometryTypes: []string{annotation.GeomBBox},
		Labels: []annotation.LabelDefinition{
			{ID: "scratch", Name: "Scratch", Color: "#ff4444"},
		},
		AllowEmpty: true,
	}

	return &annotationPublishFixture{
		scope:       scope,
		h:           h,
		svc:         svc,
		store:       store,
		assetID:     assetID,
		srcVersion:  srcVersionID,
		srcFiles:    srcFiles,
		srcReceipts: srcReceipts,
		imageBytes:  totalImageBytes,
		spec:        spec,
	}
}

func (f *annotationPublishFixture) createApprovedTask(t *testing.T, title string) db.AnnotationTask {
	t.Helper()
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)
	ownerID := parseUUID(f.scope.owner)
	memberID := parseUUID(f.scope.member)

	labelsRaw, err := json.Marshal(f.spec.Labels)
	if err != nil {
		t.Fatal(err)
	}
	specRow, err := f.h.Queries.UpsertAnnotationSpec(ctx, db.UpsertAnnotationSpecParams{
		ID:            pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:   ws,
		AssetID:       f.assetID,
		VersionID:     f.srcVersion,
		SpecVersion:   f.spec.SpecVersion,
		Instructions:  f.spec.Instructions,
		GeometryTypes: f.spec.GeometryTypes,
		Labels:        labelsRaw,
		AllowEmpty:    f.spec.AllowEmpty,
		CreatedBy:     ownerID,
	})
	if err != nil {
		t.Fatalf("upsert annotation spec: %v", err)
	}

	specSnapshot, err := json.Marshal(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.h.Queries.CreateAnnotationTask(ctx, db.CreateAnnotationTaskParams{
		ID:              pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:     ws,
		AssetID:         f.assetID,
		VersionID:       f.srcVersion,
		SpecID:          specRow.ID,
		Title:           title,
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
		t.Fatalf("create annotation task: %v", err)
	}

	box := [4]float64{4, 6, 20, 15}
	marksRaw, err := json.Marshal([]annotation.Mark{{
		ID:      "m1",
		LabelID: "scratch",
		Type:    annotation.GeomBBox,
		BBox:    &box,
		Area:    300,
		Origin:  annotation.OriginHuman,
	}})
	if err != nil {
		t.Fatal(err)
	}

	for idx, sf := range f.srcFiles {
		item, err := f.h.Queries.CreateAnnotationTaskItem(ctx, db.CreateAnnotationTaskItemParams{
			ID:           pgtype.UUID{Bytes: uuid.New(), Valid: true},
			WorkspaceID:  ws,
			TaskID:       task.ID,
			VersionID:    f.srcVersion,
			AssetFileID:  sf.ID,
			Ordinal:      int32(idx),
			RelativePath: sf.RelativePath,
			ImageWidth:   64,
			ImageHeight:  48,
		})
		if err != nil {
			t.Fatalf("create task item %s: %v", sf.RelativePath, err)
		}
		if _, err := f.h.Queries.UpdateAnnotationTaskItemMarks(ctx, db.UpdateAnnotationTaskItemMarksParams{
			WorkspaceID: ws,
			TaskID:      task.ID,
			ID:          item.ID,
			Status:      "submitted",
			IsNegative:  false,
			Marks:       marksRaw,
			UpdatedBy:   memberID,
			Revision:    item.Revision,
		}); err != nil {
			t.Fatalf("update task item marks: %v", err)
		}
		if _, err := f.h.Queries.ReviewAnnotationTaskItem(ctx, db.ReviewAnnotationTaskItemParams{
			WorkspaceID: ws,
			TaskID:      task.ID,
			ID:          item.ID,
			Status:      "approved",
			ReviewNote:  "looks good",
			ReviewedBy:  ownerID,
		}); err != nil {
			t.Fatalf("review task item: %v", err)
		}
	}

	task, err = f.h.Queries.UpdateAnnotationTaskState(ctx, db.UpdateAnnotationTaskStateParams{
		WorkspaceID:    ws,
		ID:             task.ID,
		Status:         "approved",
		TotalItems:     int32(len(f.srcFiles)),
		CompletedItems: int32(len(f.srcFiles)),
		ApprovedItems:  int32(len(f.srcFiles)),
		Revision:       task.Revision,
	})
	if err != nil {
		t.Fatalf("mark task approved: %v", err)
	}
	return task
}

func TestPublishAnnotatedVersionSharedReceiptsQuotaAndBackup(t *testing.T) {
	f := newAnnotationPublishFixture(t, 2)
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)

	usageBefore, err := f.h.Queries.AssetStorageUsage(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	if usageBefore.ReservedBytes != f.imageBytes {
		t.Fatalf("initial reserved_bytes = %d, want %d", usageBefore.ReservedBytes, f.imageBytes)
	}

	publishOnce := func(taskTitle, versionLabel string) (pgtype.UUID, int64) {
		t.Helper()
		task := f.createApprovedTask(t, taskTitle)
		var resp struct {
			VersionID          string `json:"version_id"`
			VersionLabel       string `json:"version_label"`
			PublicationStatus  string `json:"publication_status"`
			VerificationStatus string `json:"verification_status"`
			ReviewStatus       string `json:"review_status"`
			ManifestDigest     string `json:"manifest_digest"`
		}
		testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
			"POST", "/publish-version", f.scope.owner,
			map[string]any{"version_label": versionLabel},
			"taskId", uuidToString(task.ID),
		)).Want(201).JSON(&resp)

		if resp.PublicationStatus != "published" || resp.VerificationStatus != "verified" || resp.ReviewStatus != "approved" || len(resp.ManifestDigest) != 64 {
			t.Fatalf("unexpected publish response: %+v", resp)
		}

		pubVersionID := parseUUID(resp.VersionID)
		pubFiles, err := service.ListAllAssetFiles(ctx, f.h.Queries, ws, f.assetID, pubVersionID)
		if err != nil {
			t.Fatal(err)
		}
		pubReceipts, err := f.h.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{
			WorkspaceID: ws, AssetID: f.assetID, VersionID: pubVersionID,
		})
		if err != nil {
			t.Fatal(err)
		}
		recByFile := make(map[string]db.AssetObjectReceipt, len(pubReceipts))
		for _, r := range pubReceipts {
			recByFile[uuidToString(r.FileID)] = r
		}

		srcKeyByPath := make(map[string]string, len(f.srcFiles))
		for _, sf := range f.srcFiles {
			srcKeyByPath[sf.RelativePath] = f.srcReceipts[uuidToString(sf.ID)].ObjectKey
		}

		var artifactBytes int64
		matchedImages := 0
		for _, pf := range pubFiles {
			r, ok := recByFile[uuidToString(pf.ID)]
			if !ok {
				t.Fatalf("published file %s missing active receipt", pf.RelativePath)
			}
			if pf.VerificationStatus != "verified" {
				t.Fatalf("published file %s verification_status = %q, want verified", pf.RelativePath, pf.VerificationStatus)
			}
			if expectedKey, isSrc := srcKeyByPath[pf.RelativePath]; isSrc {
				matchedImages++
				if r.StoreID != f.store.ID() || r.ObjectKey != expectedKey {
					t.Fatalf("source image %s receipt = (%s,%s), want (%s,%s)", pf.RelativePath, r.StoreID, r.ObjectKey, f.store.ID(), expectedKey)
				}
			} else {
				artifactBytes += r.SizeBytes
			}
		}
		if matchedImages != len(f.srcFiles) {
			t.Fatalf("matched %d source images, want %d", matchedImages, len(f.srcFiles))
		}
		if artifactBytes == 0 {
			t.Fatal("expected non-zero exported annotation artifact bytes")
		}
		return pubVersionID, artifactBytes
	}

	// Publish twice from the same source version to verify zero-copy receipt sharing.
	_, artBytes1 := publishOnce("Pass 1", "v1-labeled-a")
	usageAfter1, err := f.h.Queries.AssetStorageUsage(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	if want := f.imageBytes + artBytes1; usageAfter1.ReservedBytes != want {
		t.Fatalf("reserved_bytes after 1st publish = %d, want %d (images=%d + artifacts=%d)", usageAfter1.ReservedBytes, want, f.imageBytes, artBytes1)
	}

	_, artBytes2 := publishOnce("Pass 2", "v1-labeled-b")
	usageAfter2, err := f.h.Queries.AssetStorageUsage(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	if want := f.imageBytes + artBytes1 + artBytes2; usageAfter2.ReservedBytes != want {
		t.Fatalf("reserved_bytes after 2nd publish = %d, want %d", usageAfter2.ReservedBytes, want)
	}

	// Pre-registered cleanup intents for both successful publishes must be settled.
	if pending := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE workspace_id=$1 AND state<>'complete'", f.scope.ws); pending != 0 {
		t.Fatalf("expected 0 pending cleanup intents after successful publishes, got %d", pending)
	}

	// Backup listing must deduplicate shared (store_id, object_key) entries.
	backupObjs, err := f.h.Queries.ListAssetBackupObjects(ctx, db.ListAssetBackupObjectsParams{StoreID: f.store.ID()})
	if err != nil {
		t.Fatal(err)
	}
	seenKeys := make(map[string]int, len(backupObjs))
	for _, r := range backupObjs {
		seenKeys[r.ObjectKey]++
		if seenKeys[r.ObjectKey] > 1 {
			t.Fatalf("backup listed duplicate object_key %s", r.ObjectKey)
		}
	}
	// 2 unique source images + 3 annotation artifacts per publish (coco, label_map, review_receipt) = 8 unique objects.
	if len(backupObjs) != 2+3+3 {
		t.Fatalf("backup object count = %d, want 8", len(backupObjs))
	}
}

func TestSharedReceiptGCRetentionAndWorkspaceDelete(t *testing.T) {
	f := newAnnotationPublishFixture(t, 1)
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)

	task := f.createApprovedTask(t, "GC Retention")
	testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
		"POST", "/publish-version", f.scope.owner,
		map[string]any{"version_label": "v1-gc-check"},
		"taskId", uuidToString(task.ID),
	)).Want(201)

	srcFile := f.srcFiles[0]
	srcRec := f.srcReceipts[uuidToString(srcFile.ID)]

	// Detach the source receipt (as if a draft dropped it) and schedule cleanup now.
	dbfx.Exec(t, "UPDATE asset_object_receipt SET detached_at=now() WHERE id=$1", uuidToString(srcRec.ID))
	if err := f.h.Queries.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{
		ID:          srcRec.ID,
		WorkspaceID: ws,
		StoreID:     srcRec.StoreID,
		ObjectKey:   srcRec.ObjectKey,
		NotBefore:   pgtype.Timestamptz{Time: time.Now().Add(-time.Minute), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}

	// Sweep must see the object is still in use by the published version and keep it intact.
	completed, err := f.svc.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if completed != 0 {
		t.Fatalf("sweep completed %d intents while shared object was still referenced", completed)
	}
	rc, err := f.store.Open(ctx, srcRec.ObjectKey, nil)
	if err != nil {
		t.Fatalf("shared object was deleted while still referenced: %v", err)
	}
	rc.Close()

	// Deleting the workspace queues one cleanup intent per receipt (including duplicates for
	// the shared object). All intents must complete cleanly once due.
	if err := f.h.Queries.DeleteWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE workspace_id=$1 AND object_key=$2 AND state='pending'", f.scope.ws, srcRec.ObjectKey); n < 2 {
		t.Fatalf("expected >=2 cleanup intents for shared object after workspace delete, got %d", n)
	}
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET not_before=now()-interval '1 minute' WHERE workspace_id=$1 AND state='pending'", f.scope.ws)
	if _, err := f.svc.Sweep(ctx); err != nil {
		t.Fatalf("sweep after workspace delete failed: %v", err)
	}
	if pending := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE workspace_id=$1 AND state<>'complete'", f.scope.ws); pending != 0 {
		t.Fatalf("expected all cleanup intents to complete after workspace delete, %d remaining", pending)
	}
	if rc, err := f.store.Open(ctx, srcRec.ObjectKey, nil); err == nil {
		rc.Close()
		t.Fatal("shared object still exists in store after workspace cleanup completed")
	}
}

func TestPublishAnnotatedVersionFailedCommitReclaimsOrphanArtifacts(t *testing.T) {
	f := newAnnotationPublishFixture(t, 1)
	ctx := context.Background()

	task1 := f.createApprovedTask(t, "First")
	testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
		"POST", "/publish-version", f.scope.owner,
		map[string]any{"version_label": "v-collision"},
		"taskId", uuidToString(task1.ID),
	)).Want(201)

	// Second publish collides on version_label inside the DB transaction after StoreBytes has written artifacts.
	task2 := f.createApprovedTask(t, "Second")
	testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
		"POST", "/publish-version", f.scope.owner,
		map[string]any{"version_label": "v-collision"},
		"taskId", uuidToString(task2.ID),
	)).Want(409)

	// The 3 exported artifacts (coco.json, label_map.json, review_receipt.json) must have pending cleanup intents.
	if pending := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE workspace_id=$1 AND state='pending'", f.scope.ws); pending != 3 {
		t.Fatalf("expected 3 pending orphan cleanup intents after failed publish, got %d", pending)
	}
	var orphanKey string
	dbfx.QueryRow(t, "SELECT object_key FROM asset_cleanup_intent WHERE workspace_id=$1 AND state='pending' LIMIT 1", f.scope.ws).Scan(&orphanKey)
	if rc, err := f.store.Open(ctx, orphanKey, nil); err != nil {
		t.Fatalf("expected orphan artifact %s to exist before sweep: %v", orphanKey, err)
	} else {
		rc.Close()
	}

	// Fast-forward not_before and sweep: orphans must be reclaimed.
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET not_before=now()-interval '1 minute' WHERE workspace_id=$1 AND state='pending'", f.scope.ws)
	completed, err := f.svc.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep orphan artifacts: %v", err)
	}
	if completed != 3 {
		t.Fatalf("swept %d orphan intents, want 3", completed)
	}
	if rc, err := f.store.Open(ctx, orphanKey, nil); err == nil {
		rc.Close()
		t.Fatalf("orphan artifact %s still exists after sweep", orphanKey)
	}
}

func TestPublishAnnotatedVersionPaginatesBeyondPageLimit(t *testing.T) {
	origLimit := service.AssetFileScanPageLimit
	service.AssetFileScanPageLimit = 2
	t.Cleanup(func() { service.AssetFileScanPageLimit = origLimit })

	f := newAnnotationPublishFixture(t, 5)
	ctx := context.Background()
	ws := parseUUID(f.scope.ws)

	task := f.createApprovedTask(t, "Multi-page")
	var resp struct {
		VersionID          string `json:"version_id"`
		VerificationStatus string `json:"verification_status"`
		ManifestDigest     string `json:"manifest_digest"`
	}
	testutil.Call(t, f.h.PublishAnnotatedVersion, f.scope.request(
		"POST", "/publish-version", f.scope.owner,
		map[string]any{"version_label": "v-multipage"},
		"taskId", uuidToString(task.ID),
	)).Want(201).JSON(&resp)

	if resp.VerificationStatus != "verified" || len(resp.ManifestDigest) != 64 {
		t.Fatalf("unexpected multipage publish response: %+v", resp)
	}
	pubFiles, err := service.ListAllAssetFiles(ctx, f.h.Queries, ws, f.assetID, parseUUID(resp.VersionID))
	if err != nil {
		t.Fatal(err)
	}
	// 5 source images + 3 annotation artifacts.
	if len(pubFiles) != 8 {
		t.Fatalf("published version file count = %d, want 8", len(pubFiles))
	}
}
