package assetstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/assetstore"
)

func spec(body string) assetstore.ObjectSpec {
	h := sha256.Sum256([]byte(body))
	return assetstore.ObjectSpec{Size: int64(len(body)), SHA256: hex.EncodeToString(h[:])}
}

func local(t *testing.T) (*assetstore.Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private-assets")
	s, err := assetstore.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func start(t *testing.T, s *assetstore.Store, key string) assetstore.Upload {
	t.Helper()
	u, err := s.Start(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func part(t *testing.T, s *assetstore.Store, u assetstore.Upload, number int32, body string) assetstore.Part {
	t.Helper()
	p, err := s.PutPart(context.Background(), u, number, spec(body), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, s *assetstore.Store, key string, span *assetstore.ByteRange) string {
	t.Helper()
	body, err := s.Open(context.Background(), key, span)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLocalResumeSealReadAndAbort(t *testing.T) {
	ctx := context.Background()
	s, dir := local(t)
	const key = "workspaces/ws/assets/a/versions/v/object"
	u := start(t, s, key)
	p := part(t, s, u, 1, "weights")
	// Only the application ledger needs serializing. The adapter keeps no
	// process-local upload state and can resume after being reconstructed.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := assetstore.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.ID() != u.StoreID {
		t.Fatal("restart changed the storage identity")
	}
	receipt, err := restarted.Seal(ctx, u, []assetstore.Part{p}, spec("weights"))
	if err != nil || receipt.StoreID != restarted.ID() || receipt.Key != key || receipt.ObjectSpec != spec("weights") {
		t.Fatalf("receipt=%+v error=%v", receipt, err)
	}
	if got := read(t, restarted, key, &assetstore.ByteRange{Offset: 1, Length: 3}); got != "eig" {
		t.Fatalf("range = %q", got)
	}
	if err := restarted.Abort(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Abort(ctx, u); err != nil {
		t.Fatal("abort must be idempotent:", err)
	}
	if _, err := restarted.Seal(ctx, u, []assetstore.Part{p}, spec("weights")); err != nil {
		t.Fatal("lost completion response must be recoverable:", err)
	}
	if got := read(t, restarted, key, nil); got != "weights" {
		t.Fatalf("abort removed the sealed object: %q", got)
	}
	info, err := os.Stat(filepath.Join(dir, "objects", key))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("sealed object is not private: %v %v", info, err)
	}
	if err := restarted.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Delete(ctx, key); err != nil {
		t.Fatal("delete must be idempotent:", err)
	}
	if _, err := restarted.Open(ctx, key, nil); !errors.Is(err, assetstore.ErrNotFound) {
		t.Fatalf("deleted object: %v", err)
	}
}

func TestLocalRejectsBadPartsWithoutReplacingGoodBytes(t *testing.T) {
	s, _ := local(t)
	u := start(t, s, "version/blob")
	p := part(t, s, u, 1, "good")
	for _, bad := range []string{"evil", "goo", "good-extra"} {
		_, err := s.PutPart(context.Background(), u, 1, spec("good"), strings.NewReader(bad))
		if !errors.Is(err, assetstore.ErrIntegrity) {
			t.Errorf("accepted incorrect part %q: %v", bad, err)
		}
	}
	if _, err := s.Seal(context.Background(), u, []assetstore.Part{p}, spec("good")); err != nil {
		t.Fatal("bad retries replaced a good staged part:", err)
	}
	if got := read(t, s, u.Key, nil); got != "good" {
		t.Fatalf("object = %q", got)
	}
}

func TestLocalSealedKeysAreImmutable(t *testing.T) {
	s, _ := local(t)
	ctx := context.Background()
	u1 := start(t, s, "fixed/key")
	p1 := part(t, s, u1, 1, "original")
	if _, err := s.Seal(ctx, u1, []assetstore.Part{p1}, spec("original")); err != nil {
		t.Fatal(err)
	}
	u2 := start(t, s, "fixed/key")
	p2 := part(t, s, u2, 1, "changed")
	if _, err := s.Seal(ctx, u2, []assetstore.Part{p2}, spec("changed")); !errors.Is(err, assetstore.ErrIntegrity) {
		t.Fatalf("replaced immutable bytes: %v", err)
	}
	if read(t, s, u1.Key, nil) != "original" {
		t.Fatal("original object changed")
	}
}

func TestLocalConcurrentSealIsIdempotent(t *testing.T) {
	s, _ := local(t)
	u := start(t, s, "version/concurrent")
	p := part(t, s, u, 1, "weights")
	gate := make(chan struct{})
	results := make(chan error, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			<-gate
			_, err := s.Seal(context.Background(), u, []assetstore.Part{p}, spec("weights"))
			results <- err
		})
	}
	close(gate)
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Error("concurrent completion failed:", err)
		}
	}
	if read(t, s, u.Key, nil) != "weights" {
		t.Fatal("concurrent completion changed bytes")
	}
}

func TestLocalDetectsMissingOrCorruptedStaging(t *testing.T) {
	s, dir := local(t)
	ctx := context.Background()
	u := start(t, s, "asset/object")
	missing := assetstore.Part{Number: 1, Size: 4, SHA256: spec("data").SHA256, ETag: spec("data").SHA256}
	if _, err := s.Seal(ctx, u, []assetstore.Part{missing}, spec("data")); !errors.Is(err, assetstore.ErrNotFound) {
		t.Fatalf("missing part: %v", err)
	}
	p := part(t, s, u, 1, "data")
	files, err := filepath.Glob(filepath.Join(dir, "uploads", u.ID, "*.part"))
	if err != nil || len(files) != 1 {
		t.Fatalf("staged parts: %v %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("evil"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(ctx, u, []assetstore.Part{p}, spec("data")); !errors.Is(err, assetstore.ErrIntegrity) {
		t.Fatalf("corrupted part: %v", err)
	}
	if _, err := s.Open(ctx, u.Key, nil); !errors.Is(err, assetstore.ErrNotFound) {
		t.Fatalf("failed seal exposed an object: %v", err)
	}
}

func TestStorageValidatesKeysScopesPartsAndRanges(t *testing.T) {
	s, _ := local(t)
	other, _ := local(t)
	ctx := context.Background()
	for _, key := range []string{"", ".", "../private", "/etc/passwd", "a/../b", "a//b", `C:\weights`, "a?\x00", "x\nheader"} {
		if _, err := s.Start(ctx, key); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("start accepted key %q: %v", key, err)
		}
		if _, err := s.Open(ctx, key, nil); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("read accepted key %q: %v", key, err)
		}
		if err := s.Delete(ctx, key); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("delete accepted key %q: %v", key, err)
		}
	}
	u := start(t, s, "version/file")
	if _, err := other.PutPart(ctx, u, 1, spec("data"), strings.NewReader("data")); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("upload crossed storage configuration:", err)
	}
	wrongKey := u
	wrongKey.Key = "another/file"
	if _, err := s.PutPart(ctx, wrongKey, 1, spec("data"), strings.NewReader("data")); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("upload ID was not bound to its key:", err)
	}
	for _, number := range []int32{0, assetstore.MaxParts + 1} {
		if _, err := s.PutPart(ctx, u, number, spec("data"), strings.NewReader("data")); !errors.Is(err, assetstore.ErrInvalid) {
			t.Fatal("invalid part number:", err)
		}
	}
	if _, err := s.PutPart(ctx, u, 1, assetstore.ObjectSpec{Size: assetstore.MaxPartSize + 1, SHA256: spec("data").SHA256}, strings.NewReader("data")); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("unbounded part accepted:", err)
	}
	p := part(t, s, u, 1, "data")
	for _, parts := range [][]assetstore.Part{nil, {p, p}, {{Number: 2, Size: 4, SHA256: p.SHA256, ETag: p.ETag}}} {
		if _, err := s.Seal(ctx, u, parts, spec("data")); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("invalid part list accepted: %v", err)
		}
	}
	if _, err := s.Seal(ctx, u, []assetstore.Part{p}, spec("data")); err != nil {
		t.Fatal(err)
	}
	for _, span := range []*assetstore.ByteRange{{Offset: -1, Length: 1}, {Offset: 0, Length: 0}, {Offset: 4, Length: 1}, {Offset: 0, Length: 5}, {Offset: 1<<63 - 1, Length: 1}} {
		if body, err := s.Open(ctx, u.Key, span); err == nil {
			_ = body.Close()
			t.Errorf("invalid range accepted: %+v", span)
		}
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	if len(p) > 64<<10 {
		return 0, errors.New("storage requested an unbounded buffer")
	}
	clear(p)
	return len(p), nil
}

func TestLocalStreamsMultiplePartsAndEmptyObjects(t *testing.T) {
	s, _ := local(t)
	ctx := context.Background()
	u := start(t, s, "large/object")
	first := assetstore.ObjectSpec{Size: assetstore.MinPartSize}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(zeroReader{}, first.Size)); err != nil {
		t.Fatal(err)
	}
	first.SHA256 = hex.EncodeToString(h.Sum(nil))
	p1, err := s.PutPart(ctx, u, 1, first, io.LimitReader(zeroReader{}, first.Size))
	if err != nil {
		t.Fatal(err)
	}
	p2 := part(t, s, u, 2, "tail")
	_, _ = h.Write([]byte("tail"))
	expected := assetstore.ObjectSpec{Size: first.Size + 4, SHA256: hex.EncodeToString(h.Sum(nil))}
	if _, err := s.Seal(ctx, u, []assetstore.Part{p1, p2}, expected); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s, u.Key, &assetstore.ByteRange{Offset: first.Size - 1, Length: 5}); !bytes.Equal([]byte(got), []byte{0, 't', 'a', 'i', 'l'}) {
		t.Fatalf("cross-part range = %q", got)
	}
	empty := start(t, s, "empty/object")
	p := part(t, s, empty, 1, "")
	if _, err := s.Seal(ctx, empty, []assetstore.Part{p}, spec("")); err != nil {
		t.Fatal(err)
	}
	if read(t, s, empty.Key, nil) != "" {
		t.Fatal("empty object has content")
	}
}

func TestLocalRejectsPublicRootAndSymlinkEscapes(t *testing.T) {
	public := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(public, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := assetstore.NewLocal(public); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatalf("accepted publicly readable root: %v", err)
	}
	s, dir := local(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "objects", "escape")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if body, err := s.Open(context.Background(), "escape/secret", nil); err == nil {
		_ = body.Close()
		t.Fatal("read escaped the private root")
	}
	u := start(t, s, "escape/new")
	p := part(t, s, u, 1, "data")
	if _, err := s.Seal(context.Background(), u, []assetstore.Part{p}, spec("data")); err == nil {
		t.Fatal("seal escaped the private root")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created outside object: %v", err)
	}
}

func TestLocalHonorsCancellation(t *testing.T) {
	s, _ := local(t)
	ctx, cancel := context.WithCancel(context.Background())
	u := start(t, s, "file")
	p := part(t, s, u, 1, "data")
	if _, err := s.Seal(ctx, u, []assetstore.Part{p}, spec("data")); err != nil {
		t.Fatal(err)
	}
	body, err := s.Open(ctx, u.Key, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	cancel()
	if _, err := body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal("open reader ignored cancellation:", err)
	}
	if _, err := s.Start(ctx, "new"); !errors.Is(err, context.Canceled) {
		t.Fatal("start ignored cancellation:", err)
	}
	if _, err := s.PutPart(ctx, u, 1, spec("data"), strings.NewReader("data")); !errors.Is(err, context.Canceled) {
		t.Fatal("part ignored cancellation:", err)
	}
	if err := s.Abort(ctx, u); !errors.Is(err, context.Canceled) {
		t.Fatal("abort ignored cancellation:", err)
	}
}
