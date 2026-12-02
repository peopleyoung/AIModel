package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

func TestHarnessOntologyExtractionToolBindsHostIdentityAndRoutesRequests(t *testing.T) {
	const workspaceID = "00000000-0000-4000-8000-000000000001"
	const taskID = "00000000-0000-4000-8000-000000000002"
	const extractionID = "00000000-0000-4000-8000-000000000003"
	t.Setenv("MULTICA_NUWA_DIR", "")
	type requestRecord struct {
		method, path, workspace, authorization string
		body                                   map[string]any
	}
	var requests []requestRecord
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mat_task" || r.Header.Get("X-Workspace-ID") != workspaceID {
			t.Errorf("request did not use task credentials and workspace: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		requests = append(requests, requestRecord{
			method: r.Method, path: r.URL.Path, workspace: r.Header.Get("X-Workspace-ID"),
			authorization: r.Header.Get("Authorization"), body: body,
		})
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"id":"`+extractionID+`","workspace_id":"`+workspaceID+`","cards":[{"id":"review:C1:fixture","kind":"human_review","revision":1,"expect":{"type":"object"}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"`+extractionID+`","state":"queued"}`)
	}))
	defer api.Close()

	config, set, err := startTaskHarnessPlatform(context.Background(),
		Task{ID: taskID, WorkspaceID: workspaceID}, NewClient(api.URL), api.URL,
		map[string]string{"MULTICA_TOKEN": "mat_task"}, t.TempDir(), harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	var endpoint struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(config, &endpoint); err != nil {
		t.Fatal(err)
	}
	toolURL := endpoint.Servers["multica"].URL
	call := func(id int, name, arguments string, wantError bool) map[string]any {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + arguments + `}}`
		response, err := http.Post(toolURL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var result struct {
			Error  any `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Error != nil || result.Result.IsError != wantError || len(result.Result.Content) != 1 {
			t.Fatalf("tool call failed: %+v", result)
		}
		if wantError {
			return nil
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(result.Result.Content[0].Text), &decoded); err != nil {
			t.Fatalf("tool response was not JSON: %s", result.Result.Content[0].Text)
		}
		return decoded
	}

	listResponse, err := http.Post(toolURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(listResponse.Body).Decode(&listed); err != nil {
		listResponse.Body.Close()
		t.Fatal(err)
	}
	listResponse.Body.Close()
	var extractionTool *struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	}
	for i := range listed.Result.Tools {
		if listed.Result.Tools[i].Name == nuwa.ExtractionToolName {
			extractionTool = &listed.Result.Tools[i]
			break
		}
	}
	if extractionTool == nil || !strings.Contains(extractionTool.Description, "Only engine-reported stages are complete") || !strings.Contains(extractionTool.Description, "task credentials cannot sign") {
		t.Fatal("durable extraction capability or its stage constraint was not advertised")
	}
	properties, _ := extractionTool.InputSchema["properties"].(map[string]any)
	if properties["action"] == nil || extractionTool.InputSchema["additionalProperties"] != false {
		t.Fatalf("unexpected extraction input schema: %+v", extractionTool.InputSchema)
	}

	submitted := call(2, nuwa.ExtractionToolName, `{"action":"submit","client_token":"00000000-0000-4000-8000-000000000004","sources":[{"material_id":"00000000-0000-4000-8000-000000000005","revision":1}]}`, false)
	if submitted["id"] != extractionID {
		t.Fatalf("submit response did not preserve extraction identity: %v", submitted)
	}
	queried := call(3, nuwa.ExtractionToolName, `{"action":"get","extraction_id":"`+extractionID+`"}`, false)
	if queried["id"] != extractionID || len(requests) != 2 {
		t.Fatalf("query response or call count mismatch: %v requests=%+v", queried, requests)
	}
	cards, _ := queried["cards"].([]any)
	if len(cards) != 1 {
		t.Fatalf("human review card was not preserved by MCP: %v", queried)
	}
	card, _ := cards[0].(map[string]any)
	if card["kind"] != "human_review" || card["id"] != "review:C1:fixture" {
		t.Fatalf("MCP changed the human review contract: %v", card)
	}
	if requests[0].method != http.MethodPost || requests[0].path != "/api/workspaces/"+workspaceID+"/ontology/extractions" || requests[0].body["client_token"] == nil {
		t.Fatalf("submit route or body was not bound to the host workspace: %+v", requests[0])
	}
	if requests[1].method != http.MethodGet || requests[1].path != "/api/workspaces/"+workspaceID+"/ontology/extractions/"+extractionID {
		t.Fatalf("query route was not bound to the host extraction: %+v", requests[1])
	}
	for i, arguments := range []string{
		`{"action":"get","client_token":"00000000-0000-4000-8000-000000000004","sources":[{"material_id":"00000000-0000-4000-8000-000000000005","revision":1}]}`,
		`{"action":"cancel"}`,
		`{"action":"submit","extraction_id":"` + extractionID + `"}`,
		`{"action":"get","extraction_id":"../other"}`,
		`{"action":"delete","extraction_id":"` + extractionID + `"}`,
		`{"action":"get","extraction_id":"` + extractionID + `","workspace_id":"other"}`,
	} {
		call(4+i, nuwa.ExtractionToolName, arguments, true)
	}
	if len(requests) != 2 {
		t.Fatalf("invalid tool request reached the business API: %+v", requests)
	}
}
