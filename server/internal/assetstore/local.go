package assetstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

type localBackend struct{ root *os.Root }

// NewLocal is for development or an explicitly single-host deployment. Its
// root must be private and distinct from the publicly served attachment root.
// os.Root confines all operations, including symlink traversal, to that root.
func NewLocal(dir string) (*Store, error) {
	if dir == "" {
		return nil, ErrInvalid
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&0077 != 0 {
		return nil, fmt.Errorf("asset storage root must be a private directory: %w", ErrInvalid)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"objects", "uploads"} {
		if err = root.MkdirAll(name, 0700); err != nil {
			_ = root.Close()
			return nil, err
		}
	}
	return &Store{id: identity("local", abs), b: &localBackend{root: root}}, nil
}

func randomID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (l *localBackend) start(ctx context.Context, key string) (string, error) {
	id, err := randomID()
	if err != nil {
		return "", err
	}
	dir := "uploads/" + id
	if err = l.root.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	file, err := l.root.OpenFile(dir+"/key", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = l.root.RemoveAll(dir)
		return "", err
	}
	_, writeErr := io.WriteString(file, key)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err = errors.Join(writeErr, syncErr, closeErr, l.syncDir(dir), l.syncDir("uploads")); err != nil {
		_ = l.root.RemoveAll(dir)
		return "", err
	}
	return id, nil
}

func (l *localBackend) walkUploads(ctx context.Context, key string, visit func(string) error) error {
	dir, err := l.root.Open("uploads")
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, readErr := dir.ReadDir(100)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() || len(entry.Name()) != 32 {
				continue
			}
			if _, err = hex.DecodeString(entry.Name()); err != nil {
				continue
			}
			_, err = l.uploadDir(Upload{Key: key, ID: entry.Name()})
			if errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if err = visit(entry.Name()); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func (l *localBackend) uploadDir(u Upload) (string, error) {
	if len(u.ID) != 32 {
		return "", ErrInvalid
	}
	if _, err := hex.DecodeString(u.ID); err != nil {
		return "", ErrInvalid
	}
	dir := "uploads/" + u.ID
	file, err := l.root.Open(dir + "/key")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", err
	}
	defer file.Close()
	key, err := io.ReadAll(io.LimitReader(file, 1025))
	if err != nil {
		return "", err
	}
	if string(key) != u.Key {
		return "", ErrInvalid
	}
	return dir, nil
}

func partName(p Part) string { return fmt.Sprintf("%05d-%s.part", p.Number, p.SHA256) }

func (l *localBackend) put(ctx context.Context, u Upload, p Part, body io.Reader) (string, error) {
	dir, err := l.uploadDir(u)
	if err != nil {
		return "", err
	}
	tmp, file, err := l.tempFile(dir)
	if err != nil {
		return "", err
	}
	defer l.root.Remove(tmp)
	_, copyErr := io.Copy(file, &contextReader{ctx: ctx, src: body})
	syncErr := file.Sync()
	closeErr := file.Close()
	if err = errors.Join(copyErr, syncErr, closeErr, ctx.Err()); err != nil {
		return "", err
	}
	if err = l.root.Rename(tmp, dir+"/"+partName(p)); err != nil {
		return "", err
	}
	if err = l.syncDir(dir); err != nil {
		return "", err
	}
	return p.SHA256, nil
}

func (l *localBackend) tempFile(dir string) (string, *os.File, error) {
	id, err := randomID()
	if err != nil {
		return "", nil, err
	}
	name := dir + "/" + id + ".tmp"
	file, err := l.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	return name, file, err
}

func (l *localBackend) complete(ctx context.Context, u Upload, parts []Part) error {
	dir, err := l.uploadDir(u)
	if err != nil {
		return err
	}
	key := "objects/" + u.Key
	if err = l.root.MkdirAll(path.Dir(key), 0700); err != nil {
		return err
	}
	tmp, file, err := l.tempFile(path.Dir(key))
	if err != nil {
		return err
	}
	defer l.root.Remove(tmp)
	for _, p := range parts {
		if p.ETag != p.SHA256 {
			_ = file.Close()
			return ErrIntegrity
		}
		part, openErr := l.root.Open(dir + "/" + partName(p))
		if openErr != nil {
			_ = file.Close()
			if errors.Is(openErr, fs.ErrNotExist) {
				return ErrNotFound
			}
			return openErr
		}
		reader := &checkedReader{ctx: ctx, src: part, hash: sha256.New(), expected: ObjectSpec{Size: p.Size, SHA256: p.SHA256}}
		_, copyErr := io.Copy(file, reader)
		closeErr := part.Close()
		if err = errors.Join(copyErr, closeErr); err != nil {
			_ = file.Close()
			return err
		}
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if err = errors.Join(syncErr, closeErr, ctx.Err()); err != nil {
		return err
	}
	// Link is no-replace, unlike Rename: another upload cannot overwrite a
	// previously sealed key. Seal handles a racing successful completion.
	if err = l.root.Link(tmp, key); err != nil {
		return err
	}
	for dir := path.Dir(key); ; dir = path.Dir(dir) {
		if err = l.syncDir(dir); err != nil {
			return err
		}
		if dir == "." {
			break
		}
	}
	return nil
}

func (l *localBackend) abort(ctx context.Context, u Upload) error {
	dir, err := l.uploadDir(u)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = l.root.RemoveAll(dir); err != nil {
		return err
	}
	return l.syncDir("uploads")
}

type sectionReadCloser struct {
	*io.SectionReader
	file *os.File
}

func (r *sectionReadCloser) Close() error { return r.file.Close() }

func (l *localBackend) open(ctx context.Context, key string, span *ByteRange) (io.ReadCloser, error) {
	file, err := l.root.Open("objects/" + key)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		return nil, ErrInvalid
	}
	if span == nil {
		return file, nil
	}
	if span.Offset >= info.Size() || span.Length > info.Size()-span.Offset {
		_ = file.Close()
		return nil, ErrInvalid
	}
	return &sectionReadCloser{SectionReader: io.NewSectionReader(file, span.Offset, span.Length), file: file}, nil
}

func (l *localBackend) remove(ctx context.Context, key string) error {
	err := l.root.Remove("objects/" + key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return l.syncDir(path.Dir("objects/" + key))
}

func (l *localBackend) syncDir(dir string) error {
	file, err := l.root.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func (l *localBackend) close() error { return l.root.Close() }
