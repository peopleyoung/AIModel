package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type CacheManager struct {
	Root        string
	MaxBytes    int64
	Concurrency int
	mu          sync.Mutex
	locks       map[string]*sync.Mutex
	active      map[string]int
}

func NewCacheManager(root string, maxBytes int64, concurrency int) *CacheManager {
	if concurrency < 1 {
		concurrency = 1
	}
	return &CacheManager{Root: root, MaxBytes: maxBytes, Concurrency: concurrency, locks: map[string]*sync.Mutex{}, active: map[string]int{}}
}

func (m *CacheManager) keyLock(key string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock := m.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		m.locks[key] = lock
	}
	return lock
}

func (m *CacheManager) Acquire(key string) func() {
	m.mu.Lock()
	m.active[key]++
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		if m.active[key] > 1 {
			m.active[key]--
		} else {
			delete(m.active, key)
		}
		m.mu.Unlock()
	}
}

func (m *CacheManager) Ensure(ctx context.Context, key string, manifest Manifest, download func(context.Context, FileEntry, *os.File, int64) error) (string, func(), error) {
	if key == "" || strings.ContainsAny(key, "/\\\x00") {
		return "", func() {}, fmt.Errorf("invalid cache key")
	}
	lock := m.keyLock(key)
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	release := m.Acquire(key)
	if err := os.MkdirAll(m.Root, 0750); err != nil {
		release()
		return "", func() {}, err
	}
	destination := filepath.Join(m.Root, key)
	if validCacheEntry(destination, manifest) {
		_ = os.Chtimes(destination, time.Now(), time.Now())
		return destination, release, nil
	}
	m.mu.Lock()
	shared := m.active[key] > 1
	m.mu.Unlock()
	if shared {
		release()
		return "", func() {}, fmt.Errorf("active immutable cache entry failed validation")
	}
	temporary := filepath.Join(m.Root, ".staging-"+key)
	err := os.MkdirAll(temporary, 0750)
	if err != nil {
		release()
		return "", func() {}, err
	}
	semaphore := make(chan struct{}, m.Concurrency)
	var wg sync.WaitGroup
	errors := make(chan error, len(manifest.Files))
	for _, file := range manifest.Files {
		file := file
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				errors <- ctx.Err()
				return
			}
			defer func() { <-semaphore }()
			if err := safeRelative(file.RelativePath); err != nil {
				errors <- err
				return
			}
			filePath := filepath.Join(temporary, filepath.FromSlash(file.RelativePath))
			if err := os.MkdirAll(filepath.Dir(filePath), 0750); err != nil {
				errors <- err
				return
			}
			partial := filePath + ".partial"
			handle, err := os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0640)
			if err != nil {
				errors <- err
				return
			}
			info, _ := handle.Stat()
			offset := int64(0)
			if info != nil && info.Size() <= file.Size {
				offset = info.Size()
			} else if info != nil && info.Size() > file.Size {
				if err := handle.Truncate(0); err != nil {
					_ = handle.Close()
					errors <- err
					return
				}
			}
			if offset == file.Size {
				if ok := verifyFile(handle, file); !ok {
					offset = 0
					_ = handle.Truncate(0)
				}
			}
			if offset < file.Size {
				if err := download(ctx, file, handle, offset); err != nil {
					_ = handle.Close()
					errors <- err
					return
				}
			}
			if !verifyFile(handle, file) {
				_ = handle.Close()
				errors <- fmt.Errorf("file integrity check failed for %s", file.RelativePath)
				return
			}
			_ = handle.Close()
			if err := os.Rename(partial, filePath); err != nil {
				errors <- err
			}
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			// Preserve .partial files in the deterministic staging directory so
			// the next attempt can resume with HTTP Range.
			release()
			return "", func() {}, err
		}
	}
	if err := writeManifestFiles(temporary, manifest); err != nil {
		release()
		return "", func() {}, err
	}
	if err := os.RemoveAll(destination); err != nil {
		release()
		return "", func() {}, err
	}
	if err := os.Rename(temporary, destination); err != nil {
		release()
		return "", func() {}, err
	}
	lock.Unlock()
	locked = false
	_ = m.Evict()
	return destination, release, nil
}

func validCacheEntry(root string, manifest Manifest) bool {
	for _, file := range manifest.Files {
		if err := safeRelative(file.RelativePath); err != nil {
			return false
		}
		path := filepath.Join(root, filepath.FromSlash(file.RelativePath))
		handle, err := os.Open(path)
		if err != nil || !verifyFile(handle, file) {
			if handle != nil {
				_ = handle.Close()
			}
			return false
		}
		_ = handle.Close()
	}
	return true
}

func verifyFile(handle *os.File, file FileEntry) bool {
	if handle == nil {
		return false
	}
	info, err := handle.Stat()
	if err != nil || info.Size() != file.Size {
		return false
	}
	if _, err := handle.Seek(0, io.SeekStart); err != nil {
		return false
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, handle); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), file.SHA256)
}

func writeManifestFiles(root string, manifest Manifest) error {
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "split_manifest.json"), data, 0640); err != nil {
		return err
	}
	if manifest.DataYAML != "" {
		if err := os.WriteFile(filepath.Join(root, "data.yaml"), []byte(manifest.DataYAML), 0640); err != nil {
			return err
		}
	}
	return nil
}

// BuildReadOnlyView creates the split-specific image and label trees as
// relative symlinks into the verified immutable cache files. It never copies or
// rewrites source bytes, so multiple jobs can safely share one cache entry.
func BuildReadOnlyView(root string, manifest Manifest, viewRoot string, mountPaths ...string) error {
	if viewRoot == "" {
		viewRoot = root
	}
	viewMount, cacheMount := viewRoot, root
	if len(mountPaths) > 0 && mountPaths[0] != "" {
		viewMount = mountPaths[0]
	}
	if len(mountPaths) > 1 && mountPaths[1] != "" {
		cacheMount = mountPaths[1]
	}
	if err := os.MkdirAll(viewRoot, 0750); err != nil {
		return err
	}
	for _, file := range manifest.Files {
		if file.Split == "" || (file.Split != "train" && file.Split != "val" && file.Split != "test") {
			continue
		}
		if err := safeRelative(file.RelativePath); err != nil {
			return err
		}
		relative := filepath.ToSlash(file.RelativePath)
		kind, base := "files", relative
		if strings.HasPrefix(relative, "images/") || strings.HasPrefix(relative, "labels/") {
			parts := strings.Split(relative, "/")
			kind, base = parts[0], strings.Join(parts[1:], "/")
			if len(parts) > 2 && (parts[1] == "train" || parts[1] == "val" || parts[1] == "test") {
				base = strings.Join(parts[2:], "/")
			}
		}
		destination := filepath.Join(viewRoot, kind, file.Split, filepath.FromSlash(base))
		if err := os.MkdirAll(filepath.Dir(destination), 0750); err != nil {
			return err
		}
		viewRelative, err := filepath.Rel(viewRoot, destination)
		if err != nil {
			return err
		}
		containerDestination := filepath.Join(viewMount, viewRelative)
		containerSource := filepath.Join(cacheMount, filepath.FromSlash(relative))
		target, err := filepath.Rel(filepath.Dir(containerDestination), containerSource)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, destination); err != nil && !os.IsExist(err) {
			return err
		}
	}
	if manifest.DataYAML != "" && filepath.Clean(viewRoot) != filepath.Clean(root) {
		if err := os.WriteFile(filepath.Join(viewRoot, "data.yaml"), []byte(manifest.DataYAML), 0640); err != nil {
			return err
		}
	}
	if data, err := json.Marshal(manifest); err == nil && filepath.Clean(viewRoot) != filepath.Clean(root) {
		if err := os.WriteFile(filepath.Join(viewRoot, "split_manifest.json"), data, 0640); err != nil {
			return err
		}
	} else {
		return err
	}
	return nil
}

func safeRelative(value string) error {
	clean := filepath.ToSlash(filepath.Clean(value))
	if value == "" || clean == "." || strings.HasPrefix(clean, "/") || clean != value || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") || strings.ContainsRune(clean, '\x00') {
		return fmt.Errorf("invalid relative path")
	}
	return nil
}

func (m *CacheManager) Evict() error {
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		return err
	}
	type entry struct {
		path  string
		size  int64
		atime time.Time
		key   string
	}
	items := make([]entry, 0)
	var total int64
	for _, item := range entries {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".cache-") || strings.HasPrefix(item.Name(), ".staging-") {
			continue
		}
		key := item.Name()
		lock := m.keyLock(key)
		lock.Lock()
		m.mu.Lock()
		busy := m.active[key] > 0
		m.mu.Unlock()
		if busy {
			lock.Unlock()
			continue
		}
		root := filepath.Join(m.Root, key)
		var size int64
		_ = filepath.Walk(root, func(_ string, info os.FileInfo, walkErr error) error {
			if walkErr == nil && info != nil && !info.IsDir() {
				size += info.Size()
			}
			return nil
		})
		info, _ := item.Info()
		at := time.Time{}
		if info != nil {
			at = info.ModTime()
		}
		items = append(items, entry{root, size, at, key})
		total += size
		lock.Unlock()
	}
	sort.Slice(items, func(i, j int) bool { return items[i].atime.Before(items[j].atime) })
	for _, item := range items {
		if total <= m.MaxBytes {
			break
		}
		lock := m.keyLock(item.key)
		lock.Lock()
		m.mu.Lock()
		busy := m.active[item.key] > 0
		m.mu.Unlock()
		if busy {
			lock.Unlock()
			continue
		}
		if err := os.RemoveAll(item.path); err != nil {
			lock.Unlock()
			return err
		}
		total -= item.size
		lock.Unlock()
	}
	return nil
}
