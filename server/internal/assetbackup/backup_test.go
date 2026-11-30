package assetbackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type backupFixture struct {
	pool                        *pgxpool.Pool
	fx                          *testutil.Fixture
	store                       *assetstore.Store
	root, receipt, key, payload string
}

func newBackupFixture(t *testing.T) *backupFixture {
	t.Helper()
	u := os.Getenv("DATABASE_URL")
	if u == "" {
		t.Skip("DATABASE_URL required for backup integration tests")
	}
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = pool.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "store")
	store, err := assetstore.NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &backupFixture{pool: pool, fx: testutil.New(pool, uuid.NewString(), uuid.NewString()), store: store, root: root, key: "synthetic/" + uuid.NewString(), payload: "fixed synthetic dataset bytes"}
	spec := specFor(f.payload)
	upload, err := store.Start(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	part, err := store.PutPart(context.Background(), upload, 1, spec, strings.NewReader(f.payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Seal(context.Background(), upload, []assetstore.Part{part}, spec); err != nil {
		t.Fatal(err)
	}
	f.receipt = f.fx.Insert(t, "asset_object_receipt", testutil.Cols{"id": uuid.NewString(), "workspace_id": f.fx.WorkspaceID, "asset_id": uuid.NewString(), "version_id": uuid.NewString(), "file_id": uuid.NewString(), "store_id": store.ID(), "object_key": f.key, "size_bytes": spec.Size, "sha256": spec.SHA256})
	return f
}
func specFor(s string) assetstore.ObjectSpec {
	d := sha256.Sum256([]byte(s))
	return assetstore.ObjectSpec{Size: int64(len(s)), SHA256: hex.EncodeToString(d[:])}
}
func fakeDump(ctx context.Context, snapshot, destination string) error {
	if snapshot == "" {
		return ErrInvalid
	}
	return os.WriteFile(destination, []byte("synthetic snapshot "+snapshot), 0600)
}

func TestBackupRestoresMissingBytesAndIsIdempotent(t *testing.T) {
	f := newBackupFixture(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "backup")
	summary, err := Create(ctx, f.pool, f.store, dir, fakeDump)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Objects != 1 || summary.Bytes != int64(len(f.payload)) {
		t.Fatalf("incomplete backup: %+v", summary)
	}
	if _, err = Verify(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err = f.store.Delete(ctx, f.key); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = RestoreObjects(ctx, f.store, dir); err != nil {
			t.Fatal(err)
		}
	}
	r, err := f.store.Open(ctx, f.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil || string(data) != f.payload {
		t.Fatalf("restored %q: %v", data, err)
	}
	other, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "other"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err = RestoreObjects(ctx, other, dir); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted another store: %v", err)
	}
	if err = os.WriteFile(filepath.Join(dir, "objects", f.receipt), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Verify(ctx, dir); !errors.Is(err, assetstore.ErrIntegrity) {
		t.Fatalf("accepted corrupt object: %v", err)
	}
}

func TestBackupFailuresHaveNoCompletionMarker(t *testing.T) {
	for _, cause := range []string{"dump", "lost pin", "changed bytes", "other store"} {
		t.Run(cause, func(t *testing.T) {
			f := newBackupFixture(t)
			dir := filepath.Join(t.TempDir(), "backup")
			dump := func(ctx context.Context, snapshot, dst string) error {
				switch cause {
				case "dump":
					return errors.New("synthetic pg_dump failure")
				case "lost pin":
					f.fx.Exec(t, "DELETE FROM asset_backup_pin WHERE store_id=$1", f.store.ID())
				case "changed bytes":
					if err := os.WriteFile(filepath.Join(f.root, "objects", f.key), []byte("bad"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return fakeDump(ctx, snapshot, dst)
			}
			if cause == "other store" {
				f.fx.Exec(t, "UPDATE asset_object_receipt SET store_id='another-store' WHERE id=$1", f.receipt)
			}
			if _, err := Create(context.Background(), f.pool, f.store, dir, dump); err == nil {
				t.Fatal("accepted failed backup")
			}
			if _, err := os.Stat(filepath.Join(dir, "complete.json")); !os.IsNotExist(err) {
				t.Fatalf("false completion marker: %v", err)
			}
			if n := f.fx.Count(t, "SELECT count(*) FROM asset_backup_pin WHERE store_id=$1", f.store.ID()); n != 0 {
				t.Fatalf("leaked %d pins", n)
			}
		})
	}
}

func TestBackupPinBlocksGarbageCollection(t *testing.T) {
	f := newBackupFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, "UPDATE asset_object_receipt SET detached_at=now() WHERE id=$1", f.receipt)
	f.fx.Insert(t, "asset_cleanup_intent", testutil.Cols{"id": uuid.NewString(), "workspace_id": f.fx.WorkspaceID, "store_id": f.store.ID(), "object_key": f.key, "not_before": testutil.Raw("now()-interval '1 hour'")})
	svc := &service.AssetTransferService{Queries: db.New(f.pool), TxStarter: f.pool, Bytes: f.store, Policy: service.DefaultAssetStoragePolicy()}
	dump := func(ctx context.Context, snapshot, dst string) error {
		n, err := svc.Sweep(ctx)
		if err != nil || n != 0 {
			t.Fatalf("GC crossed backup pin: %d %v", n, err)
		}
		return fakeDump(ctx, snapshot, dst)
	}
	if _, err := Create(ctx, f.pool, f.store, filepath.Join(t.TempDir(), "backup"), dump); err != nil {
		t.Fatal(err)
	}
	n, err := svc.Sweep(ctx)
	if err != nil || n != 1 {
		t.Fatalf("GC did not resume: %d %v", n, err)
	}
	if _, err = f.store.Open(ctx, f.key, nil); !errors.Is(err, assetstore.ErrNotFound) {
		t.Fatalf("bytes not collected: %v", err)
	}
}

func TestBackupWaitsForEarlierCleanupLease(t *testing.T) {
	f := newBackupFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id := f.fx.Insert(t, "asset_cleanup_intent", testutil.Cols{"id": uuid.NewString(), "workspace_id": f.fx.WorkspaceID, "store_id": f.store.ID(), "object_key": "old/unrelated", "not_before": testutil.Raw("now()"), "state": "deleting", "lease_token": uuid.NewString(), "lease_until": testutil.Raw("now()+interval '2 minutes'")})
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := Create(ctx, f.pool, f.store, filepath.Join(t.TempDir(), "backup"), func(ctx context.Context, snapshot, dst string) error {
			close(started)
			return fakeDump(ctx, snapshot, dst)
		})
		done <- err
	}()
	select {
	case <-started:
		t.Fatal("snapshot started before earlier cleanup finished")
	case <-time.After(200 * time.Millisecond):
	}
	f.fx.Exec(t, "UPDATE asset_cleanup_intent SET lease_until=NULL,state='complete' WHERE id=$1", id)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	default:
		t.Fatal("dump never started")
	}
}
