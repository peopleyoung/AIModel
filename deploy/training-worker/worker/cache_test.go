package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheEnsureDownloadsAndReusesImmutableFile(t *testing.T) {
	root := t.TempDir()
	data := []byte("dataset")
	digest := sha256.Sum256(data)
	manifest := Manifest{ManifestDigest: "manifest", Files: []FileEntry{{FileID: "f1", RelativePath: "images/a.jpg", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Split: "train"}}}
	calls := 0
	cache := NewCacheManager(root, 1<<20, 2)
	path, release, err := cache.Ensure(context.Background(), "key", manifest, func(_ context.Context, _ FileEntry, file *os.File, offset int64) error {
		calls++
		_, err := file.WriteAt(data[offset:], offset)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if calls != 1 {
		t.Fatalf("downloads = %d", calls)
	}
	if _, err := os.Stat(filepath.Join(path, "images", "a.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, release, err := cache.Ensure(context.Background(), "key", manifest, func(context.Context, FileEntry, *os.File, int64) error { t.Fatal("cache miss"); return nil }); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}

func TestCacheRetainsDeterministicPartialForRangeResume(t *testing.T) {
	root := t.TempDir()
	data := []byte("resumable-data")
	digest := sha256.Sum256(data)
	manifest := Manifest{ManifestDigest: "manifest", Files: []FileEntry{{FileID: "f1", RelativePath: "images/a.jpg", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Split: "train"}}}
	cache := NewCacheManager(root, 1<<20, 1)
	_, release, err := cache.Ensure(context.Background(), "manifest", manifest, func(_ context.Context, _ FileEntry, file *os.File, offset int64) error {
		_, _ = file.WriteAt(data[:4], offset)
		return io.ErrUnexpectedEOF
	})
	if err == nil {
		release()
		t.Fatal("expected interrupted download")
	}
	partial := filepath.Join(root, ".staging-manifest", "images", "a.jpg.partial")
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("partial file was removed: %v", err)
	}
	_, release, err = cache.Ensure(context.Background(), "manifest", manifest, func(_ context.Context, _ FileEntry, file *os.File, offset int64) error {
		if offset != 4 {
			t.Fatalf("resume offset = %d", offset)
		}
		_, err := file.WriteAt(data[offset:], offset)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestBuildReadOnlyViewNormalizesExistingSplitPrefix(t *testing.T) {
	root := t.TempDir()
	view := filepath.Join(t.TempDir(), "view")
	data := []byte("image")
	digest := sha256.Sum256(data)
	manifest := Manifest{DataYAML: "train: images/train", Files: []FileEntry{{RelativePath: "images/train/sample.jpg", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Split: "val"}}}
	if err := os.MkdirAll(filepath.Join(root, "images", "train"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "images", "train", "sample.jpg"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := BuildReadOnlyView(root, manifest, view); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(view, "images", "val", "sample.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(view, "images", "val", "train", "sample.jpg")); err == nil {
		t.Fatal("unexpected nested train prefix")
	}
}

func TestBuildReadOnlyViewLinksAcrossIndependentContainerMounts(t *testing.T) {
	containerRoot := t.TempDir()
	cacheMount := filepath.Join(containerRoot, "cache")
	viewMount := filepath.Join(containerRoot, "view")
	if err := os.MkdirAll(filepath.Join(cacheMount, "images", "train"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cacheMount, "labels", "train"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"images/train/a.jpg": "image", "labels/train/a.txt": "label"} {
		if err := os.WriteFile(filepath.Join(cacheMount, filepath.FromSlash(name)), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := Manifest{Files: []FileEntry{{RelativePath: "images/train/a.jpg", Split: "train"}, {RelativePath: "labels/train/a.txt", Split: "train"}}}
	if err := BuildReadOnlyView(cacheMount, manifest, viewMount, viewMount, cacheMount); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"images/train/a.jpg", "labels/train/a.txt"} {
		viewPath := filepath.Join(viewMount, filepath.FromSlash(name))
		got, err := os.ReadFile(viewPath)
		if err != nil {
			t.Fatalf("view link %s is broken: %v", name, err)
		}
		resolved, err := filepath.EvalSymlinks(viewPath)
		if err != nil {
			t.Fatalf("resolve view link %s: %v", name, err)
		}
		if want := filepath.Join(cacheMount, filepath.FromSlash(name)); resolved != want {
			t.Fatalf("view link %s resolves to %q, want %q", name, resolved, want)
		}
		if string(got) != map[string]string{"images/train/a.jpg": "image", "labels/train/a.txt": "label"}[name] {
			t.Fatalf("unexpected link target content for %s", name)
		}
	}
}

func TestBuildReadOnlyViewCreatesStandardYOLOImageAndLabelSplits(t *testing.T) {
	root := t.TempDir()
	view := filepath.Join(t.TempDir(), "view")
	files := []struct {
		path string
		data string
	}{
		{path: "images/sample.jpg", data: "image"},
		{path: "labels/sample.txt", data: "0 0.5 0.5 0.2 0.2\n"},
	}
	entries := make([]FileEntry, 0, len(files))
	for _, file := range files {
		absolute := filepath.Join(root, filepath.FromSlash(file.path))
		if err := os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte(file.data), 0600); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(file.data))
		entries = append(entries, FileEntry{RelativePath: file.path, Size: int64(len(file.data)), SHA256: hex.EncodeToString(digest[:]), Split: "val"})
	}
	if err := BuildReadOnlyView(root, Manifest{Files: entries}, view); err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"images/val/sample.jpg", "labels/val/sample.txt"} {
		got, err := os.ReadFile(filepath.Join(view, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("read standard YOLO view path %s: %v", relative, err)
		}
		if len(got) == 0 {
			t.Errorf("standard YOLO view path %s is empty", relative)
		}
	}
}

func TestEvictSkipsActiveStagingDirectory(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, ".staging-active")
	if err := os.MkdirAll(staging, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "x.partial"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	cache := NewCacheManager(root, 0, 1)
	release := cache.Acquire("active")
	defer release()
	if err := cache.Evict(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(staging, "x.partial")); err != nil {
		t.Fatalf("active partial was evicted: %v", err)
	}
}

func TestCacheTruncatesOversizedPartialBeforeRetry(t *testing.T) {
	root := t.TempDir()
	data := []byte("small")
	digest := sha256.Sum256(data)
	manifest := Manifest{Files: []FileEntry{{FileID: "f", RelativePath: "a.bin", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}}}
	staging := filepath.Join(root, ".staging-k")
	if err := os.MkdirAll(staging, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "a.bin.partial"), []byte("old-too-long-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	cache := NewCacheManager(root, 1<<20, 1)
	_, release, err := cache.Ensure(context.Background(), "k", manifest, func(_ context.Context, _ FileEntry, file *os.File, offset int64) error {
		if offset != 0 {
			t.Fatalf("oversized partial resume offset = %d", offset)
		}
		_, err := file.WriteAt(data, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestCacheDoesNotReplaceCorruptEntryWhileAnotherJobUsesIt(t *testing.T) {
	root := t.TempDir()
	data := []byte("immutable")
	digest := sha256.Sum256(data)
	manifest := Manifest{Files: []FileEntry{{RelativePath: "images/a.jpg", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}}}
	cache := NewCacheManager(root, 1<<20, 1)
	path, release, err := cache.Ensure(context.Background(), "shared", manifest, func(_ context.Context, _ FileEntry, file *os.File, offset int64) error {
		_, writeErr := file.WriteAt(data[offset:], offset)
		return writeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(filepath.Join(path, "images", "a.jpg"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, release, err := cache.Ensure(context.Background(), "shared", manifest, func(context.Context, FileEntry, *os.File, int64) error {
		t.Fatal("active cache replacement must not begin a download")
		return nil
	}); err == nil {
		release()
		t.Fatal("expected active immutable cache validation failure")
	}
	if _, err := os.Stat(filepath.Join(path, "images", "a.jpg")); err != nil {
		t.Fatalf("active cache directory was removed: %v", err)
	}
}
