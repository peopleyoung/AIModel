package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestStrictCapabilityPolicyEnforcesToolAllowlistAndMembersLookup(t *testing.T) {
	policy, ok := agentpolicy.Lookup(agentpolicy.PolicyDataAnnotationV1)
	if !ok {
		t.Fatal("missing data-annotation-v1 builtin policy")
	}
	snap, err := agentpolicy.BuildSnapshot(policy, "rev-strict-1", "")
	if err != nil {
		t.Fatal(err)
	}

	var sawMembersCall, sawZipInspectCall, sawAnnotationCall, sawForbiddenIssueCall bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/members":
			sawMembersCall = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[{"id":"m1","user_id":"u1","name":"Alice","email":"alice@secret.test","role":"owner"}]`)
		case "/api/daemon/tasks/task-strict/harness/zip-inspect":
			sawZipInspectCall = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"image_count":35,"filename":"135.zip"}`)
		case "/api/daemon/tasks/task-strict/harness/annotation":
			sawAnnotationCall = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"items":[]}`)
		case "/api/issues":
			sawForbiddenIssueCall = true
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()

	task := Task{
		ID:               "task-strict",
		WorkspaceID:      "00000000-0000-0000-0000-000000000001",
		Attempt:          1,
		DispatchedAt:     "2026-12-15T00:00:00Z",
		CapabilityPolicy: &snap,
	}
	client := NewClient(api.URL)
	client.SetToken("mdt_test")
	cfg, host, err := startTaskHarnessPlatform(
		context.Background(),
		task,
		client,
		api.URL,
		map[string]string{"MULTICA_TOKEN": "mat_strict_test"},
		t.TempDir(),
		harness.Config{},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	var endpoint struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(cfg, &endpoint); err != nil {
		t.Fatal(err)
	}
	invoke := func(payload string) string {
		resp, err := http.Post(endpoint.Servers[agentpolicy.BuiltinMCPServerName].URL, "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}

	// 1. tools/list exposes allowed annotation & member tools, hides workspace_api_request / multica_request.
	listResp := invoke(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, mustHave := range []string{
		"list_workspace_members",
		"inspect_zip_attachment",
		"asset_search",
		"annotation_propose_asset_import",
		"annotation_propose_task",
		"annotation_save_ai_draft",
		"annotation_read_image",
	} {
		if !strings.Contains(listResp, mustHave) {
			t.Fatalf("expected allowed tool %s in tools/list: %s", mustHave, listResp)
		}
	}
	for _, mustHide := range []string{"workspace_api_request", "multica_request", "download_attachment", "upload_artifact", "asset_get_lineage"} {
		if strings.Contains(listResp, mustHide) {
			t.Fatalf("forbidden tool %s leaked into tools/list: %s", mustHide, listResp)
		}
	}

	// 2. Allowed tool: multica_list_members succeeds and redacts email.
	membersOut := invoke(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"multica_list_members","arguments":{}}}`)
	if !sawMembersCall || strings.Contains(membersOut, `"isError":true`) || !strings.Contains(membersOut, "Alice") || strings.Contains(membersOut, "alice@secret.test") {
		t.Fatalf("unexpected multica_list_members output: %s", membersOut)
	}

	// 3. Allowed tool: multica_inspect_zip_attachment succeeds.
	zipOut := invoke(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"multica_inspect_zip_attachment","arguments":{"attachment_id":"att-135"}}}`)
	if !sawZipInspectCall || strings.Contains(zipOut, `"isError":true`) || !strings.Contains(zipOut, "35") {
		t.Fatalf("unexpected multica_inspect_zip_attachment output: %s", zipOut)
	}

	// 4. Allowed tool: annotation_list_tasks succeeds.
	annOut := invoke(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"annotation_list_tasks","arguments":{}}}`)
	if !sawAnnotationCall || strings.Contains(annOut, `"isError":true`) {
		t.Fatalf("unexpected annotation_list_tasks output: %s", annOut)
	}

	// 5. Forbidden tool: direct invocation of multica_request is rejected before reaching API.
	blockedOut := invoke(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"multica_request","arguments":{"method":"GET","path":"/api/issues"}}}`)
	if !strings.Contains(blockedOut, `"isError":true`) || sawForbiddenIssueCall {
		t.Fatalf("forbidden multica_request was not blocked: out=%s reachedAPI=%v", blockedOut, sawForbiddenIssueCall)
	}
}
