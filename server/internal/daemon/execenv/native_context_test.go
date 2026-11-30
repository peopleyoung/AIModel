package execenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeBriefRequiresNoCLIOrSidecarDiscovery(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("user rules"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := TaskContextForEnv{IssueID: "issue", AgentName: "native", WorkspaceContext: "workspace rules", AgentSkills: []SkillContextForEnv{{Name: "Review", Content: "review"}, {Name: "Hidden", Content: "---\ndisable-model-invocation: true\n---\nprivate"}}}
	brief, err := InjectRuntimeConfig(root, "native", ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"upstream file tools", "skill", "workspace rules", "`review`", "Do not delegate"} {
		if !strings.Contains(brief, required) {
			t.Errorf("missing %s", required)
		}
	}
	for _, forbidden := range []string{"multica issue", "Always Use CLI", "`hidden`", "discovered automatically"} {
		if strings.Contains(brief, forbidden) {
			t.Errorf("unexpected %s", forbidden)
		}
	}
	content, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil || string(content) != "user rules" {
		t.Fatal("native brief changed repository instructions")
	}
}

func TestNativeSkillsMaterializeAndCleanup(t *testing.T) {
	root, envRoot := t.TempDir(), t.TempDir()
	user := filepath.Join(root, ".multica", "skills", "user", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(user), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(user, []byte("user skill"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Annotation", Content: "annotation instructions", Files: []SkillFileContextForEnv{{Path: "scripts/check.py", Content: "check"}}}}}
	for range 2 {
		manifest := &sidecarManifest{}
		if err := writeContextFiles(root, "native", ctx, manifest); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{"SKILL.md": "annotation instructions", "scripts/check.py": "check"} {
			data, err := os.ReadFile(filepath.Join(root, ".multica", "skills", "annotation", path))
			if err != nil || !strings.Contains(string(data), want) {
				t.Fatalf("native skill %s missing: %v", path, err)
			}
		}
		if err := writeSidecarManifest(envRoot, manifest); err != nil {
			t.Fatal(err)
		}
		if err := CleanupSidecars(envRoot); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, ".multica", "skills", "annotation")); !os.IsNotExist(err) {
			t.Fatal("managed skill survived cleanup")
		}
		data, err := os.ReadFile(user)
		if err != nil || string(data) != "user skill" {
			t.Fatal("user skill changed")
		}
	}
}
