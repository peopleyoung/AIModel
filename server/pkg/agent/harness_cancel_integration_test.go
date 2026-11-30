package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestHarnessDistributionCancel(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	started, disconnected := make(chan struct{}, 1), make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			disconnected <- struct{}{}
		case <-time.After(30 * time.Second):
			t.Error("model transport survived cancellation")
		}
	}))
	defer model.Close()
	home := t.TempDir()
	options := HarnessOptions{Diagnostics: os.Stderr, Distribution: d, Profile: harness.Profile{Home: home, Gateway: model.URL, Model: "fake-model", ContextTokens: 32768, MaxOutputTokens: 1024}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := NewHarness(options).Execute(ctx, "Wait for an answer.", ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("model request did not start")
	}
	cancel()
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "cancelled" || session.TerminalObserved() {
		t.Fatalf("cancelled run reported a committed outcome: %+v", result)
	}
	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("model connection still active")
	}
	launches, err := filepath.Glob(filepath.Join(home, "run-*"))
	if err != nil || len(launches) != 0 {
		t.Fatalf("private launch config not reclaimed: %v, %v", launches, err)
	}
}
