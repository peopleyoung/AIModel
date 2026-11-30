package assetbackup

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// This opt-in drill uses only synthetic bytes and two temporary databases on
// the DATABASE_URL endpoint. It never deletes files from an existing store.
func TestBackupPostgresRecoveryDrill(t *testing.T) {
	if os.Getenv("MULTICA_RUN_ASSET_RECOVERY_DRILL") != "1" {
		t.Skip("set MULTICA_RUN_ASSET_RECOVERY_DRILL=1 for a real pg_dump/pg_restore drill")
	}
	raw := os.Getenv("DATABASE_URL")
	if raw == "" {
		t.Fatal("DATABASE_URL is required")
	}
	dumpBinary := os.Getenv("MULTICA_TEST_PG_DUMP")
	restoreBinary := os.Getenv("MULTICA_TEST_PG_RESTORE")
	if dumpBinary == "" {
		dumpBinary = "pg_dump"
	}
	if restoreBinary == "" {
		restoreBinary = "pg_restore"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/postgres"
	admin, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	newDB := func(label string) (*pgxpool.Pool, string) {
		name := "multica_asset_drill_" + label + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE template0"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, err := admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
			if err != nil {
				t.Error(err)
			}
		})
		v := *u
		v.Path = "/" + name
		p, err := pgxpool.New(ctx, v.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p, v.String()
	}
	// Admin must remain open until cleanup has dropped both test databases.
	t.Cleanup(admin.Close)
	source, sourceURL := newDB("source")
	target, targetURL := newDB("restored")
	files, err := filepath.Glob("../../migrations/*_asset_*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, name := range files {
		version, err := strconv.Atoi(filepath.Base(name)[:3])
		if err != nil {
			t.Fatal(err)
		}
		if version < 605 || version > 636 {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = source.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	root := filepath.Join(t.TempDir(), "original-storage-identity")
	store, err := assetstore.NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	payload := "synthetic fixed training inputs"
	spec := specFor(payload)
	key := "drill/" + uuid.NewString()
	upload, err := store.Start(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	part, err := store.PutPart(ctx, upload, 1, spec, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Seal(ctx, upload, []assetstore.Part{part}, spec); err != nil {
		t.Fatal(err)
	}
	fx := testutil.New(source, uuid.NewString(), uuid.NewString())
	aid := fx.Insert(t, "asset", testutil.Cols{"id": uuid.NewString(), "workspace_id": fx.WorkspaceID, "kind": "dataset", "name": "Synthetic recovery dataset", "owner_id": fx.UserID})
	vid := fx.Insert(t, "asset_version", testutil.Cols{"id": uuid.NewString(), "workspace_id": fx.WorkspaceID, "asset_id": aid, "label": "fixed-v1", "source_summary": "synthetic recovery drill", "created_by": fx.UserID, "manifest_digest": spec.SHA256, "verification_status": "verified"})
	fx.Insert(t, "asset_object_receipt", testutil.Cols{"id": uuid.NewString(), "workspace_id": fx.WorkspaceID, "asset_id": aid, "version_id": vid, "file_id": uuid.NewString(), "store_id": store.ID(), "object_key": key, "size_bytes": spec.Size, "sha256": spec.SHA256})
	command := func(binary, raw string, args ...string) *exec.Cmd {
		v, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		password, _ := v.User.Password()
		v.User = url.User(v.User.Username())
		cmd := exec.CommandContext(ctx, binary, append(args, "--dbname="+v.String())...)
		for _, s := range os.Environ() {
			if !strings.HasPrefix(s, "PGPASSWORD=") {
				cmd.Env = append(cmd.Env, s)
			}
		}
		cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
		return cmd
	}
	dir := filepath.Join(t.TempDir(), "backup")
	if _, err = Create(ctx, source, store, dir, func(ctx context.Context, snapshot, dst string) error {
		cmd := command(dumpBinary, sourceURL, "--format=custom", "--snapshot="+snapshot, "--file="+dst)
		return cmd.Run()
	}); err != nil {
		t.Fatal(err)
	}
	if err = store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err = RestoreObjects(ctx, store, dir); err != nil {
		t.Fatal(err)
	}
	cmd := command(restoreBinary, targetURL, "--exit-on-error", "--no-owner", "--no-privileges", filepath.Join(dir, "database.dump"))
	if err = cmd.Run(); err != nil {
		t.Fatal("pg_restore failed:", err)
	}
	var digest, restoredKey string
	if err = target.QueryRow(ctx, "SELECT v.manifest_digest,r.object_key FROM asset_version v JOIN asset_object_receipt r ON r.version_id=v.id AND r.workspace_id=v.workspace_id WHERE v.id=$1", vid).Scan(&digest, &restoredKey); err != nil {
		t.Fatal(err)
	}
	r, err := store.Open(ctx, restoredKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil || string(data) != payload || digest != spec.SHA256 {
		t.Fatalf("restoration changed fixed content: %v", err)
	}
	t.Log(fmt.Sprintf("restored PostgreSQL snapshot + %d bytes; fixed manifest and object SHA-256 match", len(data)))
}
