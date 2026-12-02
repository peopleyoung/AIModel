package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/harness"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

const assetTestWS = "00000000-0000-0000-0000-000000000001"
const assetTestID = "00000000-0000-0000-0000-000000000002"
const assetTestVersion = "00000000-0000-0000-0000-000000000003"

func TestHarnessAssetQueriesBindIdentityAndPreserveMatch(t *testing.T) {
	for _, name := range []string{"multica_search_assets", "multica_get_asset", "multica_list_asset_versions", "multica_get_asset_lineage"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer mat_asset_test" || r.Header.Get("X-Workspace-ID") != assetTestWS {
					t.Error("lost bound read identity")
				}
				expected := "/api/workspaces/" + assetTestWS + "/assets"
				switch name {
				case "multica_get_asset":
					expected += "/" + assetTestID + "/versions/" + assetTestVersion
				case "multica_list_asset_versions":
					expected += "/" + assetTestID + "/versions"
				case "multica_get_asset_lineage":
					expected += "/" + assetTestID + "/lineage"
				}
				if r.URL.Path != expected {
					t.Errorf("path %s want %s", r.URL.Path, expected)
				}
				if name == "multica_search_assets" && (r.URL.Query().Get("format") != "coco" || r.URL.Query().Get("review") != "unknown") {
					t.Error("lost structured filters")
				}
				record := map[string]any{"asset": map[string]any{"id": assetTestID}, "version": map[string]any{"id": assetTestVersion, "publication_status": "published", "verification_status": "pending", "review_status": "unknown"}}
				var out any = map[string]any{"items": []any{record}, "next_cursor": "next", "applied_filters": map[string]string{"publication": "published"}}
				if name == "multica_get_asset" {
					out = record
				}
				if name == "multica_list_asset_versions" {
					out = map[string]any{"items": []any{map[string]string{"id": assetTestVersion}}, "next_cursor": "next"}
				}
				if name == "multica_get_asset_lineage" {
					out = map[string]any{"items": []any{map[string]string{"source_asset_id": assetTestID, "source_version_id": assetTestVersion, "version_id": assetTestVersion}}, "next_cursor": "next"}
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer api.Close()
			args := `{"asset_id":"` + assetTestID + `"}`
			if name == "multica_get_asset" {
				args = `{"asset_id":"` + assetTestID + `","version_id":"` + assetTestVersion + `"}`
			}
			if name == "multica_search_assets" {
				args = `{"format":"coco","review":"unknown","limit":20}`
			}
			raw, err := harnessAssetRequest(context.Background(), NewClient(api.URL), api.URL, Task{WorkspaceID: assetTestWS, WorkspaceSlug: "ml"}, map[string]string{"MULTICA_TOKEN": "mat_asset_test"}, name, []byte(args))
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || !strings.Contains(string(raw), "/ml/assets/"+assetTestID+"?version="+assetTestVersion) || !strings.Contains(string(raw), `"files_managed":false`) {
				t.Fatalf("incorrect result: %s", raw)
			}
			if name == "multica_search_assets" && (!strings.Contains(string(raw), `"matched_version_id":"`+assetTestVersion) || !strings.Contains(string(raw), `"verification_status":"pending"`) || !strings.Contains(string(raw), `"next_cursor":"next"`)) {
				t.Fatal("lost match, independent status or cursor")
			}
		})
	}
}
func TestHarnessAssetRejectsScopeOverrideAndNonTaskTokens(t *testing.T) {
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.Write([]byte(`{}`)) }))
	defer api.Close()
	task := Task{WorkspaceID: assetTestWS}
	for _, raw := range []string{`{"workspace_id":"other"}`, `{"method":"POST"}`, `{"path":"/api/assets"}`, `{"limit":101}`, `{"limit":1.5}`, `null`, `{"kind":true}`} {
		if _, err := harnessAssetRequest(context.Background(), NewClient(api.URL), api.URL, task, map[string]string{"MULTICA_TOKEN": "mat_test"}, "multica_search_assets", []byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, token := range []string{"", "pat_test"} {
		if _, err := harnessAssetRequest(context.Background(), NewClient(api.URL), api.URL, task, map[string]string{"MULTICA_TOKEN": token}, "multica_search_assets", []byte(`{}`)); err == nil {
			t.Error("non-task credential accepted")
		}
	}
	if calls != 0 {
		t.Fatal("invalid tool input reached API")
	}
	// The generic tool cannot provide another route to asset writes.
	if _, err := harnessBusinessRequest(context.Background(), NewClient(api.URL), api.URL, task, map[string]string{"MULTICA_TOKEN": "mat_test"}, []byte(`{"method":"POST","path":"/api/workspaces/`+assetTestWS+`/assets","body":{}}`)); err == nil {
		t.Fatal("generic tool exposed asset write")
	}
	if calls != 0 {
		t.Fatal("blocked write reached API")
	}
}
func TestHarnessAssetDiscoveryAndPreannotationIsolation(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "preannotation"}[restricted], func(t *testing.T) {
			task := Task{WorkspaceID: assetTestWS}
			if restricted {
				task.Preannotation = &pa.Batch{}
			}
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, `{}`) }))
			defer api.Close()
			config, host, err := startTaskHarnessPlatform(context.Background(), task, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_test"}, t.TempDir(), harness.Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			var endpoint struct {
				Servers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(config, &endpoint) != nil {
				t.Fatal("invalid config")
			}
			invoke := func(body string) string {
				response, err := http.Post(endpoint.Servers["multica"].URL, "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				raw, _ := io.ReadAll(response.Body)
				return string(raw)
			}
			discovery := invoke(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
			for _, tool := range harnessAssetTools() {
				if strings.Contains(discovery, tool["name"].(string)) == restricted {
					t.Fatalf("tool discovery restriction: %s", discovery)
				}
			}
			if strings.Contains(discovery, "multica_get_role_view") == restricted {
				t.Fatal("role tool escaped preannotation isolation")
			}
			if !restricted {
				role := invoke(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"multica_get_role_view","arguments":{"squad_id":"forged"}}}`)
				if !strings.Contains(role, `"isError":true`) || calls.Load() != 0 {
					t.Fatal("role scope override reached the business API")
				}
			}
			if restricted {
				role := invoke(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"multica_get_role_view","arguments":{}}}`)
				if !strings.Contains(role, `"isError":true`) {
					t.Fatal("restricted run called hidden role consumer")
				}
				out := invoke(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"multica_search_assets","arguments":{}}}`)
				if !strings.Contains(out, `"isError":true`) {
					t.Fatal("restricted run called hidden asset tool")
				}
			}
		})
	}
}
func TestHarnessAssetResponseBoundsAndErrorRedaction(t *testing.T) {
	for _, mode := range []string{"oversize", "forbidden", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "oversize":
					io.WriteString(w, strings.Repeat("x", (1<<20)+1))
				case "forbidden":
					w.WriteHeader(403)
					io.WriteString(w, `{"error":"private-secret"}`)
				case "malformed":
					io.WriteString(w, `null`)
				}
			}))
			defer api.Close()
			_, err := harnessAssetRequest(context.Background(), NewClient(api.URL), api.URL, Task{WorkspaceID: assetTestWS}, map[string]string{"MULTICA_TOKEN": "mat_test"}, "multica_search_assets", []byte(`{}`))
			if err == nil || strings.Contains(harnessPlatformErrorMessage(err), "private-secret") {
				t.Fatalf("unsafe error %v", err)
			}
		})
	}
}
