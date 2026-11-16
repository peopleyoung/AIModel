package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestNativeModeNeverProbesExternalCLIs(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_NATIVE_RUNTIME", "")
	t.Setenv("MULTICA_NATIVE_ALLOW_WRITE", "")
	t.Setenv("MULTICA_NATIVE_ALLOW_SHELL", "")
	// No fake binary is staged: even executable lookup must be bypassed.
	cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.NativeRuntime || len(cfg.Agents) != 1 || cfg.NativeAllowWrite || cfg.NativeAllowShell {
		t.Fatalf("unexpected native config: %+v", cfg.Agents)
	}
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runtimes := d.nativeRuntimes()
	if len(runtimes) != 1 || runtimes[0]["type"] != "native" {
		t.Fatalf("unexpected runtimes: %+v", runtimes)
	}
}

func TestNativeBackendRejectsUnknownCapabilityProtocol(t *testing.T) {
	_, _, err := NewNativeBackend(context.Background(), NewClient("http://127.0.0.1"), Task{CapabilityProtocolVersion: "99"}, NativeBackendOptions{})
	if err == nil || !strings.Contains(err.Error(), `unsupported native capability protocol "99"`) {
		t.Fatalf("capability protocol error=%v", err)
	}
}

func TestNativeBackendRejectsImageRequirementBeforeInference(t *testing.T) {
	inferenceCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/daemon/native/config") {
			_ = json.NewEncoder(w).Encode(llm.Deployment{Configured: true, Model: "text-only", Capabilities: llm.Capabilities{
				StreamingToolCalls: true, ContextTokens: 8192, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 32,
			}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/native/inference") {
			inferenceCalls++
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, _, err := NewNativeBackend(context.Background(), NewClient(server.URL), Task{
		ID: "run", NativeInputTaskID: "run", RemoteMCPDaemonToken: "mdt-test", ChatSessionID: "chat",
		ChatMessageAttachments: []ChatAttachmentMeta{{ID: "image", ContentType: "image/png"}},
	}, NativeBackendOptions{WorkDir: t.TempDir(), Permissions: tools.Permissions{}})
	if err == nil || !strings.Contains(err.Error(), "model.image_input") || !strings.Contains(err.Error(), "does not accept image input") {
		t.Fatalf("backend error=%v, want explicit image capability blocker", err)
	}
	if inferenceCalls != 0 {
		t.Fatalf("inference called %d times despite failed capability preflight", inferenceCalls)
	}
}

func TestNativeToolsDoNotInheritServerCredentials(t *testing.T) {
	env := nativeToolEnv([]string{"MULTICA_TOKEN=owner", "MULTICA_LLM_API_KEY=deployment-secret", "OPENAI_API_KEY=ambient-secret", "PATH=/usr/bin"}, map[string]string{"MULTICA_TOKEN": "task-credential", "MULTICA_WORKSPACE_ID": "workspace", "MULTICA_LLM_API_KEY": "forbidden"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "secret") || strings.Contains(joined, "forbidden") || strings.Contains(joined, "owner") || !strings.Contains(joined, "MULTICA_TOKEN=task-credential") {
		t.Fatal("native tool environment leaked unrelated credentials")
	}
}
