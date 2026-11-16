package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const AttachmentImportLimit = 100 << 20

type AttachmentImport struct {
	Path   string `json:"path"`
	Size   int64  `json:"size_bytes"`
	SHA256 string `json:"sha256"`
}

// ImportAttachment publishes a complete file without overwriting existing work.
// Identical content at the requested path is a verifiable, idempotent success.
func (h *Host) ImportAttachment(ctx context.Context, path string, reader io.Reader) (AttachmentImport, error) {
	if !h.permissions.WriteFiles || !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return AttachmentImport{}, errors.New("attachment import requires file write permission and a relative file path")
	}
	if err := ctx.Err(); err != nil {
		return AttachmentImport{}, err
	}
	if err := h.root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return AttachmentImport{}, err
	}
	temp := filepath.Join(filepath.Dir(path), ".native-attachment-"+uuid.NewString())
	f, err := h.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return AttachmentImport{}, err
	}
	defer h.root.Remove(temp)
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(reader, AttachmentImportLimit+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(copyErr, syncErr, closeErr, ctx.Err()); err != nil {
		return AttachmentImport{}, err
	}
	if n > AttachmentImportLimit {
		return AttachmentImport{}, errors.New("attachment exceeds 100 MiB import limit")
	}
	result := AttachmentImport{Path: path, Size: n, SHA256: hex.EncodeToString(hash.Sum(nil))}
	if err := h.root.Link(temp, path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return AttachmentImport{}, err
		}
		existing, err := openForRead(h.root, path)
		if err != nil {
			return AttachmentImport{}, err
		}
		defer existing.Close()
		hash.Reset()
		size, err := io.Copy(hash, io.LimitReader(existing, AttachmentImportLimit+1))
		if err != nil || size != n || hex.EncodeToString(hash.Sum(nil)) != result.SHA256 {
			return AttachmentImport{}, errors.New("attachment destination exists with different content; choose a new path")
		}
	}
	return result, nil
}
