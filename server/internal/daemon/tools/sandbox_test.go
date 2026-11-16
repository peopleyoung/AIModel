package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSandboxRefusesMissingEnforcementAndConflictingWrites(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if host, err := NewWithSandbox(t.TempDir(), Permissions{Shell: true}, nil, "", SandboxPolicy{Mode: "workspace_write"}); err == nil {
		host.Close()
		t.Fatal("local native host silently fell back to unconfined execution")
	}
	limits := ServiceLimits{MaxActive: 1, MaxRecords: 4, LogBytes: 1 << 20, Sandbox: SandboxPolicy{Mode: "workspace_write"}}
	if host, err := NewServiceHost(t.TempDir(), nil, t.TempDir(), limits); err == nil {
		host.Close()
		t.Fatal("silently fell back to unconfined execution")
	}
	limits.Sandbox.Mode = "read_only"
	limits.WriteFiles = true
	if host, err := NewServiceHost(t.TempDir(), nil, t.TempDir(), limits); err == nil {
		host.Close()
		t.Fatal("read-only sandbox granted file writes")
	}
}

func TestSandboxInfoAndToolDescriptionReflectHostPolicy(t *testing.T) {
	host, err := New(t.TempDir(), Permissions{Shell: true}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	host.jobs.policy = SandboxPolicy{Mode: "workspace_write", Network: true}
	mode, network := host.SandboxInfo()
	if mode != "workspace_write" || !network {
		t.Fatalf("sandbox info=(%q, %t)", mode, network)
	}
	for _, definition := range host.Definitions() {
		if definition.Name == "shell" {
			if !strings.Contains(definition.Description, "workspace_write Linux sandbox") || !strings.Contains(definition.Description, "network access is enabled") {
				t.Fatalf("shell description does not reflect policy: %s", definition.Description)
			}
			return
		}
	}
	t.Fatal("shell tool not advertised")
}

func TestSandboxFunctionalConfinement(t *testing.T) {
	dir := t.TempDir()
	h, err := New(dir, Permissions{}, os.Environ(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	policy := SandboxPolicy{Mode: "read_only"}
	if err := h.configureSandbox(context.Background(), policy); err != nil {
		t.Skipf("kernel/runner cannot enforce confinement (correctly refused): %v", err)
	}
	cmd, err := policy.command(dir, []string{"SECRET=must-not-inherit"}, "test ! -e /home && test -z \"$SECRET\" && ! touch forbidden", false)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sandbox read-only, visibility or environment policy failed: %s %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("sandbox write escaped")
	}
	cmd, err = SandboxPolicy{Mode: "workspace_write"}.command(dir, nil, "printf allowed > allowed && test ! -e /home", false)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("workspace sandbox failed: %s %v", strings.TrimSpace(string(out)), err)
	}
}
