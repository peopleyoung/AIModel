package agentpolicy

import (
	"net/http"
	"testing"
)

func TestDataAnnotationPolicyEnforcement(t *testing.T) {
	policy, err := ValidateConfig(Config{
		PolicyID:  PolicyDataAnnotationV1,
		Mode:      ModeStrictAllowlist,
		ProjectID: "proj-1",
	})
	if err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	snap, err := BuildSnapshot(policy, "rev-1", "proj-1")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if !snap.IsStrict() {
		t.Fatal("expected strict snapshot")
	}
	if snap.Policy.Sandbox.Shell || snap.Policy.Sandbox.WriteFiles || snap.Policy.Sandbox.ExternalMCP || snap.Policy.Sandbox.GenericMulticaRequest {
		t.Fatalf("sandbox must lock down shell, write_files, external_mcp, and generic_multica_request: %+v", snap.Policy.Sandbox)
	}
	if snap.AllowsTool("multica_request") {
		t.Fatal("generic multica_request must be denied")
	}
	if !snap.AllowsTool("annotation_save_ai_draft") || !snap.AllowsTool("multica_list_members") || !snap.AllowsTool("multica_inspect_zip_attachment") {
		t.Fatal("expected annotation & member tools to be allowed")
	}
	if !snap.AllowsAssetKind("dataset") || snap.AllowsAssetKind("model") {
		t.Fatal("expected only dataset asset kind to be allowed")
	}

	allowedRoutes := [][2]string{
		{http.MethodGet, "/api/members"},
		{http.MethodGet, "/api/workspaces/ws-1/members"},
		{http.MethodGet, "/api/workspaces/ws-1/assets"},
		{http.MethodGet, "/api/workspaces/ws-1/assets/a1/versions/v1"},
		{http.MethodGet, "/api/workspaces/ws-1/annotation-tasks"},
	}
	for _, tc := range allowedRoutes {
		if !snap.AllowsRoute(tc[0], tc[1]) {
			t.Errorf("expected route %s %s to be allowed", tc[0], tc[1])
		}
	}

	deniedRoutes := [][2]string{
		{http.MethodPost, "/api/issues"},
		{http.MethodPut, "/api/issues/i1"},
		{http.MethodGet, "/api/issues"},
		{http.MethodPost, "/api/projects"},
		{http.MethodPost, "/api/workspaces/ws-1/assets"},
		{http.MethodPost, "/api/workspaces/ws-1/assets/a1/versions/v1/publish"},
		{http.MethodPost, "/api/workspaces/ws-1/asset-training/runs"},
		{http.MethodGet, "/api/workspaces/ws-1/assets/a1/versions/v1/training-approval"},
		{http.MethodPost, "/api/workspaces/ws-1/annotation-tasks/t1/review"},
		{http.MethodPost, "/api/workspaces/ws-1/annotation-tasks/t1/publish-version"},
		{http.MethodGet, "/api/agents"},
		{http.MethodDelete, "/api/workspaces/ws-1/members/m1"},
	}
	for _, tc := range deniedRoutes {
		if snap.AllowsRoute(tc[0], tc[1]) {
			t.Errorf("expected route %s %s to be denied", tc[0], tc[1])
		}
	}
}
