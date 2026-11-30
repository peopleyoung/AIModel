package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type assetTransferTest struct {
	scope       assetTestScope
	svc         *service.AssetTransferService
	store       *assetstore.Store
	dir         string
	record      service.AssetRecord
	declaration service.AssetVersionInput
	upload      service.AssetUploadState
	payload     string
}

func assetTestSpec(s string) assetstore.ObjectSpec {
	sum := sha256.Sum256([]byte(s))
	return assetstore.ObjectSpec{Size: int64(len(s)), SHA256: hex.EncodeToString(sum[:])}
}
func newAssetTransferTest(t *testing.T, payload string) *assetTransferTest {
	t.Helper()
	scope := newAssetTestScope(t)
	dir := t.TempDir() + "/private-assets"
	store, err := assetstore.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &service.AssetTransferService{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter, Bytes: store, Policy: service.DefaultAssetStoragePolicy()}
	spec := assetTestSpec(payload)
	declaration := service.AssetVersionInput{Label: "v1", SourceSummary: "synthetic test source", Metadata: service.AssetMetadata{Format: "json"}, Files: []service.AssetFileInput{{RelativePath: "data.json", Role: "data", SizeBytes: &spec.Size, SHA256: spec.SHA256}}}
	record := scope.create(t, "Managed test bytes", declaration)
	files, err := testHandler.Queries.ListAssetFiles(context.Background(), db.ListAssetFilesParams{WorkspaceID: parseUUID(scope.ws), AssetID: record.Asset.ID, VersionID: record.Version.ID, PageLimit: 100})
	if err != nil || len(files) != 1 {
		t.Fatalf("files %+v: %v", files, err)
	}
	upload, err := svc.Reserve(context.Background(), parseUUID(scope.ws), record.Asset.ID, record.Version.ID, parseUUID(scope.member), service.AssetUploadInput{ClientToken: uuid.NewString(), Revision: 1, FileID: uuidToString(files[0].ID)})
	if err != nil {
		t.Fatal(err)
	}
	return &assetTransferTest{scope, svc, store, dir, record, declaration, upload, payload}
}
func (f *assetTransferTest) initialize(t *testing.T) {
	t.Helper()
	out, err := f.svc.Initialize(context.Background(), parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.member))
	if err != nil {
		t.Fatal(err)
	}
	f.upload = out
}
func (f *assetTransferTest) part(t *testing.T) {
	t.Helper()
	err := f.svc.PutPart(context.Background(), parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.member), 1, assetTestSpec(f.payload), strings.NewReader(f.payload))
	if err != nil {
		t.Fatal(err)
	}
}
func (f *assetTransferTest) complete() (service.AssetUploadState, error) {
	return f.svc.Complete(context.Background(), parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.member))
}
func (f *assetTransferTest) row(t *testing.T) db.AssetUploadSession {
	t.Helper()
	row, err := f.svc.Queries.GetAssetUpload(context.Background(), db.GetAssetUploadParams{WorkspaceID: parseUUID(f.scope.ws), ID: f.upload.ID})
	if err != nil {
		t.Fatal(err)
	}
	return row
}
func (f *assetTransferTest) receiptCount(t *testing.T) int {
	t.Helper()
	return dbfx.Count(t, "SELECT count(*) FROM asset_object_receipt WHERE id=$1", f.upload.ID)
}

type assetByteFault struct {
	service.AssetBytes
	afterSeal      func()
	lostCompletion bool
}

func (b *assetByteFault) Seal(ctx context.Context, u assetstore.Upload, parts []assetstore.Part, spec assetstore.ObjectSpec) (assetstore.Receipt, error) {
	r, err := b.AssetBytes.Seal(ctx, u, parts, spec)
	if err != nil {
		return r, err
	}
	if b.afterSeal != nil {
		b.afterSeal()
	}
	if b.lostCompletion {
		b.lostCompletion = false
		return assetstore.Receipt{}, context.DeadlineExceeded
	}
	return r, nil
}

func TestAssetTransferRestartCompleteAndDownload(t *testing.T) {
	for _, payload := range []string{"synthetic data", ""} {
		t.Run(fmt.Sprintf("size=%d", len(payload)), func(t *testing.T) {
			f := newAssetTransferTest(t, payload)
			ctx := context.Background()
			ws, actor := parseUUID(f.scope.ws), parseUUID(f.scope.member)
			f.initialize(t)
			f.part(t)
			restarted, err := assetstore.NewLocal(f.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			f.svc = &service.AssetTransferService{Queries: f.svc.Queries, TxStarter: f.svc.TxStarter, Bytes: restarted, Policy: f.svc.Policy}
			state, err := f.svc.State(ctx, ws, f.upload.ID, actor)
			if err != nil || len(state.CompletedParts) != 1 {
				t.Fatalf("lost part ledger: %+v %v", state, err)
			}
			out, err := f.complete()
			if err != nil || out.State != "complete" {
				t.Fatalf("complete: %+v %v", out, err)
			}
			if _, err = f.complete(); err != nil {
				t.Fatal("completion retry:", err)
			}
			if n := f.receiptCount(t); n != 1 {
				t.Fatalf("receipt count %d", n)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM asset_audit WHERE version_id=$1 AND action='file_managed'", f.record.Version.ID); n != 1 {
				t.Fatalf("audit count %d", n)
			}
			v, err := f.svc.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: f.record.Asset.ID, ID: f.record.Version.ID})
			if err != nil {
				t.Fatal(err)
			}
			if v.Revision != 1 || v.PublicationStatus != "draft" || v.VerificationStatus != "verified" || !v.ManifestDigest.Valid || !v.VerifiedAt.Valid || v.ReviewStatus != "unknown" {
				t.Fatalf("invalid evidence: %+v", v)
			}
			grant, err := f.svc.AuthorizeFile(ctx, ws, f.record.Asset.ID, f.record.Version.ID, f.upload.FileID, parseUUID(f.scope.owner))
			if err != nil {
				t.Fatal(err)
			}
			body, err := f.svc.OpenFile(ctx, grant, nil)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(body)
			body.Close()
			if err != nil || string(data) != payload {
				t.Fatalf("download %q %v", data, err)
			}
			if len(payload) > 0 {
				body, err = f.svc.OpenFile(ctx, grant, &assetstore.ByteRange{Offset: 1, Length: 3})
				if err != nil {
					t.Fatal(err)
				}
				data, err = io.ReadAll(body)
				body.Close()
				if err != nil || string(data) != payload[1:4] {
					t.Fatalf("range %q %v", data, err)
				}
			}
			raw, _ := json.Marshal(out)
			for _, secret := range []string{"object_key", "store_id", "backend_upload_id", "etag", "lease_token"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("leaked internal field %s", secret)
				}
			}
		})
	}
}
func TestAssetTransferRecoversUnrecordedMultipart(t *testing.T) {
	f := newAssetTransferTest(t, "resume")
	row := f.row(t)
	lost, err := f.store.ResumeOrStart(context.Background(), row.ObjectKey)
	if err != nil {
		t.Fatal(err)
	}
	f.initialize(t)
	if row = f.row(t); row.BackendUploadID != lost.ID {
		t.Fatalf("created a second multipart: %+v", row)
	}
	entries, err := os.ReadDir(f.dir + "/uploads")
	if err != nil || len(entries) != 1 {
		t.Fatalf("orphan multipart: %v %v", entries, err)
	}
	f.part(t)
	if _, err = f.complete(); err != nil {
		t.Fatal(err)
	}
}
func TestAssetTransferRecoversSealedObjectAfterLostCompletion(t *testing.T) {
	f := newAssetTransferTest(t, "lost response")
	f.initialize(t)
	f.part(t)
	f.svc.Bytes = &assetByteFault{AssetBytes: f.store, lostCompletion: true}
	if _, err := f.complete(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if f.receiptCount(t) != 0 {
		t.Fatal("failed read-back response activated a receipt")
	}
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	if f.receiptCount(t) != 1 {
		t.Fatal("retry did not activate receipt")
	}
}
func TestAssetTransferRechecksAuthorityAfterReadback(t *testing.T) {
	for _, race := range []string{"revision", "revoke", "archive", "publish", "cancel"} {
		t.Run(race, func(t *testing.T) {
			f := newAssetTransferTest(t, "authority race")
			f.initialize(t)
			f.part(t)
			f.svc.Bytes = &assetByteFault{AssetBytes: f.store, afterSeal: func() {
				switch race {
				case "revision":
					in := f.declaration
					in.Revision = 1
					in.SourceSummary = "edited during read-back"
					if _, err := testHandler.assets().SaveVersion(context.Background(), parseUUID(f.scope.ws), f.record.Asset.ID, f.record.Version.ID, parseUUID(f.scope.owner), in, false); err != nil {
						t.Fatal(err)
					}
				case "revoke":
					dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", f.scope.ws, f.scope.member)
				case "archive":
					dbfx.Exec(t, "UPDATE asset SET archived_at=now() WHERE id=$1", f.record.Asset.ID)
				case "publish":
					dbfx.Exec(t, "UPDATE asset_version SET publication_status='published',revision=revision+1 WHERE id=$1", f.record.Version.ID)
				case "cancel":
					if err := f.svc.Cancel(context.Background(), parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.owner)); err != nil {
						t.Fatal(err)
					}
				}
			}}
			_, err := f.complete()
			if !errors.Is(err, service.ErrAssetConflict) && !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("race accepted or wrong error: %v", err)
			}
			if f.receiptCount(t) != 0 {
				t.Fatal("orphan bytes became an authorized receipt")
			}
			if _, err = f.svc.AuthorizeFile(context.Background(), parseUUID(f.scope.ws), f.record.Asset.ID, f.record.Version.ID, f.upload.FileID, parseUUID(f.scope.owner)); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("orphan download authorized: %v", err)
			}
		})
	}
}
func TestAssetTransferRejectsWrongOwnerScopeAndConfiguration(t *testing.T) {
	f := newAssetTransferTest(t, "private")
	other := newAssetTestScope(t)
	ctx := context.Background()
	for _, identity := range []struct{ ws, actor string }{{other.ws, other.owner}, {f.scope.ws, other.owner}, {f.scope.ws, f.scope.owner}} {
		if _, err := f.svc.State(ctx, parseUUID(identity.ws), f.upload.ID, parseUUID(identity.actor)); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("upload owner scope failed: %v", err)
		}
	}
	different, err := assetstore.NewLocal(t.TempDir() + "/private-assets")
	if err != nil {
		t.Fatal(err)
	}
	defer different.Close()
	f.svc.Bytes = different
	if _, err = f.svc.Initialize(ctx, parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.member)); !errors.Is(err, service.ErrAssetStorageDisabled) {
		t.Fatalf("configuration switch accepted: %v", err)
	}
	f.svc.Bytes = nil
	if _, err = f.svc.State(ctx, parseUUID(f.scope.ws), f.upload.ID, parseUUID(f.scope.member)); !errors.Is(err, service.ErrAssetStorageDisabled) {
		t.Fatalf("disabled store accepted: %v", err)
	}
}
func TestAssetTransferFailedPartNeverEntersCompletionLedger(t *testing.T) {
	f := newAssetTransferTest(t, "correct")
	f.initialize(t)
	ctx := context.Background()
	ws, actor := parseUUID(f.scope.ws), parseUUID(f.scope.member)
	err := f.svc.PutPart(ctx, ws, f.upload.ID, actor, 1, assetTestSpec(f.payload), strings.NewReader("damaged"))
	if !errors.Is(err, assetstore.ErrIntegrity) {
		t.Fatal(err)
	}
	state, err := f.svc.State(ctx, ws, f.upload.ID, actor)
	if err != nil || len(state.CompletedParts) != 0 {
		t.Fatalf("failed bytes recorded: %+v %v", state, err)
	}
	if _, err = f.complete(); !errors.Is(err, service.ErrAssetUploadBusy) {
		t.Fatal(err)
	}

	if err = f.svc.PutPart(ctx, ws, f.upload.ID, actor, 1, assetTestSpec("changed"), strings.NewReader("changed")); !errors.Is(err, service.ErrAssetConflict) {
		t.Fatalf("slot identity changed: %v", err)
	}
	f.part(t)
	if _, err = f.complete(); err != nil {
		t.Fatal(err)
	}
}
func TestAssetTransferQuotaReservationIsAtomic(t *testing.T) {
	f := newAssetTransferTest(t, "123456")
	f.svc.Policy.QuotaBytes = 12
	record := f.scope.create(t, "Second allocation", f.declaration)
	files, err := f.svc.Queries.ListAssetFiles(context.Background(), db.ListAssetFilesParams{WorkspaceID: parseUUID(f.scope.ws), AssetID: record.Asset.ID, VersionID: record.Version.ID, PageLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := f.svc.Reserve(context.Background(), parseUUID(f.scope.ws), record.Asset.ID, record.Version.ID, parseUUID(f.scope.member), service.AssetUploadInput{ClientToken: uuid.NewString(), FileID: uuidToString(files[0].ID), Revision: 1})
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	success, limited := 0, 0
	for e := range errs {
		if e == nil {
			success++
		} else if errors.Is(e, service.ErrAssetQuota) {
			limited++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || limited != 1 {
		t.Fatalf("quota reservation race: success=%d limited=%d", success, limited)
	}
	usage, err := f.svc.Queries.AssetStorageUsage(context.Background(), parseUUID(f.scope.ws))
	if err != nil || usage.ReservedBytes != 12 || usage.ActiveUploads != 2 {
		t.Fatalf("usage %+v %v", usage, err)
	}
}
func TestAssetTransferRetainsReceiptsAcrossHarmlessDraftEdit(t *testing.T) {
	f := newAssetTransferTest(t, "retain")
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	before, err := f.svc.Queries.GetAssetVersion(context.Background(), db.GetAssetVersionParams{WorkspaceID: parseUUID(f.scope.ws), AssetID: f.record.Asset.ID, ID: f.record.Version.ID})
	if err != nil {
		t.Fatal(err)
	}
	in := f.declaration
	in.Revision = 1
	in.SourceSummary = "corrected source only"
	v, err := testHandler.assets().SaveVersion(context.Background(), parseUUID(f.scope.ws), f.record.Asset.ID, f.record.Version.ID, parseUUID(f.scope.member), in, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.ManifestDigest != before.ManifestDigest || v.VerificationStatus != "verified" || f.receiptCount(t) != 1 {
		t.Fatalf("lost immutable receipt: %+v", v)
	}
	in.Revision = v.Revision
	in.Metadata.Classes = []string{"a", "b"}
	v, err = testHandler.assets().SaveVersion(context.Background(), parseUUID(f.scope.ws), f.record.Asset.ID, f.record.Version.ID, parseUUID(f.scope.member), in, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.ManifestDigest == before.ManifestDigest || !v.ManifestDigest.Valid {
		t.Fatal("manifest ignored class mapping")
	}
	in.Revision = v.Revision
	in.Files[0].SHA256 = assetTestSpec("change").SHA256
	v, err = testHandler.assets().SaveVersion(context.Background(), parseUUID(f.scope.ws), f.record.Asset.ID, f.record.Version.ID, parseUUID(f.scope.member), in, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.ManifestDigest.Valid || v.VerificationStatus != "pending" {
		t.Fatal("replaced bytes retained verification")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_object_receipt WHERE id=$1 AND detached_at IS NOT NULL AND deleted_at IS NULL", f.upload.ID); n != 1 {
		t.Fatal("old receipt not retained")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE id=$1 AND not_before>now()+interval '29 days'", f.upload.ID); n != 1 {
		t.Fatal("missing retention cleanup intent")
	}
}
func TestAssetTransferCleanupHonorsReferencesAndRetention(t *testing.T) {
	f := newAssetTransferTest(t, "retention")
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	row := f.row(t)
	ctx := context.Background()
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET mode='object',not_before=now()-interval '1 hour' WHERE id=$1", row.ID)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("cleaned referenced bytes: %d %v", n, err)
	}
	body, err := f.store.Open(ctx, row.ObjectKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	in := f.declaration
	in.Revision = 1
	in.Files = nil
	if _, err = testHandler.assets().SaveVersion(ctx, row.WorkspaceID, row.AssetID, row.VersionID, parseUUID(f.scope.owner), in, false); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("ignored retention: %d %v", n, err)
	}
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET not_before=now()-interval '1 second' WHERE id=$1", row.ID)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("cleanup failed: %d %v", n, err)
	}
	if _, err = f.store.Open(ctx, row.ObjectKey, nil); !errors.Is(err, assetstore.ErrNotFound) {
		t.Fatalf("retired bytes remain: %v", err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_object_receipt WHERE id=$1 AND deleted_at IS NOT NULL", row.ID); n != 1 {
		t.Fatal("deletion receipt not persisted")
	}
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("repeated cleanup: %d %v", n, err)
	}
}
func TestAssetTransferCancelKeepsReservationUntilPhysicalCleanup(t *testing.T) {
	f := newAssetTransferTest(t, "staging")
	f.initialize(t)
	f.part(t)
	row := f.row(t)
	ctx := context.Background()
	if err := f.svc.Cancel(ctx, row.WorkspaceID, row.ID, parseUUID(f.scope.owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.complete(); !errors.Is(err, service.ErrAssetConflict) {
		t.Fatal(err)
	}
	usage, err := f.svc.Queries.AssetStorageUsage(ctx, row.WorkspaceID)
	if err != nil || usage.ReservedBytes != 7 {
		t.Fatalf("reservation released before cleanup %+v %v", usage, err)
	}
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET not_before=now()-interval '1 second' WHERE id=$1", row.ID)
	dbfx.Exec(t, "UPDATE asset_upload_session SET lease_until=now()+interval '1 hour' WHERE id=$1", row.ID)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("ignored live lease %d %v", n, err)
	}
	dbfx.Exec(t, "UPDATE asset_upload_session SET lease_until=NULL WHERE id=$1", row.ID)
	dbfx.Exec(t, "UPDATE asset_cleanup_intent SET not_before=now()-interval '1 second' WHERE id=$1", row.ID)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("staging cleanup %d %v", n, err)
	}
	usage, err = f.svc.Queries.AssetStorageUsage(ctx, row.WorkspaceID)
	if err != nil || usage.ReservedBytes != 0 {
		t.Fatalf("cleanup did not release reservation %+v %v", usage, err)
	}
	entries, err := os.ReadDir(f.dir + "/uploads")
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging remains: %v %v", entries, err)
	}
}
