package assetimport

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"sort"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	MaxZipImageEntries      = 2000
	MaxZipSingleImageBytes  = int64(50 << 20)  // 50 MiB per extracted image
	MaxZipTotalUncompressed = int64(512 << 20) // 512 MiB total uncompressed
	MaxZipCompressionRatio  = 100
)

var allowedImageExts = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".tif":  "image/tiff",
	".tiff": "image/tiff",
	".gif":  "image/gif",
}

// ZipImageEntry describes one validated image inside a ZIP archive.
type ZipImageEntry struct {
	ArchiveName  string `json:"archive_name"`
	RelativePath string `json:"relative_path"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
	ContentType  string `json:"content_type"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

// ZipSkippedEntry records a non-image or ignored entry skipped during inspection.
type ZipSkippedEntry struct {
	ArchiveName string `json:"archive_name"`
	Reason      string `json:"reason"`
}

// ZipInspection summarizes the contents of an inspected ZIP archive.
type ZipInspection struct {
	Images          []ZipImageEntry   `json:"images"`
	Skipped         []ZipSkippedEntry `json:"skipped"`
	TotalImageBytes int64             `json:"total_image_bytes"`
	ArchiveSHA256   string            `json:"archive_sha256"`
}

// InspectZip validates a ZIP reader against path traversal, symlinks, encryption,
// and zip-bomb thresholds, returning normalized image entries with dimensions and SHA-256.
func InspectZip(r io.ReaderAt, size int64, maxFileBytes int64, prefixDir string) (ZipInspection, error) {
	if size <= 0 {
		return ZipInspection{}, errors.New("empty zip archive")
	}
	if maxFileBytes <= 0 || maxFileBytes > MaxZipSingleImageBytes {
		maxFileBytes = MaxZipSingleImageBytes
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return ZipInspection{}, fmt.Errorf("invalid zip archive: %w", err)
	}
	archHash := sha256.New()
	if _, err := io.Copy(archHash, io.NewSectionReader(r, 0, size)); err != nil {
		return ZipInspection{}, fmt.Errorf("failed to hash archive: %w", err)
	}

	prefixDir = cleanPrefix(prefixDir)
	seenPaths := map[string]bool{}
	var totalBytes int64
	out := ZipInspection{
		Images:        make([]ZipImageEntry, 0),
		Skipped:       make([]ZipSkippedEntry, 0),
		ArchiveSHA256: hex.EncodeToString(archHash.Sum(nil)),
	}

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Flags&0x1 != 0 {
			return ZipInspection{}, fmt.Errorf("encrypted zip entry is not supported: %s", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return ZipInspection{}, fmt.Errorf("symlink entry is not allowed in zip: %s", f.Name)
		}
		normalized, ok := sanitizeZipRelativePath(f.Name)
		if !ok {
			return ZipInspection{}, fmt.Errorf("unsafe path in zip: %s", f.Name)
		}
		if isIgnoredMacMetadata(normalized) {
			out.Skipped = append(out.Skipped, ZipSkippedEntry{ArchiveName: f.Name, Reason: "os_metadata"})
			continue
		}
		ext := strings.ToLower(path.Ext(normalized))
		contentType, allowed := allowedImageExts[ext]
		if !allowed {
			out.Skipped = append(out.Skipped, ZipSkippedEntry{ArchiveName: f.Name, Reason: "unsupported_extension"})
			continue
		}
		if len(out.Images) >= MaxZipImageEntries {
			return ZipInspection{}, fmt.Errorf("zip contains more than %d image entries", MaxZipImageEntries)
		}
		if f.UncompressedSize64 > uint64(maxFileBytes) {
			return ZipInspection{}, fmt.Errorf("image %s exceeds max file size (%d bytes)", normalized, maxFileBytes)
		}
		if f.CompressedSize64 > 0 && f.UncompressedSize64 > f.CompressedSize64*MaxZipCompressionRatio && f.UncompressedSize64 > (1<<20) {
			return ZipInspection{}, fmt.Errorf("image %s exceeds safe compression ratio", normalized)
		}

		data, err := readZipEntryBounded(f, maxFileBytes)
		if err != nil {
			return ZipInspection{}, fmt.Errorf("read %s: %w", normalized, err)
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxZipTotalUncompressed {
			return ZipInspection{}, errors.New("total extracted image bytes exceed archive limit")
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			out.Skipped = append(out.Skipped, ZipSkippedEntry{ArchiveName: f.Name, Reason: "invalid_image"})
			continue
		}
		if format != "" {
			contentType = "image/" + format
		}

		relPath := normalized
		if prefixDir != "" {
			relPath = prefixDir + "/" + normalized
		}
		if seenPaths[relPath] {
			return ZipInspection{}, fmt.Errorf("duplicate normalized image path in zip: %s", relPath)
		}
		seenPaths[relPath] = true

		sum := sha256.Sum256(data)
		out.Images = append(out.Images, ZipImageEntry{
			ArchiveName:  f.Name,
			RelativePath: relPath,
			SizeBytes:    int64(len(data)),
			SHA256:       hex.EncodeToString(sum[:]),
			ContentType:  contentType,
			Width:        cfg.Width,
			Height:       cfg.Height,
		})
	}
	if len(out.Images) == 0 {
		return ZipInspection{}, errors.New("zip archive contains no valid images")
	}
	sort.Slice(out.Images, func(i, j int) bool {
		return out.Images[i].RelativePath < out.Images[j].RelativePath
	})
	out.TotalImageBytes = totalBytes
	return out, nil
}

// ExtractZipImages invokes fn with each validated image's bytes matching the inspected entries.
func ExtractZipImages(r io.ReaderAt, size int64, maxFileBytes int64, prefixDir string, fn func(ZipImageEntry, []byte) error) (ZipInspection, error) {
	inspection, err := InspectZip(r, size, maxFileBytes, prefixDir)
	if err != nil {
		return ZipInspection{}, err
	}
	if maxFileBytes <= 0 || maxFileBytes > MaxZipSingleImageBytes {
		maxFileBytes = MaxZipSingleImageBytes
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return ZipInspection{}, err
	}
	byArchive := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		byArchive[f.Name] = f
	}
	for _, entry := range inspection.Images {
		f, ok := byArchive[entry.ArchiveName]
		if !ok {
			return ZipInspection{}, fmt.Errorf("zip entry missing during extraction: %s", entry.ArchiveName)
		}
		data, err := readZipEntryBounded(f, maxFileBytes)
		if err != nil {
			return ZipInspection{}, err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != entry.SHA256 || int64(len(data)) != entry.SizeBytes {
			return ZipInspection{}, fmt.Errorf("zip entry changed during extraction: %s", entry.RelativePath)
		}
		if err := fn(entry, data); err != nil {
			return ZipInspection{}, err
		}
	}
	return inspection, nil
}

func readZipEntryBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("uncompressed entry exceeds size limit")
	}
	return data, nil
}

func sanitizeZipRelativePath(raw string) (string, bool) {
	s := strings.ReplaceAll(raw, "\\", "/")
	if s == "" || strings.HasPrefix(s, "/") || strings.ContainsRune(s, '\x00') {
		return "", false
	}
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", false
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		return "", false
	}
	joined := strings.Join(clean, "/")
	if len(joined) > 900 {
		return "", false
	}
	return joined, true
}

func cleanPrefix(p string) string {
	p = strings.Trim(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "/")
	if p == "" {
		return ""
	}
	if norm, ok := sanitizeZipRelativePath(p); ok {
		return norm
	}
	return ""
}

func isIgnoredMacMetadata(rel string) bool {
	if strings.HasPrefix(rel, "__MACOSX/") || rel == "__MACOSX" {
		return true
	}
	base := path.Base(rel)
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}
