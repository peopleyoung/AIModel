package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

func TestHarnessOntologyProbeCapabilityAndRestrictedProfile(t *testing.T) {
	t.Setenv("MULTICA_NUWA_DIR", "")
	for _, restricted := range []bool{false, true} {
		task := Task{ID: "task", WorkspaceID: assetTestWS}
		if restricted {
			task.Preannotation = &pa.Batch{}
		}
		config, set, err := startTaskHarnessPlatform(context.Background(), task, NewClient("http://127.0.0.1"), "http://127.0.0.1", map[string]string{"MULTICA_NUWA_DIR": "/untrusted-agent-env"}, t.TempDir(), harness.Config{})
		if err != nil {
			t.Fatal(err)
		}
		var endpoint struct {
			Servers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(config, &endpoint); err != nil {
			t.Fatal(err)
		}
		invoke := func(body string) string {
			t.Helper()
			response, err := http.Post(endpoint.Servers["multica"].URL, "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var result json.RawMessage
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			return string(result)
		}
		listed := invoke(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if strings.Contains(listed, nuwa.ToolName) == restricted {
			t.Fatal("wrong probe exposure for profile")
		}
		called := invoke(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"multica_ontology_probe","arguments":{"action":"report"}}}`)
		if !restricted && (!strings.Contains(called, "managed_component_not_configured") || !strings.Contains(called, harness.Version)) {
			t.Fatalf("capability report: %s", called)
		}
		if restricted && !strings.Contains(called, `"isError":true`) {
			t.Fatal("restricted profile invoked probe")
		}
		set.Close()
	}
}
