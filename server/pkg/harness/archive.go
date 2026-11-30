package harness

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ExtractDistribution unpacks only the managed runtime directory from a
// checksum-verified CLI release. No archive entry may escape the staging root.
func ExtractDistribution(raw []byte, zipped bool, destination string) (Distribution, error) {
	total := int64(0)
	seen := map[string]bool{}
	extract := func(name string, mode os.FileMode, reader io.Reader) error {
		name = strings.TrimPrefix(name, "./")
		if !strings.HasPrefix(name, "harness-runtime/") {
			return nil
		}
		if strings.ContainsAny(name, "\\:") || path.IsAbs(name) || path.Clean(name) != strings.TrimSuffix(name, "/") || strings.Contains(name, "../") {
			return errors.New("unsafe Harness archive path")
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		if mode.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if !mode.IsRegular() || seen[name] {
			return errors.New("unsupported or duplicate Harness archive entry")
		}
		seen[name] = true
		if len(seen) > 100000 {
			return errors.New("Harness archive contains too many files")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm()&0755)
		if err != nil {
			return err
		}
		n, err := io.Copy(file, io.LimitReader(reader, (128<<20)+1))
		closeErr := file.Close()
		total += n
		if n > 128<<20 || total > 2<<30 {
			return errors.New("Harness archive exceeds size limits")
		}
		return errors.Join(err, closeErr)
	}
	if zipped {
		reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return Distribution{}, err
		}
		for _, entry := range reader.File {
			r, err := entry.Open()
			if err != nil {
				return Distribution{}, err
			}
			err = extract(entry.Name, entry.Mode(), r)
			r.Close()
			if err != nil {
				return Distribution{}, err
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return Distribution{}, err
		}
		defer gz.Close()
		reader := tar.NewReader(gz)
		for {
			entry, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return Distribution{}, err
			}
			if strings.HasPrefix(strings.TrimPrefix(entry.Name, "./"), "harness-runtime/") && entry.Typeflag != tar.TypeReg && entry.Typeflag != tar.TypeRegA && entry.Typeflag != tar.TypeDir {
				return Distribution{}, errors.New("unsupported Harness archive entry")
			}
			mode := entry.FileInfo().Mode()
			if err = extract(entry.Name, mode, reader); err != nil {
				return Distribution{}, err
			}
		}
	}
	return DistributionAt(filepath.Join(destination, "harness-runtime"))
}
