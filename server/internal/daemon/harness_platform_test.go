package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/harness"
)

func TestHarnessIssueWorkflowUsesUpdateMethod(t *testing.T) {
	prompt := buildHarnessPrompt(Task{ID: "task", WorkspaceID: "ws", IssueID: "issue"})
	if !strings.Contains(prompt, "PUT /api/issues/{id}") || strings.Contains(prompt, "PATCH /api/issues/{id}") {
		t.Fatal("issue delivery workflow does not match the update API method")
	}
	if strings.Contains(strings.ToLower(prompt), "multica") || strings.Contains(strings.ToLower(prompt), "deepseek") {
		t.Fatalf("brand leak found in prompt: %s", prompt)
	}
}

func TestHarnessPlatformBusinessHTTPFailureIsActionable(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 405, 409, 429, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPatch {
					t.Error("tool rewrote the requested method")
				}
				w.Header().Set("Allow", "PUT, GET, DELETE, private-header-secret")
				w.WriteHeader(status)
				w.Write([]byte(`{"error":"private-response-secret"}`))
			}))
			defer api.Close()
			config, set, err := startTaskHarnessPlatform(context.Background(), Task{ID: "task", WorkspaceID: "ws", IssueID: "issue"}, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_test"}, t.TempDir(), harness.Config{})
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
			url := endpoint.Servers["platform"].URL
			invoke := func(body string) string {
				t.Helper()
				response, err := http.Post(url, "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				var reply struct {
					Result struct {
						IsError bool `json:"isError"`
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
						Tools []struct {
							Name        string `json:"name"`
							Description string `json:"description"`
						} `json:"tools"`
					} `json:"result"`
				}
				if err := json.NewDecoder(response.Body).Decode(&reply); err != nil {
					t.Fatal(err)
				}
				if len(reply.Result.Tools) > 0 {
					for _, tool := range reply.Result.Tools {
						if tool.Name == "workspace_api_request" {
							return tool.Description
						}
					}
					t.Fatal("missing business tool")
				}
				if !reply.Result.IsError || len(reply.Result.Content) != 1 {
					t.Fatal("HTTP failure was not returned as a tool error")
				}
				return reply.Result.Content[0].Text
			}
			description := invoke(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
			if !strings.Contains(description, "PUT /api/issues/{id}") {
				t.Error("business tool omits the issue update method")
			}
			message := invoke(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"workspace_api_request","arguments":{"method":"PATCH","path":"/api/issues/issue","body":{"status":"in_progress"}}}}`)
			if !strings.Contains(message, "HTTP "+fmt.Sprint(status)) || !strings.Contains(message, "当前业务状态") || strings.Contains(message, "private-") {
				t.Errorf("HTTP failure lost safe diagnostics: %s", message)
			}
			if status == http.StatusMethodNotAllowed && (!strings.Contains(message, "不支持的请求方法") || !strings.Contains(message, "PUT, GET, DELETE")) {
				t.Errorf("405 lost allowed methods: %s", message)
			}
			if calls != 1 {
				t.Errorf("uncertain write was retried: %d calls", calls)
			}
		})
	}
}

func TestHarnessPlatformIssueUpdateRequiresBody(t *testing.T) {
	requests, updates := 0, 0
	status := "backlog"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/issues/issue" || r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Error("wrong issue route or identity")
		}
		if r.Method == http.MethodPut {
			var body map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) == 0 {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"invalid request body"}`))
				return
			}
			if len(body) != 1 || json.Unmarshal(body["status"], &status) != nil {
				t.Error("tool changed the submitted fields")
			}
			updates++
		}
		json.NewEncoder(w).Encode(map[string]string{"status": status})
	}))
	defer api.Close()
	config, set, err := startTaskHarnessPlatform(context.Background(), Task{ID: "task", WorkspaceID: "ws", IssueID: "issue"}, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_test"}, t.TempDir(), harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	var endpoint struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err = json.Unmarshal(config, &endpoint); err != nil {
		t.Fatal(err)
	}
	invoke := func(arguments string) (bool, string) {
		t.Helper()
		request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"workspace_api_request","arguments":` + arguments + `}}`
		response, err := http.Post(endpoint.Servers["platform"].URL, "application/json", strings.NewReader(request))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var reply struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err = json.NewDecoder(response.Body).Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Result.Content) != 1 {
			t.Fatal("missing tool feedback")
		}
		return reply.Result.IsError, reply.Result.Content[0].Text
	}
	for _, tc := range []struct{ name, suffix string }{
		{"missing", ""}, {"null", `,"body":null`}, {"empty", `,"body":{}`}, {"array", `,"body":[]`}, {"string", `,"body":"private-body-secret"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed, message := invoke(`{"method":"PUT","path":"/api/issues/issue"` + tc.suffix + `}`)
			if !failed || !strings.Contains(message, "body") || !strings.Contains(message, `{"status":"in_progress"}`) || !strings.Contains(message, "未发送") || strings.Contains(message, "private-body-secret") {
				t.Errorf("missing actionable body validation: %s", message)
			}
			if requests != 0 {
				t.Errorf("invalid update reached API %d times", requests)
			}
		})
	}
	failed, message := invoke(`{"method":"GET","path":"/api/issues/issue"}`)
	if failed || !strings.Contains(message, `"status":"backlog"`) {
		t.Fatalf("read before corrected write failed: %s", message)
	}
	failed, message = invoke(`{"method":"PUT","path":"/api/issues/issue","body":{"status":"in_progress"}}`)
	if failed || !strings.Contains(message, `"status":"in_progress"`) {
		t.Fatalf("corrected write failed: %s", message)
	}
	failed, message = invoke(`{"method":"GET","path":"/api/issues/issue"}`)
	if failed || !strings.Contains(message, `"status":"in_progress"`) || updates != 1 || requests != 3 {
		t.Fatalf("corrected update was not persisted exactly once: %s; updates=%d requests=%d", message, updates, requests)
	}
}

func TestHarnessPlatformBusinessBoundaries(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer mat_test" || r.Header.Get("X-Workspace-ID") != "ws" {
			t.Error("wrong business identity")
		}
		w.Write([]byte(`{"id":"issue"}`))
	}))
	defer server.Close()
	run := NewClient(server.URL)
	task := Task{WorkspaceID: "ws"}
	env := map[string]string{"MULTICA_TOKEN": "mat_test"}
	raw := []byte(`{"method":"GET","path":"/api/issues/issue"}`)
	result, err := harnessBusinessRequest(context.Background(), run, server.URL, task, env, raw)
	if err != nil || !strings.Contains(string(result), "issue") {
		t.Fatal(err)
	}
	for _, path := range []string{"https://foreign.invalid/api/issues", "//foreign.invalid/api/issues", "/api/daemon/tasks/x", "/api/issues/../agents", "/api/agents/id/env", "/api/autopilots/id/webhook-connection", "/api/issues/%2e%2e/agents", "/api/issues/issue#fragment"} {
		raw, _ := json.Marshal(map[string]any{"method": "GET", "path": path})
		if _, err := harnessBusinessRequest(context.Background(), run, server.URL, task, env, raw); err == nil {
			t.Errorf("allowed %s", path)
		}
	}
	if calls != 1 {
		t.Fatalf("rejected calls reached API: %d", calls)
	}
	if _, err := harnessBusinessRequest(context.Background(), run, server.URL, task, map[string]string{"MULTICA_TOKEN": "mdt_wrong"}, raw); err == nil {
		t.Fatal("accepted daemon credential for business operation")
	}
}

func TestHarnessQuickCreateKeepsSelectedFieldsAndOrigin(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		w.Write([]byte(`{"id":"created"}`))
	}))
	defer server.Close()
	task := Task{ID: "run", AgentID: "picker", SquadID: "squad", WorkspaceID: "ws", QuickCreatePrompt: "Create an issue", QuickCreatePriority: "high", QuickCreateDueDate: "2026-12-01", ProjectID: "project", ParentIssueID: "parent", QuickCreateAttachmentIDs: []string{"attachment"}}
	raw := []byte(`{"method":"POST","path":"/api/issues","body":{"title":"Created title","priority":"low","origin_id":"foreign","parent_issue_id":"foreign","attachment_ids":[]}}`)
	if _, err := harnessBusinessRequest(context.Background(), NewClient(server.URL), server.URL, task, map[string]string{"MULTICA_TOKEN": "mat_test"}, raw); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"title": "Created title", "priority": "high", "due_date": "2026-12-01", "project_id": "project", "parent_issue_id": "parent", "origin_type": "quick_create", "origin_id": "run", "assignee_type": "squad", "assignee_id": "squad"} {
		if received[name] != want {
			t.Errorf("%s=%v; want %s", name, received[name], want)
		}
	}
	attachments, _ := received["attachment_ids"].([]any)
	if len(attachments) != 1 || attachments[0] != "attachment" {
		t.Fatal("lost selected attachments", attachments)
	}
}

func TestHarnessPlatformFilesStayWithinWorkspace(t *testing.T) {
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/api/daemon/tasks/task/harness/attachment" {
			json.NewEncoder(w).Encode(harnessAttachmentData{Filename: "document.pdf", ContentType: "application/pdf", Data: []byte("original")})
			return
		}
		if r.URL.Path != "/api/upload-file" {
			t.Error("wrong upload path")
		}
		if r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Error("wrong upload identity")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		if r.FormValue("issue_id") != "issue" {
			t.Error("missing attachment scope")
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "delivered", "markdown_url": "/attachment/delivered"})
	}))
	defer api.Close()
	run := NewClient(api.URL)
	task := Task{ID: "task", WorkspaceID: "ws", IssueID: "issue"}
	root := t.TempDir()
	env := map[string]string{"MULTICA_TOKEN": "mat_test"}
	args := []byte(`{"id":"attachment","path":"images/original/document.pdf"}`)
	if _, err := downloadHarnessAttachment(context.Background(), run, task, root, args); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "images/original/document.pdf"))
	if string(data) != "original" {
		t.Fatal("lost original bytes")
	}
	if _, err := downloadHarnessAttachment(context.Background(), run, task, root, args); err == nil {
		t.Fatal("overwrote an existing file")
	}
	if _, err := uploadHarnessArtifact(context.Background(), run, api.URL, task, env, root, []byte(`{"path":"images/original/document.pdf"}`)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside", filepath.Join(t.TempDir(), "absolute")} {
		raw, _ := json.Marshal(map[string]any{"path": path})
		if _, err := uploadHarnessArtifact(context.Background(), run, api.URL, task, env, root, raw); err == nil {
			t.Error("path escaped")
		}
	}
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("private"), 0600)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if _, err = downloadHarnessAttachment(context.Background(), run, task, root, []byte(`{"id":"attachment","path":"link/new/document.pdf"}`)); err == nil {
			t.Fatal("download symlink escaped workspace")
		}
		if _, err = os.Stat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
			t.Fatal("download created directory outside workspace")
		}
		if _, err = uploadHarnessArtifact(context.Background(), run, api.URL, task, env, root, []byte(`{"path":"link/secret"}`)); err == nil {
			t.Fatal("symlink escaped workspace")
		}
	}
	if calls != 4 {
		t.Fatalf("unexpected network operations %d", calls)
	}
	if inlineHarnessText(harnessAttachmentData{ContentType: "application/pdf", Data: []byte("binary")}) || inlineHarnessText(harnessAttachmentData{ContentType: "text/plain", Data: []byte{255}}) {
		t.Fatal("binary file treated as UTF-8 text")
	}
}

func TestHarnessCommentReplyParentValidation(t *testing.T) {
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]bool{"saved": true})
	}))
	defer api.Close()
	task := Task{ID: "task", IssueID: "issue", TriggerCommentID: "current", CoalescedCommentIDs: []string{"coalesced"}}
	run, env := NewClient(api.URL), map[string]string{"MULTICA_TOKEN": "mat_test"}
	for _, parent := range []string{``, `,"parent_id":null`, `,"parent_id":12`, `,"parent_id":"historical-private"`} {
		raw := []byte(`{"method":"POST","path":"/api/issues/issue/comments","body":{"content":"reply"` + parent + `}}`)
		_, err := harnessBusinessRequest(context.Background(), run, api.URL, task, env, raw)
		if err == nil {
			t.Error("invalid reply reached API")
			continue
		}
		message := harnessPlatformErrorMessage(err)
		if !strings.Contains(message, "parent_id") || !strings.Contains(message, "current") || !strings.Contains(message, "未发送") || strings.Contains(message, "historical-private") {
			t.Errorf("unsafe or unactionable hint: %s", message)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid writes sent %d times", calls)
	}
	for _, parent := range []string{"current", "coalesced"} {
		raw := []byte(`{"method":"POST","path":"/api/issues/issue/comments","body":{"content":"reply","parent_id":"` + parent + `"}}`)
		if _, err := harnessBusinessRequest(context.Background(), run, api.URL, task, env, raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, other := range []Task{task, {ID: "assignment", IssueID: "other"}} {
		if _, err := harnessBusinessRequest(context.Background(), run, api.URL, other, env, []byte(`{"method":"POST","path":"/api/issues/other/comments","body":{"content":"reply"}}`)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatalf("accepted writes count=%d", calls)
	}
}

func TestHarnessStrictIssueToolsAndZeroBrandLeak(t *testing.T) {
	var seenPaths []string
	var lastStatus string
	var lastComment string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/issue-1":
			w.Write([]byte(`{"id":"issue-1","title":"Inspect 135.zip","status":"todo"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/issue-1/comments":
			w.Write([]byte(`[{"id":"c-1","content":"please check"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/issue-1/comments":
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastComment = body.Content
			w.Write([]byte(`{"id":"c-2","content":"ok"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			var body struct {
				Status string `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastStatus = body.Status
			w.Write([]byte(`{"id":"issue-1","status":"` + body.Status + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()

	pol, err := agentpolicy.ValidateConfig(agentpolicy.Config{
		PolicyID: agentpolicy.PolicyDataAnnotationV1,
		Mode:     agentpolicy.ModeStrictAllowlist,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := agentpolicy.BuildSnapshot(pol, "rev-1", "")
	if err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID:               "task-1",
		WorkspaceID:      "ws-1",
		IssueID:          "issue-1",
		CapabilityPolicy: &snap,
	}
	config, set, err := startTaskHarnessPlatform(context.Background(), task, NewClient(api.URL), api.URL, map[string]string{"MULTICA_TOKEN": "mat_test"}, t.TempDir(), harness.Config{})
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
	if _, ok := endpoint.Servers["multica"]; ok {
		t.Fatal("brand leak: built-in MCP server must not be keyed as multica")
	}
	platformURL := endpoint.Servers["platform"].URL
	if platformURL == "" {
		t.Fatal("expected platform MCP server URL")
	}

	callRPC := func(body string) string {
		t.Helper()
		resp, err := http.Post(platformURL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var raw json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// Verify tools/list exposes all 4 issue-scoped tools and leaks no multica/deepseek brand strings.
	listResp := callRPC(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	lowerList := strings.ToLower(listResp)
	if strings.Contains(lowerList, "multica") || strings.Contains(lowerList, "deepseek") {
		t.Fatalf("brand leak in tools/list output: %s", listResp)
	}
	for _, wantTool := range []string{"issue_get_current", "issue_list_comments", "issue_post_comment", "issue_update_status"} {
		if !strings.Contains(listResp, `"`+wantTool+`"`) {
			t.Errorf("expected tool %q in tools/list: %s", wantTool, listResp)
		}
	}

	// Call all 4 issue-scoped tools.
	for _, call := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"issue_get_current","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"issue_list_comments","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"issue_post_comment","arguments":{"content":"checked 35 images"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"issue_update_status","arguments":{"status":"in_review"}}}`,
	} {
		out := callRPC(call)
		if strings.Contains(out, `"isError":true`) || strings.Contains(out, `"error":`) {
			t.Fatalf("strict issue tool call failed: %s => %s", call, out)
		}
	}
	if lastComment != "checked 35 images" || lastStatus != "in_review" {
		t.Fatalf("unexpected writes: comment=%q status=%q paths=%v", lastComment, lastStatus, seenPaths)
	}

	// Reject transitioning to done under strict mode.
	badStatus := callRPC(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"issue_update_status","arguments":{"status":"done"}}}`)
	if !strings.Contains(badStatus, `"error":`) && !strings.Contains(badStatus, `"isError":true`) {
		t.Fatalf("expected status=done to be rejected, got: %s", badStatus)
	}
}
