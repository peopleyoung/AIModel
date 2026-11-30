// Package assetimport copies explicitly previewed node-local files through
// the ordinary human asset transfer protocol. It never grants daemon or agent
// privileges, exposes a remote filesystem, or removes the original files.
package assetimport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/service"
)

var ErrSourceChanged = errors.New("directory source changed; preview again before importing")
var ErrPolicy = errors.New("directory import requires a matching private node root policy")

// Policy is provisioned locally by the node operator, outside task workdirs.
// NodeID is a source hint, not proof of a remote daemon's identity or review.
type Policy struct {
	Version     int               `json:"version"`
	WorkspaceID string            `json:"workspace_id"`
	NodeID      string            `json:"node_id"`
	Roots       map[string]string `json:"roots"`
}

func LoadPolicy(name string) (Policy, error) {
	var p Policy
	if err := ReadPrivateJSON(name, &p, 64<<10); err != nil {
		return p, err
	}
	if p.Version != 1 || p.WorkspaceID == "" || p.NodeID == "" || len(p.NodeID) > 200 || len(p.Roots) == 0 || len(p.Roots) > 32 {
		return p, ErrPolicy
	}
	for alias, root := range p.Roots {
		if alias == "" || alias == "." || strings.ContainsAny(alias, "/\\:#?\x00\r\n") || len(alias) > 100 || !filepath.IsAbs(root) {
			return p, ErrPolicy
		}
		clean := filepath.Clean(root)
		real, err := filepath.EvalSymlinks(clean)
		if err != nil || real != clean || clean == string(filepath.Separator) {
			return p, ErrPolicy
		}
		for _, sensitive := range []string{"/etc", "/proc", "/sys", "/dev"} {
			if clean == sensitive || strings.HasPrefix(clean, sensitive+"/") {
				return p, ErrPolicy
			}
		}
		if home, err := os.UserHomeDir(); err == nil && clean == home {
			return p, ErrPolicy
		}
	}
	return p, nil
}

// ReadPrivateJSON rejects links, public files, oversized JSON and trailing data.
func ReadPrivateJSON(name string, out any, limit int64) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0077 != 0 || info.Size() > limit {
		return ErrPolicy
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return ErrPolicy
	}
	return service.DecodeAssetInput(io.LimitReader(f, limit+1), out)
}

func WritePrivateJSON(name string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

type Directory struct{ root *os.Root }

func OpenDirectory(policy Policy, alias, relative string) (*Directory, error) {
	base, ok := policy.Roots[alias]
	if !ok || !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:\x00") {
		return nil, ErrPolicy
	}
	real, err := filepath.EvalSymlinks(base)
	if err != nil || real != filepath.Clean(base) {
		return nil, ErrPolicy
	}
	before, err := os.Lstat(base)
	if err != nil || !before.IsDir() {
		return nil, ErrPolicy
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		return nil, ErrPolicy
	}
	if err = rejectLinks(root, relative); err != nil {
		return nil, err
	}
	sub, err := root.OpenRoot(relative)
	if err != nil {
		return nil, err
	}
	return &Directory{root: sub}, nil
}
func (d *Directory) Close() error { return d.root.Close() }

func rejectLinks(root *os.Root, relative string) error {
	current := ""
	for _, part := range strings.Split(relative, "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrPolicy
		}
	}
	return nil
}
func (d *Directory) OpenFile(relative string) (*os.File, error) {
	if !fs.ValidPath(relative) || relative == "." || strings.ContainsAny(relative, "\\:\x00") {
		return nil, ErrPolicy
	}
	if err := rejectLinks(d.root, relative); err != nil {
		return nil, err
	}
	f, err := openSource(d.root, relative)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, ErrPolicy
	}
	return f, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func Digest(ctx context.Context, r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, r})
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func (d *Directory) Scan(ctx context.Context, role string, maxFileBytes int64) ([]service.AssetFileInput, error) {
	files := make([]service.AssetFileInput, 0)
	visited := 0
	err := fs.WalkDir(d.root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		visited++
		if visited > 10000 {
			return service.ErrAssetQuota
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return ErrPolicy
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return ErrPolicy
		}
		if len(files) >= 1000 {
			return service.ErrAssetQuota
		}
		f, err := d.OpenFile(name)
		if err != nil {
			return err
		}
		defer f.Close()
		before, err := f.Stat()
		if err != nil {
			return err
		}
		if before.Size() > maxFileBytes {
			return service.ErrAssetQuota
		}
		digest, n, err := Digest(ctx, io.LimitReader(f, before.Size()+1))
		if err != nil {
			return err
		}
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if n != before.Size() || after.Size() != before.Size() || !before.ModTime().Equal(after.ModTime()) {
			return ErrSourceChanged
		}
		contentType := mime.TypeByExtension(path.Ext(name))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		file := service.AssetFileInput{RelativePath: name, Role: role, SizeBytes: &n, SHA256: digest, ContentType: contentType}
		if err = service.ValidateAssetImportFile(file); err != nil {
			return err
		}
		files = append(files, file)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, service.ErrAssetInvalid
	}
	return files, nil
}
