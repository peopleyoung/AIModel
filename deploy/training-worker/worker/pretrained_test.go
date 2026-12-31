package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func pretrainedDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func TestSafePretrainedFilename(t *testing.T) {
	for _, filename := range []string{"../weights.pt", "..\\weights.pt", "weights/part.pt", "weights?.pt", "weights pt"} {
		if safePretrainedFilename(filename) {
			t.Errorf("accepted unsafe pretrained filename %q", filename)
		}
	}
	for _, filename := range []string{"yolo11n.pt", "model-v2_1.pt"} {
		if !safePretrainedFilename(filename) {
			t.Errorf("rejected safe pretrained filename %q", filename)
		}
	}
}

func writePretrainedRecipe(t *testing.T, pretrainedDir, digest string) {
	t.Helper()
	manifest, err := json.Marshal(PretrainedManifest{Weights: []PretrainedWeight{{ModelSpec: "yolo11n", TaskType: "yolo_detect", Filename: "yolo11n.pt", SHA256: digest}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pretrainedDir, "PRETRAINED_WEIGHTS_MANIFEST.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsurePretrainedLocalHitSkipsDownload(t *testing.T) {
	dir := t.TempDir()
	data := []byte("cached weights")
	digest := pretrainedDigest(data)
	if err := os.WriteFile(filepath.Join(dir, "yolo11n.pt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	writePretrainedRecipe(t, dir, digest)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected download request %s", r.URL.Path)
	}))
	defer server.Close()
	worker := &Worker{Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "token"}, Client: testClient(server.URL)}
	worker.Config.PretrainedDir = dir
	if err := worker.ensurePretrained(context.Background(), testClaim(), []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect","pretrained":true}`)); err != nil {
		t.Fatal(err)
	}
}

func TestEnsurePretrainedDownloadsAndAtomicallyUpdatesManifest(t *testing.T) {
	dir := t.TempDir()
	data := []byte("downloaded weights")
	digest := pretrainedDigest(data)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer node-token" || r.Header.Get("X-Training-Worker-ID") != "worker" {
			t.Fatalf("worker authentication headers missing")
		}
		switch r.URL.Path {
		case "/api/training-workers/v1/pretrained/manifest":
			_ = json.NewEncoder(w).Encode(PretrainedManifest{Weights: []PretrainedWeight{{ModelSpec: "yolo11n", TaskType: "yolo_detect", Filename: "yolo11n.pt", SHA256: digest}}})
		case "/api/training-workers/v1/pretrained/files/yolo11n.pt":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := testClient(server.URL)
	client.Config.Token = "node-token"
	worker := &Worker{Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", PretrainedDir: dir}, Client: client}
	if err := worker.ensurePretrained(context.Background(), testClaim(), []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect","pretrained":true}`)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "yolo11n.pt"))
	if err != nil || string(got) != string(data) {
		t.Fatalf("downloaded weights = %q, err=%v", got, err)
	}
	manifest, err := loadPretrainedManifest(filepath.Join(dir, "PRETRAINED_WEIGHTS_MANIFEST.json"))
	if err != nil || len(manifest.Weights) != 1 || manifest.Weights[0].SHA256 != digest {
		t.Fatalf("updated manifest = %#v, err=%v", manifest, err)
	}
}

func TestEnsurePretrainedRejectsSHA256Mismatch(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/training-workers/v1/pretrained/manifest" {
			_ = json.NewEncoder(w).Encode(PretrainedManifest{Weights: []PretrainedWeight{{ModelSpec: "yolo11n", TaskType: "yolo_detect", Filename: "yolo11n.pt", SHA256: pretrainedDigest([]byte("expected"))}}})
			return
		}
		_, _ = w.Write([]byte("wrong"))
	}))
	defer server.Close()
	client := testClient(server.URL)
	client.Config.Token = "node-token"
	worker := &Worker{Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", PretrainedDir: dir}, Client: client}
	if err := worker.ensurePretrained(context.Background(), testClaim(), []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect","pretrained":true}`)); err == nil {
		t.Fatal("accepted a pretrained file with the wrong sha256")
	}
	if _, err := os.Stat(filepath.Join(dir, "yolo11n.pt")); !os.IsNotExist(err) {
		t.Fatalf("mismatched weights were installed, stat err=%v", err)
	}
}

func TestDownloadPretrainedFileRecoversFromInvalidResumeRange(t *testing.T) {
	dir := t.TempDir()
	data := []byte("fresh weights after invalid resume")
	digest := pretrainedDigest(data)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/training-workers/v1/pretrained/manifest" {
			_ = json.NewEncoder(w).Encode(PretrainedManifest{Weights: []PretrainedWeight{{ModelSpec: "yolo11n", TaskType: "yolo_detect", Filename: "yolo11n.pt", SHA256: digest}}})
			return
		}
		if r.URL.Path != "/api/training-workers/v1/pretrained/files/yolo11n.pt" {
			http.NotFound(w, r)
			return
		}
		if requests.Add(1) == 1 {
			if got := r.Header.Get("Range"); got == "" {
				t.Errorf("initial resume request omitted range")
			}
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if got := r.Header.Get("Range"); got != "" {
			t.Errorf("recovered request retained range %q", got)
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	client := testClient(server.URL)
	client.Config.Token = "node-token"
	worker := &Worker{Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", PretrainedDir: dir}, Client: client}
	if err := os.WriteFile(filepath.Join(dir, "PRETRAINED_WEIGHTS_MANIFEST.json"), []byte(`{"weights":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(dir, "yolo11n.pt.partial")
	if err := os.WriteFile(partial, []byte("stale partial data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := worker.ensurePretrained(context.Background(), testClaim(), []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect","pretrained":true}`)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "yolo11n.pt"))
	if err != nil || string(got) != string(data) {
		t.Fatalf("recovered weights = %q, err=%v", got, err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial file remains after atomic install, stat err=%v", err)
	}
}

func TestEnsurePretrainedSerializesConcurrentDownloads(t *testing.T) {
	dir := t.TempDir()
	data := []byte("concurrent worker weights")
	digest := pretrainedDigest(data)
	var manifestRequests atomic.Int32
	var fileRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/training-workers/v1/pretrained/manifest":
			manifestRequests.Add(1)
			_ = json.NewEncoder(w).Encode(PretrainedManifest{Weights: []PretrainedWeight{{ModelSpec: "yolo11n", TaskType: "yolo_detect", Filename: "yolo11n.pt", SHA256: digest}}})
		case "/api/training-workers/v1/pretrained/files/yolo11n.pt":
			fileRequests.Add(1)
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := testClient(server.URL)
	client.Config.Token = "node-token"
	worker := &Worker{Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", PretrainedDir: dir}, Client: client}
	recipe := []byte(`{"model_spec":"yolo11n","task_type":"yolo_detect","pretrained":true}`)
	results := make(chan error, 2)
	var group sync.WaitGroup
	group.Add(2)
	for range 2 {
		go func() {
			defer group.Done()
			results <- worker.ensurePretrained(context.Background(), testClaim(), recipe)
		}()
	}
	group.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := fileRequests.Load(); got != 1 {
		t.Fatalf("concurrent calls downloaded %d copies, want 1", got)
	}
	if got := manifestRequests.Load(); got != 1 {
		t.Fatalf("concurrent calls fetched %d manifests, want 1", got)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "yolo11n.pt")); err != nil || string(got) != string(data) {
		t.Fatalf("concurrent final weights = %q, err=%v", got, err)
	}
}
