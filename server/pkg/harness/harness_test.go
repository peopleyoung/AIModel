package harness

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConfigRejectsRetiredPermissions(t *testing.T) {
	for _, raw := range []string{`{"services":[]}`, `{"environment":{"kind":"remote"}}`, `{"shell":"true"}`, `{} {}`, `[]`} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	c, err := Parse([]byte(`{"write_files":true,"shell":false}`))
	if err != nil || !c.WriteFiles {
		t.Fatal(c, err)
	}
	if c.Check(Limits{}) == nil {
		t.Fatal("ignored owner limit")
	}
}

func TestMCPRejectsManagedEnvironmentOverrides(t *testing.T) {
	for _, name := range []string{"DSH_MULTICA_MODEL_TOKEN", "dsh_home", "NODE_OPTIONS"} {
		p := Profile{Home: t.TempDir(), LaunchHome: t.TempDir(), WorkDir: t.TempDir(), Gateway: "http://localhost/v1", Model: "test", Permissions: Config{Shell: true}}
		p.MCP, _ = json.Marshal(map[string]any{"mcpServers": map[string]any{"custom": map[string]any{"command": "fake-command", "env": map[string]string{name: "override"}}}})
		if _, err := p.Patch(Distribution{Lifecycle: "/managed/lifecycle.mjs"}); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestConnectionProfileRestrictsToolsAndRetries(t *testing.T) {
	for _, allowed := range [][]string{nil, {"mcp__probe__connection_probe"}} {
		p := Profile{Home: t.TempDir(), WorkDir: t.TempDir(), Gateway: "http://127.0.0.1/v1", Model: "fixture", ContextTokens: 32768, MaxOutputTokens: 1024, ConnectionTest: true, AllowedTools: allowed}
		patch, err := p.Patch(Distribution{Lifecycle: "/managed/lifecycle.mjs"})
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			ID       string                     `json:"id"`
			Disabled bool                       `json:"disabled"`
			Config   map[string]json.RawMessage `json:"config"`
			Insert   []struct {
				ID     string `json:"id"`
				Config struct {
					AllowedTools []string `json:"allowedTools"`
				} `json:"config"`
			} `json:"insert"`
		}
		if err := json.Unmarshal(patch, &rows); err != nil {
			t.Fatal(err)
		}
		disabled := map[string]bool{}
		foundAllowlist := false
		for _, row := range rows {
			if row.Disabled {
				disabled[row.ID] = true
			}
			for _, item := range row.Insert {
				if item.ID == "multica-lifecycle" {
					foundAllowlist = item.Config.AllowedTools != nil && len(item.Config.AllowedTools) == len(allowed)
				}
			}
		}
		if !foundAllowlist {
			t.Fatal("missing explicit allowlist, including empty list for text-only check")
		}
		for _, id := range []string{"llm-retry", "tool-fs", "tool-fs-search", "skill-filesystem", "tool-skill", "tool-bash", "tool-pwsh", "tool-jobs"} {
			if !disabled[id] {
				t.Errorf("probe enabled %s", id)
			}
		}
		p.Permissions.Shell = true
		if _, err := p.Patch(Distribution{}); err == nil {
			t.Fatal("probe accepted shell access")
		}
	}
}

func manifest() []byte {
	platform, arch := runtime.GOOS, runtime.GOARCH
	if platform == "windows" {
		platform = "win32"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	raw, _ := json.Marshal(map[string]any{"harness_version": Version, "node_version": "24.9.0", "protocol": 1, "platform": platform, "arch": arch})
	return raw
}
func TestExtractDistribution(t *testing.T) {
	node := "node"
	if runtime.GOOS == "windows" {
		node += ".exe"
	}
	files := map[string][]byte{"harness-runtime/manifest.json": manifest(), "harness-runtime/node/bin/" + node: []byte("node"), "harness-runtime/node_modules/@deepseek-ai/dsh/lib/bin.js": []byte("entry"), "harness-runtime/plugins/lifecycle.mjs": []byte("plugin"), "multica": []byte("excluded")}
	for _, zipped := range []bool{false, true} {
		t.Run(map[bool]string{true: "zip", false: "tar"}[zipped], func(t *testing.T) {
			var buf bytes.Buffer
			if zipped {
				w := zip.NewWriter(&buf)
				for name, data := range files {
					h := &zip.FileHeader{Name: name}
					h.SetMode(0755)
					f, err := w.CreateHeader(h)
					if err != nil {
						t.Fatal(err)
					}
					f.Write(data)
				}
				w.Close()
			} else {
				gz := gzip.NewWriter(&buf)
				w := tar.NewWriter(gz)
				for name, data := range files {
					w.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))})
					w.Write(data)
				}
				w.Close()
				gz.Close()
			}
			root := t.TempDir()
			d, err := ExtractDistribution(buf.Bytes(), zipped, root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(d.Node); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(root, "multica")); !os.IsNotExist(err) {
				t.Fatal("extracted unrelated file")
			}
		})
	}
}
func TestExtractRejectsTraversalAndLinks(t *testing.T) {
	for _, h := range []*tar.Header{{Name: "harness-runtime/../../escape", Mode: 0600}, {Name: "harness-runtime/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, {Name: "harness-runtime/link", Typeflag: tar.TypeLink, Linkname: "multica"}} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		w := tar.NewWriter(gz)
		w.WriteHeader(h)
		w.Close()
		gz.Close()
		if _, err := ExtractDistribution(buf.Bytes(), false, t.TempDir()); err == nil {
			t.Fatal("accepted unsafe archive")
		}
	}
}

func TestProfileConfinesConfiguration(t *testing.T) {
	p := Profile{Home: t.TempDir(), LaunchHome: t.TempDir(), WorkDir: t.TempDir(), Gateway: "http://localhost/v1", Model: "test", ContextTokens: 8192, MaxOutputTokens: 1024, Preannotation: true, AllowedTools: []string{"mcp__multica__submit"}}
	patch, err := p.Patch(Distribution{Lifecycle: "/managed/lifecycle.mjs"})
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if json.Unmarshal(patch, &rows) != nil {
		t.Fatal("invalid patch")
	}
	disabled := map[string]bool{}
	config := map[string]map[string]any{}
	for _, r := range rows {
		if id, ok := r["id"].(string); ok {
			disabled[id], _ = r["disabled"].(bool)
			if c, ok := r["config"].(map[string]any); ok {
				config[id] = c
			}
		}
	}
	for _, id := range []string{"subagent", "schedule", "permission", "tool-bash", "tool-fs", "tool-fs-search", "tool-skill"} {
		if !disabled[id] {
			t.Errorf("preannotation enables %s", id)
		}
	}
	if config["sandbox-policy"]["mode"] != "read-only" || config["approval"]["policy"] != "never" {
		t.Fatal("unexpected permission profile")
	}
	if config["session-persistence-jsonl"]["root"] != filepath.Join(p.Home, "sessions") {
		t.Fatal("wrong persistence root")
	}
	p.MCP = json.RawMessage(`{"mcpServers":{"local":{"command":"test-created-executable"}}}`)
	if _, err = p.Patch(Distribution{}); err == nil {
		t.Fatal("stdio MCP bypassed shell limit")
	}
}

func TestProfileBusinessEnvironmentBoundary(t *testing.T) {
	p := Profile{Home: t.TempDir(), WorkDir: t.TempDir(), Gateway: "http://localhost/v1", Model: "test", Permissions: Config{Shell: true}, ShellEnvNames: []string{"CVAT_TOKEN", "CVAT_URL"}}
	patch, err := p.Patch(Distribution{Lifecycle: "/managed/lifecycle.mjs"})
	var compact bytes.Buffer
	if err == nil {
		err = json.Compact(&compact, patch)
	}
	if err != nil || !strings.Contains(compact.String(), `"shellEnvNames":["CVAT_TOKEN","CVAT_URL"]`) {
		t.Fatalf("business environment declaration missing: %v", err)
	}
	for _, name := range []string{"DSH_MULTICA_MODEL_TOKEN", "dsh_home", "MULTICA_TOKEN", "NODE_OPTIONS", "bad-name"} {
		p.ShellEnvNames = []string{name}
		if _, err := p.Patch(Distribution{}); err == nil {
			t.Errorf("accepted reserved or invalid name %s", name)
		}
	}
	p.ShellEnvNames = []string{"CVAT_TOKEN"}
	for _, restricted := range []bool{false, true} {
		p.Preannotation, p.Permissions.Shell = restricted, restricted
		p.AllowedTools = []string{"mcp__multica__submit"}
		patch, err = p.Patch(Distribution{Lifecycle: "/managed/lifecycle.mjs"})
		if err != nil || strings.Contains(string(patch), "CVAT_TOKEN") {
			t.Fatalf("business environment exposed without ordinary shell: %v", err)
		}
	}
}
