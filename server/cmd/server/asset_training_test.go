package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/trainingexec"
)

func TestAssetTrainingConfiguration(t *testing.T) {
	for _, key := range []string{"ASSET_TRAINING_RUNNERS_FILE", "ASSET_TRAINING_LOCAL_DIR", "ASSET_STORAGE_LOCAL_DIR", "LOCAL_UPLOAD_DIR"} {
		t.Setenv(key, "")
	}
	h := &handler.Handler{}
	s, err := configuredAssetTraining(h)
	if err != nil || len(s.Capabilities()) != 0 || s.Root != "" {
		t.Fatalf("default must disable: %+v %v", s, err)
	}
	root := filepath.Join(t.TempDir(), "cache")
	t.Setenv("ASSET_TRAINING_LOCAL_DIR", root)
	if _, err = configuredAssetTraining(h); err == nil {
		t.Fatal("incomplete configuration accepted")
	}
	policyFile := filepath.Join(t.TempDir(), "runners.json")
	t.Setenv("ASSET_TRAINING_RUNNERS_FILE", policyFile)
	executable := filepath.Join(t.TempDir(), "test-adapter")
	raw := []byte("#!/bin/sh\nexit 1\n")
	if err = os.WriteFile(executable, raw, 0700); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	runner := trainingexec.CommandConfig{Descriptor: trainingexec.Descriptor{ID: "test", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64)}, Executable: executable, ExecutableSHA256: hex.EncodeToString(digest[:])}
	write := func(runners []trainingexec.CommandConfig) {
		t.Helper()
		data, e := json.Marshal(map[string]any{"version": 1, "runners": runners})
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(policyFile, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write([]trainingexec.CommandConfig{runner})
	if _, err = configuredAssetTraining(h); err == nil {
		t.Fatal("training without storage accepted")
	}
	h.AssetTransfers = &service.AssetTransferService{}
	s, err = configuredAssetTraining(h)
	if err != nil || s.Root != root || len(s.Capabilities()) != 1 {
		t.Fatalf("valid configuration: %+v %v", s, err)
	}
	write([]trainingexec.CommandConfig{runner, runner})
	if _, err = configuredAssetTraining(h); err == nil {
		t.Fatal("duplicate runner accepted")
	}
	write([]trainingexec.CommandConfig{runner})
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", filepath.Dir(root))
	if _, err = configuredAssetTraining(h); err == nil {
		t.Fatal("overlapping storage accepted")
	}
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", "")
	if err = os.Chmod(policyFile, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = configuredAssetTraining(h); err == nil {
		t.Fatal("public policy accepted")
	}
}
