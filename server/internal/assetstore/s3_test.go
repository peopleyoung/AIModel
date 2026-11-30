package assetstore_test

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/assetstore"
)

type s3Fixture struct {
	mu              sync.Mutex
	payload         string
	object          *string
	completed       int
	lostCompletion  bool
	corruptReadback bool
	ignoreRange     bool
}

// Exercise the actual pinned AWS SDK against HTTP, including its signing,
// multipart XML and non-seekable streaming behavior; no storage mock hides
// protocol mistakes or accidentally public headers.
func s3Store(t *testing.T, fixture *s3Fixture) *assetstore.Store {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if r.URL.Path != "/private-assets/version/object" {
			t.Errorf("unexpected bucket/key: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-Amz-Acl") != "" {
			t.Error("missing request authentication or unexpected canned ACL")
		}
		q := r.URL.Query()
		switch {
		case r.Method == "POST" && q.Has("uploads"):
			if got := r.Header.Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("cache policy = %q", got)
			}
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("object must have a conservative stored content type")
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<InitiateMultipartUploadResult><Bucket>private-assets</Bucket><Key>version/object</Key><UploadId>opaque/+=upload</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == "PUT":
			if q.Get("uploadId") != "opaque/+=upload" || q.Get("partNumber") != "1" {
				t.Error("lost opaque upload ID or part number")
			}
			if r.ContentLength < 0 || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Encoding") != "" {
				t.Error("stream must use known length without optional aws-chunked framing")
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			fixture.payload = string(body)
			if r.ContentLength != int64(len(body)) {
				t.Error("part content length mismatch")
			}
			w.Header().Set("ETag", `"opaque-etag"`)
		case r.Method == "POST" && q.Has("uploadId"):
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("completion can overwrite a sealed key")
			}
			var manifest struct {
				Parts []struct {
					Number int32  `xml:"PartNumber"`
					ETag   string `xml:"ETag"`
				} `xml:"Part"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&manifest); err != nil || len(manifest.Parts) != 1 || manifest.Parts[0].Number != 1 || manifest.Parts[0].ETag != `"opaque-etag"` {
				t.Errorf("invalid completion manifest: %+v %v", manifest, err)
			}
			fixture.completed++
			object := fixture.payload
			fixture.object = &object
			if fixture.lostCompletion {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `<Error><Code>SlowDown</Code><Message>response lost after commit</Message></Error>`)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"sealed"</ETag></CompleteMultipartUploadResult>`)
		case r.Method == "GET":
			if fixture.object == nil {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
				return
			}
			object := *fixture.object
			if fixture.corruptReadback {
				object = "corrupted bytes"
			}
			if header := r.Header.Get("Range"); header != "" && !fixture.ignoreRange {
				var first, last int
				if _, err := fmt.Sscanf(header, "bytes=%d-%d", &first, &last); err != nil || first < 0 || last < first || last >= len(object) {
					t.Errorf("invalid range: %q", header)
					w.WriteHeader(416)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, len(object)))
				w.Header().Set("Content-Length", strconv.Itoa(last-first+1))
				w.WriteHeader(206)
				_, _ = io.WriteString(w, object[first:last+1])
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(object)))
			_, _ = io.WriteString(w, object)
		case r.Method == "DELETE" && q.Has("uploadId"):
			// An already consumed multipart ID must not trigger object deletion.
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchUpload</Code></Error>`)
		case r.Method == "DELETE":
			fixture.object = nil
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected S3 request: %s", r.Method)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(server.Close)
	s, err := assetstore.NewS3(context.Background(), assetstore.S3Config{
		Bucket: "private-assets", Region: "us-east-1", Endpoint: server.URL,
		UsePathStyle: true, AccessKeyID: "TEST_ACCESS", SecretAccessKey: "TEST_SECRET", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestS3MultipartStreamingReadbackAndRecovery(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost_completion_%v", lost), func(t *testing.T) {
			fixture := &s3Fixture{lostCompletion: lost}
			s := s3Store(t, fixture)
			ctx := context.Background()
			u := start(t, s, "version/object")
			p := part(t, s, u, 1, "model-weights")
			receipt, err := s.Seal(ctx, u, []assetstore.Part{p}, spec("model-weights"))
			if err != nil || receipt.ObjectSpec != spec("model-weights") {
				t.Fatalf("receipt=%+v error=%v", receipt, err)
			}
			if read(t, s, u.Key, &assetstore.ByteRange{Offset: 6, Length: 7}) != "weights" {
				t.Fatal("incorrect range")
			}
			if err := s.Abort(ctx, u); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Seal(ctx, u, []assetstore.Part{p}, spec("model-weights")); err != nil {
				t.Fatal(err)
			}
			fixture.mu.Lock()
			completed := fixture.completed
			fixture.mu.Unlock()
			if completed != 1 {
				t.Fatalf("completion replayed %d times", completed)
			}
			if err := s.Delete(ctx, u.Key); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Open(ctx, u.Key, nil); !errors.Is(err, assetstore.ErrNotFound) {
				t.Fatal("missing S3 object was not mapped:", err)
			}
		})
	}
}

func TestS3RejectsCorruptReadbackAndIgnoredRange(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrupt_%v", corrupt), func(t *testing.T) {
			fixture := &s3Fixture{corruptReadback: corrupt, ignoreRange: !corrupt}
			s := s3Store(t, fixture)
			u := start(t, s, "version/object")
			p := part(t, s, u, 1, "weights")
			_, err := s.Seal(context.Background(), u, []assetstore.Part{p}, spec("weights"))
			if corrupt {
				if !errors.Is(err, assetstore.ErrIntegrity) {
					t.Fatalf("corrupt read-back produced a receipt: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if body, err := s.Open(context.Background(), u.Key, &assetstore.ByteRange{Offset: 1, Length: 2}); !errors.Is(err, assetstore.ErrIntegrity) {
				if body != nil {
					_ = body.Close()
				}
				t.Fatalf("provider ignored Range without an error: %v", err)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestS3ConfigurationDoesNotInheritAttachmentEndpoint(t *testing.T) {
	t.Setenv("AWS_ENDPOINT_URL", "https://attachment-endpoint.example.test")
	t.Setenv("AWS_ENDPOINT_URL_S3", "https://attachment-s3.example.test")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Hostname(), ".amazonaws.com") || strings.Contains(r.URL.Hostname(), "attachment") {
			t.Errorf("inherited attachment endpoint: %s", r.URL.Hostname())
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/xml"}}, Body: io.NopCloser(strings.NewReader(`<InitiateMultipartUploadResult><UploadId>upload-id</UploadId></InitiateMultipartUploadResult>`))}, nil
	})}
	s, err := assetstore.NewS3(context.Background(), assetstore.S3Config{
		Bucket: "private-assets", Region: "us-east-1", AccessKeyID: "TEST_ACCESS", SecretAccessKey: "TEST_SECRET", HTTPClient: client,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Start(context.Background(), "version/object"); err != nil {
		t.Fatal(err)
	}
}

func TestS3RejectsMisconfiguredEndpointsAndCredentials(t *testing.T) {
	base := assetstore.S3Config{Bucket: "assets", Region: "us-east-1"}
	for _, endpoint := range []string{"http://s3.example.test", "https://user:password@s3.example.test", "https://s3.example.test?token=x", "https://s3.example.test/#fragment", "file:///tmp/assets", "not-a-url"} {
		cfg := base
		cfg.Endpoint = endpoint
		if _, err := assetstore.NewS3(context.Background(), cfg); !errors.Is(err, assetstore.ErrInvalid) {
			t.Errorf("accepted unsafe endpoint: %q %v", endpoint, err)
		}
	}
	base.AccessKeyID = "without-secret"
	if _, err := assetstore.NewS3(context.Background(), base); !errors.Is(err, assetstore.ErrInvalid) {
		t.Fatal("accepted partial credentials:", err)
	}
}

func TestS3RecoverAndAbortUseExactKeyAcrossPages(t *testing.T) {
	type upload struct {
		Key string `xml:"Key"`
		ID  string `xml:"UploadId"`
	}
	var mu sync.Mutex
	pending := map[string]string{"first": "version/object", "second": "version/object", "other": "version/object-extra"}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == "GET" && q.Has("uploads"):
			if q.Get("prefix") != "version/object" {
				t.Error("recovery did not scope its listing")
			}
			var entries []upload
			for id, key := range pending {
				if q.Get("key-marker") == "" || key+"|"+id > q.Get("key-marker")+"|"+q.Get("upload-id-marker") {
					entries = append(entries, upload{Key: key, ID: id})
				}
			}
			slices.SortFunc(entries, func(a, b upload) int { return strings.Compare(a.Key+"|"+a.ID, b.Key+"|"+b.ID) })
			page := struct {
				XMLName   xml.Name `xml:"ListMultipartUploadsResult"`
				Truncated bool     `xml:"IsTruncated"`
				NextKey   string   `xml:"NextKeyMarker,omitempty"`
				NextID    string   `xml:"NextUploadIdMarker,omitempty"`
				Uploads   []upload `xml:"Upload"`
			}{Uploads: entries}
			if len(entries) > 1 {
				page.Truncated = true
				page.Uploads = entries[:1]
				page.NextKey = entries[0].Key
				page.NextID = entries[0].ID
			}
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(page)
		case r.Method == "DELETE" && q.Has("uploadId"):
			if r.URL.Path != "/private-assets/version/object" || pending[q.Get("uploadId")] != "version/object" {
				t.Errorf("aborted another key: %s", r.URL.Path)
			}
			delete(pending, q.Get("uploadId"))
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.Path == "/private-assets/version/object":
			_, _ = io.WriteString(w, "sealed")
		default:
			t.Errorf("unexpected storage request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	store, err := assetstore.NewS3(context.Background(), assetstore.S3Config{Bucket: "private-assets", Region: "test-1", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "test-key", SecretAccessKey: "test-secret", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	recovered, err := store.ResumeOrStart(context.Background(), "version/object")
	if err != nil || recovered.ID != "first" {
		t.Fatalf("recovery %+v %v", recovered, err)
	}
	if err = store.AbortStaging(context.Background(), "version/object"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	remaining := len(pending)
	other := pending["other"]
	mu.Unlock()
	if remaining != 1 || other != "version/object-extra" {
		t.Fatal("prefix neighbor was removed")
	}
	if read(t, store, "version/object", nil) != "sealed" {
		t.Fatal("staging abort touched sealed bytes")
	}
}
func TestS3RecoveryRejectsTruncatedListingWithoutProgress(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || !r.URL.Query().Has("uploads") {
			t.Error("recovery mutated storage after an invalid listing")
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<ListMultipartUploadsResult><IsTruncated>true</IsTruncated></ListMultipartUploadsResult>`)
	}))
	defer server.Close()
	store, err := assetstore.NewS3(context.Background(), assetstore.S3Config{Bucket: "private-assets", Region: "test-1", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "test-key", SecretAccessKey: "test-secret", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.ResumeOrStart(context.Background(), "version/object"); !errors.Is(err, assetstore.ErrIntegrity) {
		t.Fatalf("invalid pagination accepted: %v", err)
	}
}
