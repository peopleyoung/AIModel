package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestHarnessOntologyOnlyExposesAuthorizedBehaviorTools(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"id":"task-07","workspace_id":"`+assetTestWS+`","ontology":{"execution":{"contract":"multica-ontology-execution/v1"}}}`), &task); err != nil {
		t.Fatal(err)
	}
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/api/workspaces/"+assetTestWS+"/ontology/behavior-operations" || r.Header.Get("Authorization") != "Bearer mat_behavior" {
			t.Error("lost trusted behavior identity")
		}
		io.WriteString(w, `{"status":"succeeded","operation_id":"`+assetTestID+`"}`)
	}))
	defer api.Close()
	config, host, err := startTaskHarnessPlatform(context.Background(), task, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_behavior"}, t.TempDir(), harness.Config{Shell: true, WriteFiles: true})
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
		t.Fatal("invalid MCP endpoint")
	}
	invoke := func(body string) string {
		t.Helper()
		resp, e := http.Post(endpoint.Servers["multica"].URL, "application/json", strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
	discovery := invoke(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, name := range []string{"multica_request", "multica_search_assets", "multica_upload_artifact", "multica_read_attachment", "multica_nuwa"} {
		if strings.Contains(discovery, `"name":"`+name+`"`) {
			t.Fatalf("raw tool exposed: %s", name)
		}
		out := invoke(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`)
		if !strings.Contains(out, `"isError":true`) {
			t.Fatalf("hidden tool reachable: %s", name)
		}
	}
	if calls != 0 {
		t.Fatal("raw tool reached business API")
	}
	if !strings.Contains(discovery, `"name":"multica_execute_behavior"`) || !strings.Contains(discovery, `"additionalProperties":false`) {
		t.Fatal("missing strict behavior schema")
	}
	out := invoke(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"multica_execute_behavior","arguments":{"operation_id":"` + assetTestID + `","behavior_id":"query","connector_version":"multica.assets.search/v1","parameters":{},"workspace_id":"forged"}}}`)
	if !strings.Contains(out, `"isError":true`) || calls != 0 {
		t.Fatal("scope override reached API")
	}
	out = invoke(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"multica_execute_behavior","arguments":{"operation_id":"` + assetTestID + `","behavior_id":"query","connector_version":"multica.assets.search/v1","parameters":{}}}}`)
	if strings.Contains(out, `"isError":true`) || calls != 1 {
		t.Fatalf("mapped operation failed: %s", out)
	}
}
