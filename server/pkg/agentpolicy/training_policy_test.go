package agentpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"testing"
)

var trainingTools = []string{"training_list_datasets", "training_get_dataset", "training_list_workers", "training_get_capabilities", "training_preview_recipe", "training_list_jobs", "training_get_job", "training_get_logs", "training_get_metrics", "training_propose_job", "training_propose_cancel", "training_derive_yolo_dataset"}

func TestModelTrainingBuiltinPolicyAllowsOnlyRestrictedDatasetDerivation(t *testing.T) {
	if !IsReservedBuiltinID(PolicyModelTrainingV1) {
		t.Fatal("training builtin ID is not reserved")
	}
	p, err := ValidateConfig(Config{PolicyID: PolicyModelTrainingV1, Mode: ModeStrictAllowlist})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Builtin || p.Sandbox.ExternalMCP || slices.Contains(p.AllowedTools, "asset_list") {
		t.Fatalf("unsafe training builtin: %+v", p)
	}
	assetSearchGranted := false
	for _, server := range p.AllowedCustomTools {
		for _, tool := range server.Tools {
			if server.Server == "assets" && tool.Name == "asset_search" {
				assetSearchGranted = true
			}
		}
	}
	if !assetSearchGranted {
		t.Fatal("asset_search must be available")
	}
	if got := p.StateGuards.RequireHumanConfirmations; !slices.Contains(got, "training_propose_job") || !slices.Contains(got, "training_propose_cancel") {
		t.Fatalf("missing proposal confirmations: %v", got)
	}
	if strings.Contains(p.RawSource, "allowed_routes:") {
		t.Fatal("builtin YAML must not author allowed_routes")
	}
	if !p.StateGuards.ForbidAssetDirectWrite || !p.StateGuards.ForbidReviewActions {
		t.Fatal("asset write and review guards must remain enabled")
	}
	s := Snapshot{Policy: p}
	if _, ok := s.CustomToolMaxCalls("training", "training_derive_yolo_dataset"); !ok {
		t.Fatal("the training server must grant restricted YOLO derivation")
	}
	for _, grant := range p.AllowedCustomTools {
		if grant.Server != "training" {
			continue
		}
		if len(grant.Tools) != len(trainingTools) {
			t.Fatalf("unexpected training grants: %+v", grant.Tools)
		}
		for _, tool := range grant.Tools {
			if !slices.Contains(trainingTools, tool.Name) {
				t.Fatalf("unexpected training tool: %s", tool.Name)
			}
		}
	}
	if !s.AllowsRouteForTask(http.MethodGet, "/api/workspaces/ws-1/training/jobs", "") {
		t.Fatal("training GET route should be allowed")
	}
	for _, path := range []string{"/api/workspaces/ws-1/training/jobs/j/confirm", "/api/daemon/tasks/t/harness/training", "/api/workspaces/ws-1/training/workers", "/api/workspaces/ws-1/training/datasets/a/versions/v/derive-yolo"} {
		if s.AllowsRouteForTask(http.MethodPost, path, "") {
			t.Errorf("task token can write %s", path)
		}
	}
}

func TestTrainingToolNamesFitHarnessLimit(t *testing.T) {
	assetTools := []string{"asset_search", "asset_get", "asset_list_versions", "asset_get_lineage"}
	expectedLengths := map[string]int{
		"asset_search":                 41,
		"asset_get":                    38,
		"asset_list_versions":          48,
		"asset_get_lineage":            46,
		"training_list_datasets":       53,
		"training_get_dataset":         51,
		"training_list_workers":        52,
		"training_get_capabilities":    56,
		"training_preview_recipe":      54,
		"training_list_jobs":           49,
		"training_get_job":             47,
		"training_get_logs":            48,
		"training_get_metrics":         51,
		"training_propose_job":         51,
		"training_propose_cancel":      54,
		"training_derive_yolo_dataset": 59,
	}
	for server, tools := range map[string][]string{
		"custom_assets_12345678":   assetTools,
		"custom_training_12345678": trainingTools,
	} {
		for _, tool := range tools {
			got := HarnessMCPToolName(server, tool)
			if len(got) != expectedLengths[tool] || len(got) > 64 {
				t.Fatalf("%s/%s length %d, want %d", server, tool, len(got), expectedLengths[tool])
			}
		}
	}
	longTool := strings.Repeat("training_", 12) + "propose_job"
	name := HarnessMCPToolName("custom_training_12345678", longTool)
	if len(name) != 64 || !strings.HasSuffix(name, "_"+shortTrainingHash("custom_training_12345678", strings.Repeat("training_", 12)+"propose_job")) {
		t.Fatalf("long-name hash contract changed: %s", name)
	}
	if again := HarnessMCPToolName("custom_training_12345678", longTool); again != name {
		t.Fatalf("long-name hash is unstable: %s != %s", name, again)
	}
	other := HarnessMCPToolName("custom_training_12345678", longTool+"x")
	if other == name || shortTrainingHash("custom_training_12345678", longTool) == shortTrainingHash("custom_training_12345678", longTool+"x") {
		t.Fatal("long tool name truncation collides")
	}
}

func shortTrainingHash(server, tool string) string {
	h := sha256.Sum256([]byte(server + "\x00" + tool))
	return hex.EncodeToString(h[:])[:12]
}
