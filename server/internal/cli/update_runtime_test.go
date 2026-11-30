package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallRuntimeUpdate(t *testing.T) {
	for _, failure := range []string{"", "missing-binary", "missing-runtime"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "multica")
			runtimeDir := filepath.Join(dir, "harness-runtime")
			newRuntime := filepath.Join(dir, "staged-runtime")
			newBinary := filepath.Join(dir, "staged-binary")
			for _, path := range []string{runtimeDir, newRuntime} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for path, value := range map[string]string{exe: "old-binary", newBinary: "new-binary", filepath.Join(runtimeDir, "version"): "old-runtime", filepath.Join(newRuntime, "version"): "new-runtime"} {
				if err := os.WriteFile(path, []byte(value), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-binary" {
				newBinary = filepath.Join(dir, "missing")
			} else if failure == "missing-runtime" {
				newRuntime = filepath.Join(dir, "missing")
			}
			err := installRuntimeUpdate(newBinary, exe, newRuntime)
			if (err != nil) != (failure != "") {
				t.Fatalf("install error: %v", err)
			}
			wantBinary, wantRuntime := "new-binary", "new-runtime"
			if failure != "" {
				wantBinary, wantRuntime = "old-binary", "old-runtime"
			}
			for path, want := range map[string]string{exe: wantBinary, filepath.Join(runtimeDir, "version"): wantRuntime} {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != want {
					t.Fatalf("%s: %q, %v; want %q", path, data, err, want)
				}
			}
			backups, err := filepath.Glob(filepath.Join(dir, "multica-runtime-backup-*"))
			if err != nil || len(backups) != 0 {
				t.Fatalf("backup was not reclaimed: %v, %v", backups, err)
			}
		})
	}
}
