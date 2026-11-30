package assetstore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/assetstore"
)

func TestAssetStorageIsExplicitAndIndependent(t *testing.T) {
	t.Setenv("ASSET_STORAGE_BACKEND", "")
	t.Setenv("S3_BUCKET", "public-attachments")
	t.Setenv("LOCAL_UPLOAD_DIR", filepath.Join(t.TempDir(), "attachments"))
	if store, err := assetstore.FromEnv(context.Background()); err != nil || store != nil {
		t.Fatalf("attachment settings enabled asset storage: %v %v", store, err)
	}
	t.Setenv("ASSET_STORAGE_BACKEND", "local")
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", "")
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("silently used an attachment fallback:", err)
	}
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", filepath.Join(t.TempDir(), "assets"))
	store, err := assetstore.FromEnv(context.Background())
	if err != nil || store == nil {
		t.Fatal("explicit private local configuration:", err)
	}
	defer store.Close()
}

func TestAssetLocalRootsCannotAliasPublicAttachments(t *testing.T) {
	root := t.TempDir()
	public := filepath.Join(root, "attachments")
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASSET_STORAGE_BACKEND", "local")
	t.Setenv("LOCAL_UPLOAD_DIR", public)
	for _, dir := range []string{public, filepath.Join(public, "private"), root} {
		t.Setenv("ASSET_STORAGE_LOCAL_DIR", dir)
		if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("overlapping root accepted: %s %v", dir, err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(public, alias); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", filepath.Join(alias, "not-created-yet"))
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatalf("symlink alias into public storage accepted: %v", err)
	}
}

func TestAssetS3ConfigurationFailsClosed(t *testing.T) {
	t.Setenv("ASSET_STORAGE_BACKEND", "s3")
	t.Setenv("ASSET_S3_BUCKET", "assets")
	t.Setenv("ASSET_S3_REGION", "us-east-1")
	t.Setenv("S3_BUCKET", "assets")
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("asset store reused the public attachment bucket:", err)
	}
	t.Setenv("S3_BUCKET", "attachments")
	t.Setenv("ASSET_S3_USE_PATH_STYLE", "not-a-bool")
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("invalid addressing configuration ignored:", err)
	}
	t.Setenv("ASSET_S3_USE_PATH_STYLE", "true")
	t.Setenv("ASSET_S3_REGION", "")
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("missing asset region silently inherited another configuration:", err)
	}
	t.Setenv("ASSET_STORAGE_BACKEND", "unknown")
	if _, err := assetstore.FromEnv(context.Background()); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("unsupported backend enabled a fallback:", err)
	}
}
