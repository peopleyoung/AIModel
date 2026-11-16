package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
	"github.com/multica-ai/multica/server/pkg/nativeruntime"
)

func hasTool(definitions []llm.Tool, name string) bool {
	for _, definition := range definitions {
		if definition.Name == name {
			return true
		}
	}
	return false
}

func TestHostDefinitionsMatchTerminalPlatformSupport(t *testing.T) {
	host, err := New(t.TempDir(), Permissions{Shell: true}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	if got := hasTool(host.Definitions(), "terminal"); got != terminalSupported() {
		t.Fatalf("terminal advertised=%t, platform support=%t", got, terminalSupported())
	}
}

func TestRemoteEnvironmentTerminalFollowsRemotePlatform(t *testing.T) {
	for _, test := range []struct {
		platform string
		terminal bool
	}{
		{platform: "linux", terminal: true},
		{platform: "windows", terminal: false},
		{platform: "darwin", terminal: false},
		{platform: "", terminal: false},
	} {
		t.Run(test.platform, func(t *testing.T) {
			toolRequests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/environment" {
					_ = json.NewEncoder(w).Encode(map[string]any{"work_dir": "/work", "platform": test.platform, "write_files": true})
					return
				}
				if r.Method == http.MethodPost && r.URL.Path == "/v1/environment/tools" {
					toolRequests++
					_ = json.NewEncoder(w).Encode(map[string]string{"output": "{}"})
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()

			external := &External{
				services: map[string]nativeruntime.Service{
					"multica_jobs": {Name: "multica_jobs", BaseURL: server.URL, AllowWrite: true},
				},
				tokens: map[string]string{"multica_jobs": "test-token"},
			}
			env, err := NewRemoteEnvironment(context.Background(), external, Permissions{Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			defer env.Close()

			if got := hasTool(env.Definitions(), "terminal"); got != test.terminal {
				t.Fatalf("terminal advertised=%t, want %t", got, test.terminal)
			}
			_, err = env.Execute(context.Background(), llm.ToolCall{Name: "terminal", Arguments: json.RawMessage(`{"action":"list"}`)})
			if test.terminal {
				if err != nil {
					t.Fatalf("Linux terminal call rejected: %v", err)
				}
				if toolRequests != 1 {
					t.Fatalf("terminal tool requests=%d, want 1", toolRequests)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "Linux is required") {
					t.Fatalf("unsupported terminal call error=%v", err)
				}
				if test.platform != "" && !strings.Contains(err.Error(), test.platform) {
					t.Fatalf("error %q does not identify platform %q", err, test.platform)
				}
				if toolRequests != 0 {
					t.Fatalf("unsupported terminal reached remote service %d times", toolRequests)
				}
			}
		})
	}
}
