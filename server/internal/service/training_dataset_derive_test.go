package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestTrainingDatasetCOCOListGetPreflightAndProposal(t *testing.T) {
	svc, fixture := newTrainingDerivationFixture(t, "detection")
	ctx := context.Background()
	ws, asset, source := fixture.asset.WorkspaceID, fixture.asset.ID, fixture.source.ID
	items, err := svc.ListDatasets(ctx, ws, pgtype.UUID{}, pgtype.UUID{}, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("list datasets = %+v, %v", items, err)
	}
	item, _, err := svc.GetDataset(ctx, ws, pgtype.UUID{}, asset, source)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []TrainingDatasetView{items[0], item} {
		if view.Eligible || view.Format != "coco" || !slices.Equal(view.BlockingReasons, []string{"format_not_yolo"}) {
			t.Fatalf("COCO eligibility = %+v", view)
		}
	}
	recipe := trainingDerivationRecipe(source, "yolo_detect", .5, .5)
	_, err = svc.Preflight(ctx, ws, pgtype.UUID{}, recipe)
	requireTrainingDerivationReason(t, err, "format_not_yolo")
	_, err = svc.ProposeJob(ctx, ws, fixture.asset.OwnerID, pgtype.UUID{}, "member", TrainingProposalInput{Recipe: recipe})
	requireTrainingDerivationReason(t, err, "format_not_yolo")
	if fixture.committed {
		t.Fatal("ineligible dataset proposal committed a transaction")
	}
}

func TestDeriveYOLODatasetPersistsTrainableVersionWithoutModifyingSource(t *testing.T) {
	for _, task := range []string{"detection", "segmentation"} {
		t.Run(task, func(t *testing.T) {
			ctx := context.Background()
			svc, fixture := newTrainingDerivationFixture(t, task)
			source := fixture.source
			source.Metadata = slices.Clone(source.Metadata)
			sourceFiles := slices.Clone(fixture.files[source.ID])
			sourceReceipts := slices.Clone(fixture.receipts[source.ID])
			item, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, source.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantTask, _ := NormalizeTrainingTaskType(task)
			if !fixture.committed || !item.Eligible || item.VersionID == source.ID || item.AssetID != source.AssetID ||
				item.PublicationStatus != source.PublicationStatus || item.VerificationStatus != source.VerificationStatus ||
				item.ReviewStatus != source.ReviewStatus || item.Format != "yolo" || item.TaskType != wantTask ||
				!slices.Equal(item.Classes, []string{"first", "second"}) || item.SampleCount != 2 {
				t.Fatalf("derived dataset = %+v", item)
			}
			if !reflect.DeepEqual(source, fixture.source) || !slices.Equal(sourceFiles, fixture.files[source.ID]) ||
				!slices.Equal(sourceReceipts, fixture.receipts[source.ID]) {
				t.Fatal("source records were modified")
			}
			if fixture.relation.SourceVersionID != source.ID || fixture.relation.VersionID != item.VersionID ||
				fixture.relation.Kind != "derived_from" || len(fixture.cleanup) != 0 {
				t.Fatalf("lineage=%+v pending cleanup=%v", fixture.relation, fixture.cleanup)
			}
			var metadata AssetMetadata
			if err := json.Unmarshal(fixture.derived.Metadata, &metadata); err != nil || metadata.SourceVersionID != source.ID.String() || metadata.Framework != "ultralytics" {
				t.Fatalf("derived metadata = %+v, %v", metadata, err)
			}
			receipts := fixture.receipts[item.VersionID]
			files := fixture.files[item.VersionID]
			digest, verified, err := assetManifest("dataset", fixture.derived.Metadata, files, receipts)
			if err != nil || !verified || digest != item.ManifestDigest || len(files) != 4 || len(receipts) != 4 {
				t.Fatalf("derived manifest digest=%s verified=%t files=%v receipts=%v err=%v", digest, verified, files, receipts, err)
			}
			for i, file := range files {
				receipt := receipts[i]
				data, err := svc.readVerifiedTrainingObject(ctx, receipt, 1024)
				if err != nil {
					t.Fatal(err)
				}
				switch file.RelativePath {
				case "images/a.jpg", "images/negative.jpg":
					original := "source/" + strings.TrimPrefix(file.RelativePath, "images/")
					if receipt.ObjectKey != original || string(data) != original || file.Role != "image" {
						t.Fatalf("image %s receipt=%+v bytes=%q", file.RelativePath, receipt, data)
					}
				case "labels/negative.txt":
					if len(data) != 0 || file.Role != "label" {
						t.Fatalf("negative label = %q, role=%q", data, file.Role)
					}
				case "labels/a.txt":
					lines := strings.Split(strings.TrimSpace(string(data)), "\n")
					fields := 5
					if task == "segmentation" {
						fields = 9
					}
					if len(lines) != 2 || !strings.HasPrefix(lines[0], "0 ") || !strings.HasPrefix(lines[1], "1 ") ||
						len(strings.Fields(lines[0])) != fields || len(strings.Fields(lines[1])) != fields || file.Role != "label" {
						t.Fatalf("training label = %q, role=%q", data, file.Role)
					}
				default:
					t.Fatalf("unexpected derived path %q", file.RelativePath)
				}
			}
			for _, receipt := range sourceReceipts {
				r, err := svc.Transfers.OpenBytes(ctx, receipt.ObjectKey)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.Copy(io.Discard, r)
				_ = r.Close()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := svc.readVerifiedTrainingObject(ctx, receipt, 4096); err != nil {
					t.Fatalf("source object changed: %v", err)
				}
			}

			// Extra evidence remains part of the full asset digest, even though
			// it is not passed to the worker.
			fixture.addFile(t, item.VersionID, "annotations/provenance.json", "annotation", []byte("{}"))
			fixture.setDigest(t, &fixture.derived)
			recipe := trainingDerivationRecipe(item.VersionID, wantTask, .5, .5)
			preview, err := svc.Preflight(ctx, source.WorkspaceID, pgtype.UUID{}, recipe)
			if err != nil || len(preview.Manifest.Files) != 4 || preview.DatasetManifestDigest != fixture.derived.ManifestDigest.String ||
				!strings.Contains(preview.Manifest.DataYAML, "val: images/val") {
				t.Fatalf("derived preflight = %+v, %v", preview, err)
			}
			for _, file := range preview.Manifest.Files {
				if strings.HasPrefix(file.RelativePath, "annotations/") {
					t.Fatalf("non-training file in worker manifest: %+v", file)
				}
			}
			token := "worker-manifest-test-token"
			fixture.job = db.TrainingJob{
				ID: dbid.NewV7(), WorkspaceID: source.WorkspaceID, Status: "running",
				DatasetAssetID: item.AssetID, DatasetVersionID: item.VersionID,
				DatasetManifestDigest:   preview.DatasetManifestDigest,
				ExecutionTokenHash:      trainingTokenHash(token),
				ExecutionTokenExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
				Recipe:                  recipe,
				Result:                  []byte(fmt.Sprintf(`{"split_manifest_digest":%q}`, preview.Manifest.SplitManifestDigest)),
			}
			workerManifest, err := svc.DatasetManifest(ctx, source.WorkspaceID, fixture.job.ID, token)
			if err != nil || len(workerManifest.Files) != 4 || workerManifest.ManifestDigest != preview.DatasetManifestDigest || workerManifest.SplitManifestDigest != preview.Manifest.SplitManifestDigest {
				t.Fatalf("worker dataset manifest = %+v, %v", workerManifest, err)
			}
			workerRoles := map[string]int{}
			for _, file := range workerManifest.Files {
				workerRoles[file.Role]++
				if strings.HasPrefix(file.RelativePath, "annotations/") {
					t.Fatalf("annotation evidence reached worker manifest: %+v", file)
				}
			}
			if workerRoles["image"] != 2 || workerRoles["label"] != 2 {
				t.Fatalf("worker manifest roles = %v", workerRoles)
			}
			_, err = svc.Preflight(ctx, source.WorkspaceID, pgtype.UUID{}, trainingDerivationRecipe(item.VersionID, wantTask, .8, .2))
			requireTrainingDerivationReason(t, err, "split_empty")
			fixture.receipts[item.VersionID] = fixture.receipts[item.VersionID][:4]
			_, err = svc.Preflight(ctx, source.WorkspaceID, pgtype.UUID{}, recipe)
			requireTrainingDerivationReason(t, err, "manifest_invalid")
		})
	}
}

func TestDeriveYOLODatasetConvertsManagedPNGMask(t *testing.T) {
	ctx := context.Background()
	svc, fixture := newTrainingDerivationFixture(t, "segmentation")
	var maskPNG bytes.Buffer
	mask := image.NewRGBA(image.Rect(0, 0, 100, 100))
	draw.Draw(mask, image.Rect(30, 40, 52, 62), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	if err := png.Encode(&maskPNG, mask); err != nil {
		t.Fatal(err)
	}
	maskKey := "annotation-masks/" + fixture.asset.WorkspaceID.String() + "/item202-mask.png"
	maskReceipt, err := fixture.store.StoreBytes(ctx, maskKey, maskPNG.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	maskDigest := sha256.Sum256(maskPNG.Bytes())
	coco := fmt.Sprintf(`{
		"images":[{"id":1,"file_name":"a.jpg","width":100,"height":100},{"id":2,"file_name":"negative.jpg","width":100,"height":100}],
		"categories":[{"id":91,"name":"mask class"},{"id":12,"name":"other"}],
		"annotations":[{"id":1,"image_id":1,"category_id":91,"bbox":[5,6,8,9],"segmentation":{"size":[100,100],"object_key":%q,"sha256":%q}}]
	}`, maskReceipt.Key, hex.EncodeToString(maskDigest[:]))
	removeTrainingDerivationFile(t, fixture, fixture.source.ID, "annotations/coco.json")
	fixture.addFileWithObjectKey(t, fixture.source.ID, "annotations/coco.json", "annotation", "source/"+fixture.source.ID.String()+"/coco-mask.json", []byte(coco))
	fixture.setDigest(t, &fixture.source)

	derived, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range fixture.files[derived.VersionID] {
		if file.RelativePath != "labels/a.txt" {
			continue
		}
		label, err := svc.readVerifiedTrainingObject(ctx, fixture.receipts[derived.VersionID][i], 1024)
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(label))
		if len(fields) != 9 || fields[0] != "1" || !strings.HasPrefix(string(label), "1 0.300000 0.400000") {
			t.Fatalf("PNG mask label did not use mask contour or sorted category index: %q", label)
		}
		return
	}
	t.Fatal("derived PNG mask label not found")
}

func TestDeriveYOLODatasetAcceptsLegacyDataRoleImages(t *testing.T) {
	ctx := context.Background()
	svc, fixture := newTrainingDerivationFixture(t, "detection")
	for i := range fixture.files[fixture.source.ID] {
		if strings.HasSuffix(fixture.files[fixture.source.ID][i].RelativePath, ".jpg") {
			fixture.files[fixture.source.ID][i].Role = "data"
			fixture.files[fixture.source.ID][i].ContentType = "image/jpeg"
		}
	}
	fixture.setDigest(t, &fixture.source)

	derived, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
	if err != nil {
		t.Fatal(err)
	}
	roles := make(map[string]string, len(fixture.files[derived.VersionID]))
	for _, file := range fixture.files[derived.VersionID] {
		roles[file.RelativePath] = file.Role
	}
	for _, path := range []string{"images/a.jpg", "images/negative.jpg"} {
		if roles[path] != "image" {
			t.Errorf("derived legacy image %q role = %q, want image", path, roles[path])
		}
	}
	for _, path := range []string{"labels/a.txt", "labels/negative.txt"} {
		if roles[path] != "label" {
			t.Errorf("derived label %q role = %q, want label", path, roles[path])
		}
	}

	preview, err := svc.Preflight(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, trainingDerivationRecipe(derived.VersionID, "yolo_detect", .5, .5))
	if err != nil || len(preview.Manifest.Files) != 4 {
		t.Fatalf("legacy data-role source preflight = %+v, %v", preview, err)
	}
}

func TestDeriveYOLODatasetRejectsNonImageSourceRoles(t *testing.T) {
	for _, role := range []string{"annotation", "receipt", "label"} {
		t.Run(role, func(t *testing.T) {
			svc, fixture := newTrainingDerivationFixture(t, "detection")
			for i := range fixture.files[fixture.source.ID] {
				if fixture.files[fixture.source.ID][i].RelativePath == "a.jpg" {
					fixture.files[fixture.source.ID][i].Role = role
					break
				}
			}
			fixture.setDigest(t, &fixture.source)

			_, err := svc.DeriveYOLODataset(context.Background(), fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
			requireTrainingDerivationReason(t, err, "source_image_missing")
			if fixture.committed {
				t.Fatal("non-image source role committed a transaction")
			}
		})
	}
}

func TestDeriveYOLODatasetNormalizesImagesPrefix(t *testing.T) {
	ctx := context.Background()
	svc, fixture := newTrainingDerivationFixture(t, "detection")
	removeTrainingDerivationFile(t, fixture, fixture.source.ID, "a.jpg")
	fixture.addFileWithObjectKey(t, fixture.source.ID, "images/a.jpg", "image", "source/"+fixture.source.ID.String()+"/prefixed-a.jpg", []byte("source/a.jpg"))
	replaceTrainingDerivationCOCO(t, fixture, `{
		"images":[{"id":1,"file_name":"images/a.jpg","width":100,"height":100},{"id":2,"file_name":"negative.jpg","width":100,"height":100}],
		"categories":[{"id":91,"name":"second"},{"id":12,"name":"first"}],
		"annotations":[{"id":1,"image_id":1,"category_id":12,"bbox":[8,8,12,12]}]
	}`)

	derived, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]bool, len(fixture.files[derived.VersionID]))
	for _, file := range fixture.files[derived.VersionID] {
		paths[file.RelativePath] = true
	}
	for _, want := range []string{"images/a.jpg", "labels/a.txt", "images/negative.jpg", "labels/negative.txt"} {
		if !paths[want] {
			t.Errorf("derived path %q missing from %v", want, paths)
		}
	}
	if paths["images/images/a.jpg"] || paths["labels/images/a.txt"] {
		t.Fatalf("derived paths retained the source images prefix: %v", paths)
	}
}

func TestDeriveYOLODatasetRejectsNormalizedImagePathConflicts(t *testing.T) {
	t.Run("root and images-prefixed path collide", func(t *testing.T) {
		ctx := context.Background()
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		fixture.addFileWithObjectKey(t, fixture.source.ID, "images/a.jpg", "image", "source/"+fixture.source.ID.String()+"/duplicate-a.jpg", []byte("duplicate image"))
		replaceTrainingDerivationCOCO(t, fixture, `{
			"images":[{"id":1,"file_name":"a.jpg","width":100,"height":100},{"id":2,"file_name":"images/a.jpg","width":100,"height":100},{"id":3,"file_name":"negative.jpg","width":100,"height":100}],
			"categories":[{"id":12,"name":"first"}],"annotations":[]
		}`)
		_, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		requireTrainingDerivationReason(t, err, "source_image_invalid")
		if fixture.committed {
			t.Fatal("conflicting normalized image paths committed a transaction")
		}
	})

	t.Run("internal images path segment is rejected", func(t *testing.T) {
		ctx := context.Background()
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		replaceTrainingDerivationCOCO(t, fixture, `{
			"images":[{"id":1,"file_name":"sub/images/a.jpg","width":100,"height":100},{"id":2,"file_name":"negative.jpg","width":100,"height":100}],
			"categories":[{"id":12,"name":"first"}],"annotations":[]
		}`)
		_, err := svc.DeriveYOLODataset(ctx, fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		requireTrainingDerivationReason(t, err, "source_image_invalid")
		if fixture.committed {
			t.Fatal("invalid internal images path committed a transaction")
		}
	})
}

func TestDeriveYOLODatasetRejectsUnavailableSourceAndProject(t *testing.T) {
	t.Run("cross-project access is forbidden", func(t *testing.T) {
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		_, err := svc.DeriveYOLODataset(context.Background(), fixture.asset.WorkspaceID, dbid.NewV7(), fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		if !errors.Is(err, ErrTrainingForbidden) || fixture.committed {
			t.Fatalf("cross-project derive error = %v, committed=%t", err, fixture.committed)
		}
	})

	t.Run("source is not approved", func(t *testing.T) {
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		fixture.source.ReviewStatus = "pending"
		_, err := svc.DeriveYOLODataset(context.Background(), fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		requireTrainingDerivationReason(t, err, "source_version_unavailable")
		if fixture.committed {
			t.Fatal("unapproved source committed a transaction")
		}
	})

	t.Run("source format is not COCO", func(t *testing.T) {
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		fixture.source.Metadata = []byte(`{"format":"yolo","task_type":"detection","classes":["first"]}`)
		_, err := svc.DeriveYOLODataset(context.Background(), fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		requireTrainingDerivationReason(t, err, "source_format_invalid")
		if fixture.committed {
			t.Fatal("non-COCO source committed a transaction")
		}
	})

	t.Run("archived dataset is rejected", func(t *testing.T) {
		svc, fixture := newTrainingDerivationFixture(t, "detection")
		fixture.asset.ArchivedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		_, err := svc.DeriveYOLODataset(context.Background(), fixture.asset.WorkspaceID, pgtype.UUID{}, fixture.asset.OwnerID, fixture.asset.ID, fixture.source.ID)
		requireTrainingDerivationReason(t, err, "source_dataset_invalid")
		if fixture.committed {
			t.Fatal("archived dataset committed a transaction")
		}
	})
}

func replaceTrainingDerivationCOCO(t *testing.T, fixture *trainingDerivationDB, raw string) {
	t.Helper()
	removeTrainingDerivationFile(t, fixture, fixture.source.ID, "annotations/coco.json")
	objectKey := "source/" + fixture.source.ID.String() + "/r1-replaced-coco.json"
	fixture.addFileWithObjectKey(t, fixture.source.ID, "annotations/coco.json", "annotation", objectKey, []byte(raw))
	fixture.setDigest(t, &fixture.source)
}

func removeTrainingDerivationFile(t *testing.T, fixture *trainingDerivationDB, version pgtype.UUID, relativePath string) {
	t.Helper()
	files := fixture.files[version][:0]
	removed := map[pgtype.UUID]struct{}{}
	for _, file := range fixture.files[version] {
		if file.RelativePath == relativePath {
			removed[file.ID] = struct{}{}
			continue
		}
		files = append(files, file)
	}
	receipts := fixture.receipts[version][:0]
	for _, receipt := range fixture.receipts[version] {
		if _, ok := removed[receipt.FileID]; !ok {
			receipts = append(receipts, receipt)
		}
	}
	if len(removed) != 1 {
		t.Fatalf("removed %d fixture files at %q, want 1", len(removed), relativePath)
	}
	fixture.files[version], fixture.receipts[version] = files, receipts
}

func requireTrainingDerivationReason(t *testing.T, err error, want string) {
	t.Helper()
	payload, ok := TrainingDatasetIneligiblePayload(err)
	reasons, valid := payload["reasons"].([]TrainingPreflightReason)
	if !ok || !valid || payload["code"] != "dataset_ineligible" || !slices.ContainsFunc(reasons, func(r TrainingPreflightReason) bool { return r.Code == want }) {
		t.Fatalf("error = %v, payload = %+v, want reason %q", err, payload, want)
	}
}

func trainingDerivationRecipe(version pgtype.UUID, task string, train, val float64) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"framework":"ultralytics","task_type":%q,"model_spec":"yolo11n","dataset_version_id":%q,"split":{"train":%g,"val":%g,"test":0,"seed":7},"hyperparameters":{"epochs":1,"batch":1,"imgsz":320,"optimizer":"auto","seed":7},"resources":{"gpu_count":1,"timeout_seconds":3600}}`, task, version.String(), train, val))
}

// The fixture exercises the generated query bindings and real local object
// storage without accessing a shared database.
type trainingDerivationDB struct {
	store           *AssetTransferService
	asset           db.Asset
	source, derived db.AssetVersion
	files           map[pgtype.UUID][]db.AssetFile
	receipts        map[pgtype.UUID][]db.AssetObjectReceipt
	job             db.TrainingJob
	cleanup         map[pgtype.UUID]string
	relation        db.CreateAssetRelationParams
	committed       bool
}

func newTrainingDerivationFixture(t *testing.T, task string) (*TrainingService, *trainingDerivationDB) {
	t.Helper()
	store, err := assetstore.NewLocal(t.TempDir() + "/objects")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	transfers := &AssetTransferService{Bytes: store}
	ws, asset, version, actor := dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	f := &trainingDerivationDB{
		store: transfers,
		asset: db.Asset{ID: asset, WorkspaceID: ws, Kind: "dataset", Name: "COCO fixture", OwnerID: actor},
		source: db.AssetVersion{ID: version, WorkspaceID: ws, AssetID: asset, Label: "v1", Revision: 4,
			PublicationStatus: "published", VerificationStatus: "verified", ReviewStatus: "approved",
			Metadata: []byte(fmt.Sprintf(`{"format":" COCO ","task_type":%q,"classes":["first","second"]}`, task))},
		files: map[pgtype.UUID][]db.AssetFile{}, receipts: map[pgtype.UUID][]db.AssetObjectReceipt{}, cleanup: map[pgtype.UUID]string{},
	}
	f.addFile(t, version, "a.jpg", "image", []byte("source/a.jpg"))
	f.addFile(t, version, "negative.jpg", "image", []byte("source/negative.jpg"))
	f.addFile(t, version, "annotations/coco.json", "annotation", []byte(`{
		"images":[{"id":1,"file_name":"a.jpg","width":100,"height":100},{"id":2,"file_name":"negative.jpg","width":100,"height":100}],
		"categories":[{"id":91,"name":"second"},{"id":12,"name":"first"}],
		"annotations":[
			{"id":1,"image_id":1,"category_id":12,"bbox":[8,8,12,12],"segmentation":[[8,8,20,8,20,20,8,20]]},
			{"id":2,"image_id":1,"category_id":91,"bbox":[25,25,12,12],"segmentation":[[25,25,37,25,37,37,25,37]]}]
	}`))
	f.setDigest(t, &f.source)
	return &TrainingService{Queries: db.New(f), TxStarter: f, Store: store, Transfers: transfers}, f
}

func (f *trainingDerivationDB) addFile(t *testing.T, version pgtype.UUID, path, role string, data []byte) {
	f.addFileWithObjectKey(t, version, path, role, "source/"+path, data)
}

func (f *trainingDerivationDB) addFileWithObjectKey(t *testing.T, version pgtype.UUID, path, role, objectKey string, data []byte) {
	t.Helper()
	receipt, err := f.store.StoreBytes(context.Background(), objectKey, data)
	if err != nil {
		t.Fatal(err)
	}
	id := dbid.NewV7()
	f.files[version] = append(f.files[version], db.AssetFile{ID: id, WorkspaceID: f.asset.WorkspaceID, AssetID: f.asset.ID, VersionID: version,
		RelativePath: path, Role: role, SizeBytes: pgtype.Int8{Int64: receipt.Size, Valid: true}, Sha256: assetText(receipt.SHA256), VerificationStatus: "verified"})
	f.receipts[version] = append(f.receipts[version], db.AssetObjectReceipt{ID: dbid.NewV7(), WorkspaceID: f.asset.WorkspaceID, AssetID: f.asset.ID,
		VersionID: version, FileID: id, StoreID: receipt.StoreID, ObjectKey: receipt.Key, SizeBytes: receipt.Size, Sha256: receipt.SHA256})
}

func (f *trainingDerivationDB) setDigest(t *testing.T, v *db.AssetVersion) {
	t.Helper()
	digest, verified, err := assetManifest("dataset", v.Metadata, f.files[v.ID], f.receipts[v.ID])
	if !verified || err != nil {
		t.Fatalf("fixture manifest = %q, %t, %v", digest, verified, err)
	}
	v.ManifestDigest = assetText(digest)
}

type trainingDerivationTx struct {
	pgx.Tx
	*trainingDerivationDB
}

func (f *trainingDerivationDB) Begin(context.Context) (pgx.Tx, error) {
	return &trainingDerivationTx{trainingDerivationDB: f}, nil
}

func (tx *trainingDerivationTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return tx.trainingDerivationDB.Exec(ctx, sql, args...)
}

func (tx *trainingDerivationTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return tx.trainingDerivationDB.Query(ctx, sql, args...)
}

func (tx *trainingDerivationTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.trainingDerivationDB.QueryRow(ctx, sql, args...)
}

func (tx *trainingDerivationTx) Begin(context.Context) (pgx.Tx, error) {
	return nil, fmt.Errorf("nested transaction not expected")
}

func (tx *trainingDerivationTx) Commit(context.Context) error {
	tx.committed = true
	return nil
}

func (*trainingDerivationTx) Rollback(context.Context) error { return nil }

func trainingDerivationQueryName(sql string) string {
	line, _, _ := strings.Cut(sql, "\n")
	name, _, _ := strings.Cut(strings.TrimPrefix(line, "-- name: "), " ")
	return name
}

func (f *trainingDerivationDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	switch trainingDerivationQueryName(sql) {
	case "CreateAssetFile":
		id, version := args[0].(pgtype.UUID), args[3].(pgtype.UUID)
		if version != f.derived.ID {
			return pgconn.CommandTag{}, fmt.Errorf("attempted to write a file outside the derived version")
		}
		f.files[version] = append(f.files[version], db.AssetFile{ID: id, WorkspaceID: args[1].(pgtype.UUID), AssetID: args[2].(pgtype.UUID), VersionID: version,
			RelativePath: args[4].(string), Role: args[5].(string), SizeBytes: args[6].(pgtype.Int8), Sha256: args[7].(pgtype.Text), ContentType: args[8].(string), VerificationStatus: "pending"})
	case "VerifyAssetFile":
		for i := range f.files[f.derived.ID] {
			file := &f.files[f.derived.ID][i]
			if file.ID == args[1] && file.SizeBytes == args[2] && file.Sha256 == args[3] {
				file.VerificationStatus = "verified"
				return pgconn.NewCommandTag("UPDATE 1"), nil
			}
		}
		return pgconn.CommandTag{}, fmt.Errorf("attempted to verify a non-derived file or inconsistent evidence")
	case "ScheduleAssetCleanup":
		f.cleanup[args[0].(pgtype.UUID)] = args[3].(string)
	case "CompleteAssetCleanupIntents":
		count := 0
		for _, id := range args[1].([]pgtype.UUID) {
			if _, ok := f.cleanup[id]; ok {
				delete(f.cleanup, id)
				count++
			}
		}
		return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", count)), nil
	case "CreateAssetRelation":
		f.relation = db.CreateAssetRelationParams{ID: args[0].(pgtype.UUID), WorkspaceID: args[1].(pgtype.UUID), AssetID: args[2].(pgtype.UUID),
			VersionID: args[3].(pgtype.UUID), SourceVersionID: args[4].(pgtype.UUID), Kind: args[5].(string)}
	case "TouchAsset", "CreateAssetAudit":
	default:
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", trainingDerivationQueryName(sql))
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

type trainingDerivationRow struct {
	value any
	err   error
}

func (r trainingDerivationRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	value := reflect.ValueOf(r.value)
	if fields, ok := r.value.([]any); ok {
		if len(dest) != len(fields) {
			return fmt.Errorf("unexpected scalar scan arity %d", len(dest))
		}
		for i, pointer := range dest {
			target, field := reflect.ValueOf(pointer).Elem(), reflect.ValueOf(fields[i])
			if !field.IsValid() || target.Type() != field.Type() {
				return fmt.Errorf("unexpected scalar scan type for field %d: %T", i, fields[i])
			}
			target.Set(field)
		}
		return nil
	}
	if value.Kind() != reflect.Struct {
		return fmt.Errorf("unexpected scan value type %T", r.value)
	}
	if len(dest) != value.NumField() {
		return fmt.Errorf("unexpected scan arity for %T: %d", r.value, len(dest))
	}
	for i, pointer := range dest {
		target, field := reflect.ValueOf(pointer).Elem(), value.Field(i)
		if target.Type() != field.Type() {
			return fmt.Errorf("unexpected scan type for %T field %d: %s", r.value, i, target.Type())
		}
		target.Set(field)
	}
	return nil
}

type trainingDerivationRows struct {
	pgx.Rows
	values []any
	index  int
}

func (*trainingDerivationRows) Close()     {}
func (*trainingDerivationRows) Err() error { return nil }
func (r *trainingDerivationRows) Next() bool {
	r.index++
	return r.index <= len(r.values)
}
func (r *trainingDerivationRows) Scan(dest ...any) error {
	return (trainingDerivationRow{value: r.values[r.index-1]}).Scan(dest...)
}

func (f *trainingDerivationDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows := &trainingDerivationRows{}
	switch trainingDerivationQueryName(sql) {
	case "ListTrainingDatasetVersions":
		rows.values = append(rows.values, f.source)
		if f.derived.ID.Valid {
			rows.values = append(rows.values, f.derived)
		}
	case "ListAssetFiles", "ListTrainingDatasetFiles":
		for _, file := range f.files[args[2].(pgtype.UUID)] {
			rows.values = append(rows.values, file)
		}
	case "ListActiveAssetObjectReceipts":
		for _, receipt := range f.receipts[args[2].(pgtype.UUID)] {
			rows.values = append(rows.values, receipt)
		}
	case "ListTrainingWorkers":
	default:
		return nil, fmt.Errorf("unexpected query %s", trainingDerivationQueryName(sql))
	}
	return rows, nil
}

func (f *trainingDerivationDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name := trainingDerivationQueryName(sql)
	row := func(value any) pgx.Row { return trainingDerivationRow{value: value} }
	switch name {
	case "GetAsset", "LockAsset":
		return row(f.asset)
	case "GetAssetVersion", "GetTrainingDatasetVersion":
		switch args[len(args)-1] {
		case f.source.ID:
			return row(f.source)
		case f.derived.ID:
			return row(f.derived)
		default:
			return trainingDerivationRow{err: pgx.ErrNoRows}
		}
	case "GetTrainingJob":
		if f.job.ID.Valid && args[1] == f.job.ID {
			return row(f.job)
		}
		return trainingDerivationRow{err: pgx.ErrNoRows}
	case "LockWorkspaceForChatSessionCreate":
		return row([]any{f.asset.WorkspaceID})
	case "CreateAssetVersion":
		f.derived = db.AssetVersion{ID: args[0].(pgtype.UUID), WorkspaceID: args[1].(pgtype.UUID), AssetID: args[2].(pgtype.UUID),
			Label: args[3].(string), Metadata: args[4].([]byte), SourceSummary: args[5].(string), CreatedBy: args[6].(pgtype.UUID),
			Revision: 1, PublicationStatus: "draft", VerificationStatus: "pending", ReviewStatus: "unknown"}
		return row(f.derived)
	case "CreateAssetObjectReceipt":
		r := db.AssetObjectReceipt{ID: args[0].(pgtype.UUID), WorkspaceID: args[1].(pgtype.UUID), AssetID: args[2].(pgtype.UUID),
			VersionID: args[3].(pgtype.UUID), FileID: args[4].(pgtype.UUID), StoreID: args[5].(string), ObjectKey: args[6].(string),
			SizeBytes: args[7].(int64), Sha256: args[8].(string)}
		if r.VersionID != f.derived.ID {
			return trainingDerivationRow{err: fmt.Errorf("attempted to write a receipt outside the derived version")}
		}
		f.receipts[r.VersionID] = append(f.receipts[r.VersionID], r)
		return row(r)
	case "SetAssetManifestEvidence", "MarkAssetVersionPublishedApproved":
		if args[2] != f.derived.ID {
			return trainingDerivationRow{err: fmt.Errorf("attempted to update a non-derived version")}
		}
		if name == "MarkAssetVersionPublishedApproved" {
			f.derived.ManifestDigest = args[3].(pgtype.Text)
			f.derived.PublicationStatus, f.derived.VerificationStatus, f.derived.ReviewStatus = "published", "verified", "approved"
		} else {
			f.derived.VerificationStatus = args[3].(string)
			f.derived.ManifestDigest = args[4].(pgtype.Text)
		}
		return row(f.derived)
	default:
		return trainingDerivationRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}
