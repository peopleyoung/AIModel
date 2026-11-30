package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestAssetDumpRunnerKeepsCredentialsOutOfArgumentsAndErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "fake-pg-dump")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ASSET_TEST_ARGUMENTS\"\nprintf '%s' \"$PGPASSWORD\" > \"$ASSET_TEST_PASSWORD\"\nprintf 'synthetic failure: %s' \"$PGPASSWORD\" >&2\nexit 7\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASSET_TEST_ARGUMENTS", filepath.Join(dir, "args"))
	t.Setenv("ASSET_TEST_PASSWORD", filepath.Join(dir, "password"))
	runner, err := assetDumpRunner(binary, "postgres://operator:sensitive-test-password@localhost:5432/synthetic?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	err = runner(context.Background(), "snapshot-123", filepath.Join(dir, "database.dump"))
	if err == nil || strings.Contains(err.Error(), "sensitive-test-password") || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("unsafe error: %v", err)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(args), "sensitive-test-password") || !strings.Contains(string(args), "--snapshot=snapshot-123") || !strings.Contains(string(args), "--format=custom") {
		t.Fatalf("unsafe/missing dump arguments: %s", args)
	}
	password, err := os.ReadFile(filepath.Join(dir, "password"))
	if err != nil || string(password) != "sensitive-test-password" {
		t.Fatalf("missing child password: %v", err)
	}
	for _, input := range []string{"https://example.com/db", "postgres://localhost/db?password=hidden", "postgres://localhost/db?sslpassword=hidden"} {
		if _, err := assetDumpRunner(binary, input); err == nil {
			t.Errorf("accepted unsafe database config %s", input)
		}
	}
}

func TestAssetDumpDiagnosticCaptureIsBounded(t *testing.T) {
	var b assetDumpStderr
	if n, err := b.Write([]byte(strings.Repeat("x", 1<<20))); err != nil || n != 1<<20 || len(b.data) != 8192 {
		t.Fatalf("unbounded child diagnostics: %d %d %v", n, len(b.data), err)
	}
}

func TestAssetBackupRejectsAgentTaskContext(t *testing.T) {
	for _, key := range []string{"MULTICA_TASK_ID", cli.TaskConfigRootEnv, "MULTICA_TOKEN"} {
		t.Run(key, func(t *testing.T) {
			for _, k := range []string{"MULTICA_TASK_ID", cli.TaskConfigRootEnv, "MULTICA_TOKEN"} {
				t.Setenv(k, "")
			}
			t.Setenv(key, "mat_synthetic")
			if err := requireAssetOperator(); err == nil {
				t.Fatal("allowed operator command in task")
			}
		})
	}
}
