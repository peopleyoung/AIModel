package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHarnessUploadTimeoutClosesStalledRequestAndSettlesOnce(t *testing.T) {
	release := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A body larger than the TCP buffers cannot finish if the gateway
		// stops consuming it. No response/inference is started.
		<-release
	}))
	defer provider.Close()
	defer close(release)
	ledger := &recordedAdmission{}
	caps := fixtureCapabilities()
	caps.API, caps.ContextTokens = "responses", 1_000_000
	client := New(Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps, Admission: ledger, UploadTimeout: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	response, err := client.Forward(ctx, "responses", harnessImageRequest("responses", 9<<20, true))
	if response != nil {
		response.Body.Close()
	}
	if !errors.Is(err, ErrUploadTimeout) {
		t.Fatalf("upload not bounded independently of inference: error=%v", err)
	}
	if len(ledger.calls) != 1 || len(ledger.results) != 1 || ledger.results[0].Outcome != "failed" || ledger.results[0].Usage != nil {
		t.Fatalf("stalled upload accounting: calls=%d results=%+v", len(ledger.calls), ledger.results)
	}
	if ledger.results[0].Duration >= time.Second {
		t.Fatalf("upload waited for the caller deadline: %v", ledger.results[0].Duration)
	}
}

func TestHarnessUploadDeadlineEndsBeforeModelResponseOrStream(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		// Model reasoning and the response stream may both take longer than
		// the upload deadline once the complete body has been written.
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, "data: last\n\n")
	}))
	defer provider.Close()
	caps := fixtureCapabilities()
	caps.API = "responses"
	client := New(Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps, UploadTimeout: 50 * time.Millisecond})
	response, err := client.Forward(context.Background(), "responses", []byte(`{"model":"fixture","max_output_tokens":128,"input":"test","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || string(raw) != "data: first\n\ndata: last\n\n" {
		t.Fatalf("model response incorrectly constrained by upload timer: %q %v", raw, err)
	}
}

func TestModelUploadTimeoutConfiguration(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", time.Minute},
		{"  ", time.Minute},
		{"180s", 3 * time.Minute},
		{" 5m ", 5 * time.Minute},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseUploadTimeout(tc.raw)
			if err != nil || got != tc.want {
				t.Fatalf("upload timeout = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	for _, raw := range []string{"0", "-1s", "6m", "180", "invalid"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseUploadTimeout(raw); err == nil {
				t.Fatal("invalid upload timeout accepted")
			}
		})
	}
	for _, timeout := range []time.Duration{-time.Second, 6 * time.Minute} {
		if err := (Config{UploadTimeout: timeout}).Validate(); err == nil {
			t.Fatalf("invalid client timeout accepted: %v", timeout)
		}
	}
}

func TestHarnessUploadPreservesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &uploadBoundClient{upstream: http.DefaultClient, timeout: time.Minute}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:1", http.NoBody)
	_, err := client.Do(req)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUploadTimeout) {
		t.Fatalf("caller cancellation relabeled as upload failure: %v", err)
	}
}

func TestHarnessUploadOverrideAllowsSlowTransmission(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep a body larger than the socket buffers pending before consuming it.
		time.Sleep(100 * time.Millisecond)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		fmt.Fprint(w, "uploaded")
	}))
	defer provider.Close()
	caps := fixtureCapabilities()
	caps.API, caps.ContextTokens = "responses", 1_000_000
	client := New(Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: caps, UploadTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := client.Forward(ctx, "responses", harnessImageRequest("responses", 9<<20, true))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || string(raw) != "uploaded" {
		t.Fatalf("slow upload failed: body=%q error=%v", raw, err)
	}
}
