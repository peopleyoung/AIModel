package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func testClient(serverURL string) *Client {
	return &Client{Config: Config{BaseURL: serverURL, WorkerID: "worker", Generation: 1, Token: "node-token"}, HTTP: &http.Client{}}
}

func testClaim() *Claim {
	return &Claim{Job: Job{ID: "job-1", Version: 1}, ClaimToken: "claim-token", ExecutionToken: "execution-token"}
}

func TestClientLeaseAndProgressSynchronizeVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/training-workers/v1/jobs/job-1/lease" {
			_ = json.NewEncoder(w).Encode(Job{ID: "job-1", Version: 2, Status: "running"})
			return
		}
		if r.URL.Path == "/api/training-workers/v1/jobs/job-1/progress" {
			_ = json.NewEncoder(w).Encode(Job{ID: "job-1", Version: 3, Status: "running"})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	client := testClient(server.URL)
	claim := testClaim()
	if err := client.Lease(context.Background(), claim); err != nil {
		t.Fatal(err)
	}
	if claim.jobSnapshot().Version != 2 {
		t.Fatalf("lease version = %d", claim.jobSnapshot().Version)
	}
	if err := client.Progress(context.Background(), claim, map[string]any{"status": "running"}); err != nil {
		t.Fatal(err)
	}
	if claim.jobSnapshot().Version != 3 {
		t.Fatalf("progress version = %d", claim.jobSnapshot().Version)
	}
}

func TestClientDownloadFileUsesRangeOffset(t *testing.T) {
	data := []byte("0123456789")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "bytes=4-" {
			t.Errorf("range = %q", got)
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[4:])
	}))
	defer server.Close()
	client := testClient(server.URL)
	claim := testClaim()
	destination := filepath.Join(t.TempDir(), "file")
	handle, err := os.OpenFile(destination, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Write([]byte("0123")); err != nil {
		t.Fatal(err)
	}
	if err := client.DownloadFile(context.Background(), claim, FileEntry{FileID: "file"}, handle, 4); err != nil {
		t.Fatal(err)
	}
	_ = handle.Close()
	got, _ := os.ReadFile(destination)
	if string(got) != string(data) {
		t.Fatalf("download = %q", got)
	}
}

func TestUploadArtifactsSeeksSkippedPart(t *testing.T) {
	partSize := int64(5 << 20)
	data := bytes.Repeat([]byte("a"), int(partSize))
	data = append(data, []byte("tail")...)
	var second []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/training-workers/v1/jobs/job-1/outputs/sessions":
			_ = json.NewEncoder(w).Encode(UploadSession{ID: "upload-1", PartSize: partSize, PartCount: 2, CompletedParts: []int32{1}})
		case "/api/training-workers/v1/jobs/job-1/outputs/parts":
			if r.URL.Query().Get("part_number") != "2" {
				t.Errorf("unexpected part number %q", r.URL.Query().Get("part_number"))
			}
			second, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		case "/api/training-workers/v1/jobs/job-1/outputs/complete":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "weights"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "weights", "best.onnx"), data, 0600); err != nil {
		t.Fatal(err)
	}
	client := testClient(server.URL)
	if err := uploadArtifacts(context.Background(), client, testClaim(), root); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(second, []byte("tail")) {
		t.Fatalf("second part starts with %q", second[:min(len(second), 20)])
	}
}

func TestCompleteReportsArtifactValidationFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = fmt.Fprint(w, `{"error_code":"artifact_validation_failed"}`)
	}))
	defer server.Close()
	err := testClient(server.URL).Complete(context.Background(), testClaim(), "succeeded", "", "")
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.StatusCode != http.StatusUnprocessableEntity || apiErr.Code != "artifact_validation_failed" {
		t.Fatalf("error = %#v", err)
	}
}
