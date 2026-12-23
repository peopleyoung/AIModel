package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectArtifactsRejectsUndeclaredFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "unexpected.bin"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := collectArtifacts(root); err == nil {
		t.Fatal("expected undeclared artifact rejection")
	}
}
