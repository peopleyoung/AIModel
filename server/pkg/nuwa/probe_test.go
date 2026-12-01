package nuwa

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProbeReportsMissingComponentAndRejectsAgentSelectedInputs(t *testing.T) {
	p := NewSession("", "00000000-0000-4000-8000-000000000001", "task-one")
	defer p.Close()
	for _, test := range []struct{ input, want string }{
		{`{"action":"report"}`, "managed_component_not_configured"},
		{`{"action":"start","synthetic":true,"workspace_id":"other"}`, "invalid_probe_request"},
		{`{"action":"start","synthetic":true,"path":"/etc/passwd"}`, "invalid_probe_request"},
		{`{"action":"start","command":"env"}`, "invalid_probe_request"},
		{`{"action":"start"} {}`, "invalid_probe_request"},
	} {
		raw := p.Call(context.Background(), json.RawMessage(test.input))
		if !strings.Contains(string(raw), test.want) || !strings.Contains(string(raw), `"production_enabled":false`) {
			t.Fatalf("request %s: %s", test.input, raw)
		}
	}
}

func fakeDistribution(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("host-local POSIX probe")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".venv", "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".venv", "bin", "python"), []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, name := range []string{"worker.py", "probe.py", "extraction_worker.py", "schema.py", "fixture.txt", "source.lock.json", "requirements.lock"} {
		data := []byte("test-created fake peer\n")
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		files[name] = hex.EncodeToString(hash[:])
	}
	manifest, _ := json.Marshal(map[string]any{"protocol": 1, "nuwa_version": "0.9.8.4", "python_version": "3.12.13", "source_sha256": "906576f1d803958c5242b4a36a2a10c0ad9e7cd73b839b638ec5e53b5f66e019", "dependencies_sha256": files["requirements.lock"], "files": files})
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestProbeProcessBindsIdentityAndScrubsCredentials(t *testing.T) {
	t.Setenv("MULTICA_TOKEN", "business-canary")
	t.Setenv("DSH_MULTICA_MODEL_TOKEN", "model-canary")
	t.Setenv("PYTHONPATH", "/untrusted-python")
	root := fakeDistribution(t, `
[ -z "$MULTICA_TOKEN$DSH_MULTICA_MODEL_TOKEN$PYTHONPATH" ] || exit 11
[ "$1" = "-I" ] && [ "$2" = "-B" ] && [ "$4" = "$HOME" ] || exit 12
IFS= read -r payload
printf '{"status":"available","production_enabled":false,"received":%s,"private_work":"%s"}' "$payload" "$HOME"
`)
	p := NewSession(root, "00000000-0000-4000-8000-000000000001", "task-one")
	defer p.Close()
	var result struct {
		Status   string
		Received map[string]any
		Work     string `json:"private_work"`
	}
	raw := p.Call(context.Background(), json.RawMessage(`{"action":"report"}`))
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "available" || result.Received["workspace_id"] != "00000000-0000-4000-8000-000000000001" || result.Received["task_id"] != "task-one" {
		t.Fatalf("invalid host envelope %s", raw)
	}
	info, err := os.Stat(result.Work)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("working directory is not private")
	}
	p.Close()
	if _, err := os.Stat(result.Work); !os.IsNotExist(err) {
		t.Fatal("private workspace retained after task cleanup")
	}
	if !strings.Contains(string(p.Call(context.Background(), json.RawMessage(`{"action":"report"}`))), "probe_session_closed") {
		t.Fatal("closed session relaunched")
	}
}

func TestProbeRejectsModifiedDistributionAndUnboundedPeer(t *testing.T) {
	for _, test := range []struct {
		name, script, want string
		tamper             bool
	}{
		{"tampered", "exit 0", "managed_component_incompatible", true},
		{"oversized", "/usr/bin/head -c 2097153 /dev/zero", "managed_probe_process_failed", false},
		{"invalid-json", "printf 'secret-peer-error'", "invalid_probe_response", false},
		{"stderr", "printf 'secret-peer-error' >&2; exit 1", "managed_probe_process_failed", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := fakeDistribution(t, test.script)
			if test.tamper {
				if err := os.WriteFile(filepath.Join(root, "probe.py"), []byte("modified"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			p := NewSession(root, "00000000-0000-4000-8000-000000000001", "task-one")
			defer p.Close()
			raw := string(p.Call(context.Background(), json.RawMessage(`{"action":"report"}`)))
			if !strings.Contains(raw, test.want) || strings.Contains(raw, "secret-peer-error") {
				t.Fatalf("unsafe process result: %s", raw)
			}
		})
	}
}

func TestProbeCancellationStopsTheProcess(t *testing.T) {
	root := fakeDistribution(t, "while :; do :; done")
	p := NewSession(root, "00000000-0000-4000-8000-000000000001", "task-one")
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	raw := p.Call(ctx, json.RawMessage(`{"action":"report"}`))
	if !strings.Contains(string(raw), "managed_probe_process_failed") || time.Since(started) > 3*time.Second {
		t.Fatalf("process did not stop: %s", raw)
	}
}
