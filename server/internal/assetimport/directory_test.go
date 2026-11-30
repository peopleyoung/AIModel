package assetimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestDirectoryPolicyAndConfinement(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "inputs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	policyFile := filepath.Join(base, "roots.json")
	if err := WritePrivateJSON(policyFile, Policy{Version: 1, WorkspaceID: "workspace", NodeID: "node-1", Roots: map[string]string{"datasets": root}}); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPolicy(policyFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"../outside", "/etc", "nested/../../outside", `..\outside`} {
		if d, err := OpenDirectory(p, "datasets", relative); err == nil {
			d.Close()
			t.Fatalf("accepted %s", relative)
		}
	}
	if d, err := OpenDirectory(p, "unconfigured", "."); err == nil {
		d.Close()
		t.Fatal("accepted arbitrary root")
	}
	if err := os.WriteFile(filepath.Join(root, "data.json"), []byte("fixed"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDirectory(p, "datasets", ".")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	files, err := d.Scan(context.Background(), "data", 1024)
	if err != nil || len(files) != 1 || files[0].RelativePath != "data.json" || len(files[0].SHA256) != 64 {
		t.Fatalf("scan %+v %v", files, err)
	}
	if _, err = d.Scan(context.Background(), "data", 1); !errors.Is(err, service.ErrAssetQuota) {
		t.Fatalf("size limit not enforced: %v", err)
	}
	if err = os.Symlink(filepath.Join(base, "outside"), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Scan(context.Background(), "data", 1024); !errors.Is(err, ErrPolicy) {
		t.Fatalf("accepted symlink: %v", err)
	}
	if err = os.Chmod(policyFile, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadPolicy(policyFile); !errors.Is(err, ErrPolicy) {
		t.Fatalf("accepted public policy: %v", err)
	}
}

func TestDirectoryRejectsEmptySpecialAndCancelledSources(t *testing.T) {
	root := t.TempDir()
	p := Policy{Roots: map[string]string{"data": root}}
	d, err := OpenDirectory(p, "data", ".")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.Scan(context.Background(), "data", 1024); !errors.Is(err, service.ErrAssetInvalid) {
		t.Fatalf("accepted empty directory: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = d.Scan(ctx, "data", 1024); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation: %v", err)
	}
	if err = os.Symlink(".", filepath.Join(root, "internal-link")); err != nil {
		t.Fatal(err)
	}
	if _, err = d.OpenFile("internal-link/missing"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("accepted internal symlink: %v", err)
	}
}

func TestPrivatePlansRejectTrailingDataAndReuse(t *testing.T) {
	name := filepath.Join(t.TempDir(), "plan.json")
	if err := WritePrivateJSON(name, map[string]int{"version": 1}); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateJSON(name, map[string]int{"version": 2}); !os.IsExist(err) {
		t.Fatalf("overwrote plan: %v", err)
	}
	if err := os.WriteFile(name, []byte(`{"version":1} {"version":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	var value struct {
		Version int `json:"version"`
	}
	if err := ReadPrivateJSON(name, &value, 1024); err == nil {
		t.Fatal("accepted trailing JSON")
	}
}
