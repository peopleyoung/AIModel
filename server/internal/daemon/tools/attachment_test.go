package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type brokenAttachmentReader struct{}

func (brokenAttachmentReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestAttachmentImportPreservesBinaryAndNeverOverwritesWork(t *testing.T) {
	dir := t.TempDir()
	h, err := New(dir, Permissions{WriteFiles: true}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	data := bytes.Repeat([]byte{0, 255, 3, 128}, 400000)
	for range 2 {
		result, err := h.ImportAttachment(context.Background(), "dataset/001.jpg", bytes.NewReader(data))
		if err != nil || result.Size != int64(len(data)) || result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatalf("import: %+v %v", result, err)
		}
	}
	if _, err := h.ImportAttachment(context.Background(), "dataset/001.jpg", bytes.NewBufferString("different")); err == nil {
		t.Fatal("overwrote existing dataset")
	}
	actual, err := os.ReadFile(filepath.Join(dir, "dataset/001.jpg"))
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("original binary data changed")
	}
	if _, err := h.ImportAttachment(context.Background(), "broken.jpg", brokenAttachmentReader{}); err == nil {
		t.Fatal("accepted interrupted transfer")
	}
	if _, err := os.Stat(filepath.Join(dir, "broken.jpg")); !os.IsNotExist(err) {
		t.Fatal("partial file published")
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside", "escape/outside", ".", "/absolute"} {
		if _, err := h.ImportAttachment(context.Background(), path, bytes.NewReader(data)); err == nil {
			t.Fatalf("escaped import root: %s", path)
		}
	}
	h.permissions.WriteFiles = false
	if _, err := h.ImportAttachment(context.Background(), "denied", bytes.NewReader(data)); err == nil {
		t.Fatal("import without permission")
	}
}
