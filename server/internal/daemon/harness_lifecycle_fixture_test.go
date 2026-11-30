package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
)

// Environment tests use a test-created stdio peer, never an installed AI CLI.
func newHarnessLifecycleFixture(t *testing.T, commands ...string) (http.HandlerFunc, string) {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"node/bin", "node_modules/@deepseek-ai/dsh/lib", "plugins"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	manifest, _ := json.Marshal(map[string]any{"harness_version": harness.Version, "node_version": "24.9.0", "protocol": 1, "platform": runtime.GOOS, "arch": map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]})
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node_modules/@deepseek-ai/dsh/lib/bin.js", "plugins/lifecycle.mjs"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if commands == nil {
		commands = []string{}
	}
	encoded, _ := json.Marshal(commands)
	script := `#!/usr/bin/env python3
import sys,json,subprocess
commands=` + string(encoded) + `
session=""
def send(value):
 print(json.dumps(dict(jsonrpc="2.0",**value)),flush=True)
for line in sys.stdin:
 req=json.loads(line);method=req["method"]
 if method=="initialize":
  send(dict(id=req["id"],result=dict(serverInfo=dict(name="deepseek-harness-sdk-runtime",version="test"))))
 elif method=="session/prompt":
  session=req["params"]["sessionId"]
  send(dict(id=req["id"],result=dict(messageId="fixture-message")))
  for command in commands: subprocess.run(command,shell=True,check=True)
  send(dict(method="session.event",params=dict(sessionId=session,event=dict(type="assistant/message",seq=2,data=dict(message=dict(content=[dict(type="text",text="done")]))))))
  send(dict(method="session.event",params=dict(sessionId=session,event=dict(type="turn/end",seq=3,data=dict(reason=dict(kind="completed"))))))
  send(dict(method="multica.session-flushed",params=dict(sessionId=session,seq=3,committed=True)))
 elif method=="shutdown":
  send(dict(id=req["id"],result={}));break
 else: send(dict(id=req["id"],result={}))
`
	if err := os.WriteFile(filepath.Join(root, "node/bin/node"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/native/config" {
			_ = json.NewEncoder(w).Encode(llm.Deployment{Configured: true, Model: "fixture", Capabilities: llm.Capabilities{StreamingToolCalls: true, ContextTokens: 65536, MaxOutputTokens: 1024, MaxToolArgumentBytes: 65536, MaxTools: 64}})
			return
		}
		_, _ = w.Write([]byte("{}"))
	}, root
}
