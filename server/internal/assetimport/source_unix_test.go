//go:build unix

package assetimport

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDirectoryRejectsFIFOWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(root, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDirectory(Policy{Roots: map[string]string{"data": root}}, "data", ".")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.OpenFile("pipe"); !errors.Is(err, ErrPolicy) {
		t.Fatalf("accepted FIFO source: %v", err)
	}
	if _, err = d.Scan(context.Background(), "data", 1024); !errors.Is(err, ErrPolicy) {
		t.Fatalf("accepted FIFO in scan: %v", err)
	}
}
