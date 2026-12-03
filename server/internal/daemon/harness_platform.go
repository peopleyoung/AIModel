package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

// This MCP endpoint exposes product operations using existing authorization.
// It contains no Harness history, executor, replay or model transport.
func startTaskHarnessPlatform(ctx context.Context, task Task, run *Client, baseURL string, env map[string]string, workDir string, permissions harness.Config) (json.RawMessage, *pluginHookMCPSet, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	token, err := randomBrokerToken()
	if err != nil {
		listener.Close()
		return nil, nil, err
	}
	path := "/" + token
	descriptor := func(name, description string, schema any) map[string]any {
		return map[string]any{"name": name, "description": description, "inputSchema": schema}
	}
	requestSchema := json.RawMessage(`{"type":"object","properties":{"method":{"type":"string","enum":["GET","POST","PATCH","PUT","DELETE"]},"path":{"type":"string"},"body":{"type":"object","additionalProperties":true,"description":"JSON payload for this endpoint. Required and non-empty for issue updates, for example {\"status\":\"in_progress\"}. GET requests can omit it."}},"required":["method","path"],"additionalProperties":false}`)
	attachmentSchema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`)
	tools := []map[string]any{descriptor("multica_request", `Call an existing Multica business API. Use relative /api/issues, /api/comments, /api/projects, /api/agents, /api/skills, /api/squads, /api/autopilots, /api/members or /api/issue-statuses paths. Update issue fields, including status, with PUT /api/issues/{id} and a non-empty body containing the changed fields; issue updates do not support PATCH. Example: {"method":"PUT","path":"/api/issues/{id}","body":{"status":"in_progress"}}. A method and path alone do not update an issue. Runtime identity and workspace are supplied by the host. Read before writes and never automatically repeat an uncertain write.`, requestSchema), descriptor("multica_read_attachment", "Read an attachment authorized for this run. Images return actual pixels. Downloading or reading metadata does not establish inspection.", attachmentSchema)}
	extractionTool := descriptor(nuwa.ExtractionToolName, nuwa.ExtractionDescription, nuwa.ExtractionParameters)
	tools = append(tools, extractionTool)
	tools = append(tools, descriptor("multica_get_role_view", "Read the fixed business role definitions and implementation gaps authorized for this exact run. This grants no extra tool or data permissions.", json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)))
	tools = append(tools, harnessAssetTools()...)
	probe := nuwa.NewSession(os.Getenv("MULTICA_NUWA_DIR"), task.WorkspaceID, task.ID)
	tools = append(tools, descriptor(nuwa.ToolName, nuwa.Description, nuwa.Parameters))
	if permissions.WriteFiles {
		tools = append(tools, descriptor("multica_download_attachment", "Save original run attachment bytes to a relative path in the workspace. Downloading does not establish inspection.", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"path":{"type":"string"}},"required":["id","path"],"additionalProperties":false}`)))
	}
	if taskCanUploadArtifact(task) {
		tools = append(tools, descriptor("multica_upload_artifact", "Upload a local workspace file to this issue or chat. Returns the attachment ID and delivery URL after server acknowledgement. Do not repeat an uncertain upload.", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)))
	}
	if task.OntologyExtractionID != "" {
		tools = []map[string]any{extractionTool, descriptor("multica_read_attachment", "Read a document attached to this conversation.", attachmentSchema)}
	}
	if task.Ontology != nil {
		tools = []map[string]any{descriptor("multica_get_role_view", "Read fixed role definitions, executable mappings, connector contracts and block reasons for this claim. For a mapped training role, also read the current approved submission and recent runs for the linked process.", json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`))}
		tools = append(tools, harnessBehaviorTools()...)
	}
	if task.Preannotation != nil {
		tool := pa.SubmitTool()
		tools = []map[string]any{descriptor(tool.Name, tool.Description, tool.Parameters)}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		var request pluginHookMCPRequest
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || json.Unmarshal(raw, &request) != nil {
			writePluginHookMCPError(w, nil, -32700, "invalid request")
			return
		}
		switch request.Method {
		case "initialize":
			writePluginHookMCPResult(w, request.ID, map[string]any{"protocolVersion": pluginHookMCPProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "multica", "version": "1"}})
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			writePluginHookMCPResult(w, request.ID, map[string]any{"tools": tools})
		case "tools/call":
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(request.Params, &call) != nil {
				writePluginHookMCPError(w, request.ID, -32602, "invalid tool call")
				return
			}
			if task.OntologyExtractionID != "" && call.Name != nuwa.ExtractionToolName && call.Name != "multica_read_attachment" {
				writePluginHookMCPResult(w, request.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "tool unavailable in ontology chat"}}, "isError": true})
				return
			}
			if task.Ontology != nil && call.Name != "multica_get_role_view" && call.Name != "multica_execute_behavior" && call.Name != "multica_get_behavior_operation" {
				writePluginHookMCPResult(w, request.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "ontology policy blocks this raw tool"}}, "isError": true})
				return
			}
			c, done := context.WithTimeout(r.Context(), 60*time.Second)
			defer done()
			var content []map[string]any
			var err error
			toolFailed := false
			text := func(raw []byte) { content = []map[string]any{{"type": "text", "text": string(raw)}} }
			switch {
			case task.Ontology != nil && task.Preannotation == nil && (call.Name == "multica_execute_behavior" || call.Name == "multica_get_behavior_operation"):
				raw, requestErr := harnessBehaviorRequest(c, run, baseURL, task, env, call.Name, call.Arguments)
				err = requestErr
				var outcome struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(raw, &outcome)
				toolFailed = outcome.Status == "blocked"
				text(raw)
			case task.Preannotation == nil && call.Name == nuwa.ToolName:
				raw := probe.Call(c, call.Arguments)
				var report map[string]any
				_ = json.Unmarshal(raw, &report)
				report["host_harness_version"] = harness.Version
				toolFailed = report["status"] == "failed" || report["status"] == "blocked"
				raw, _ = json.Marshal(report)
				text(raw)
			case task.Preannotation != nil && call.Name == pa.SubmitToolName:
				var result pa.Result
				if err = pa.DecodeResult(call.Arguments, &result); err == nil {
					var output json.RawMessage
					err = run.postJSON(c, "/api/daemon/tasks/"+task.ID+"/harness/preannotation/result", pa.SubmitRequest{Claim: harness.Claim{Attempt: task.Attempt, DispatchedAt: task.DispatchedAt}, Result: result}, &output)
					text(output)
				}
			case task.Preannotation == nil && isHarnessAssetTool(call.Name):
				var raw []byte
				raw, err = harnessAssetRequest(c, run, baseURL, task, env, call.Name, call.Arguments)
				text(raw)
			case task.Preannotation == nil && call.Name == "multica_request":
				var raw []byte
				raw, err = harnessBusinessRequest(c, run, baseURL, task, env, call.Arguments)
				text(raw)
			case task.Preannotation == nil && call.Name == "multica_get_role_view":
				var args map[string]json.RawMessage
				if json.Unmarshal(call.Arguments, &args) != nil || args == nil || len(args) != 0 {
					err = errors.New("role view accepts no arguments")
					break
				}
				raw, requestErr := harnessBusinessRequest(c, run, baseURL, task, env, []byte(`{"method":"GET","path":"/api/workspaces/`+task.WorkspaceID+`/ontology/role-consumer"}`))
				err = requestErr
				text(raw)
			case task.Preannotation == nil && call.Name == nuwa.ExtractionToolName:
				var raw []byte
				raw, err = harnessOntologyExtractionRequest(c, run, baseURL, task, env, call.Arguments)
				text(raw)
			case task.Preannotation == nil && call.Name == "multica_read_attachment":
				var args struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(call.Arguments, &args) != nil {
					err = errors.New("invalid attachment ID")
					break
				}
				var a harnessAttachmentData
				a, err = run.harnessAttachment(c, task, args.ID)
				if err != nil {
					break
				}
				if strings.HasPrefix(a.ContentType, "image/") {
					content = []map[string]any{{"type": "image", "mimeType": a.ContentType, "data": base64.StdEncoding.EncodeToString(a.Data)}}
				} else if inlineHarnessText(a) {
					text(a.Data)
				} else {
					err = errors.New("document exceeds inline read limit")
				}
			case task.Preannotation == nil && call.Name == "multica_download_attachment" && permissions.WriteFiles:
				var raw []byte
				raw, err = downloadHarnessAttachment(c, run, task, workDir, call.Arguments)
				text(raw)
			case task.Preannotation == nil && call.Name == "multica_upload_artifact" && taskCanUploadArtifact(task):
				var raw []byte
				raw, err = uploadHarnessArtifact(c, run, baseURL, task, env, workDir, call.Arguments)
				text(raw)
			default:
				err = errors.New("tool is unavailable for this run")
			}
			if err != nil {
				content = []map[string]any{{"type": "text", "text": harnessPlatformErrorMessage(err)}}
			}
			writePluginHookMCPResult(w, request.ID, map[string]any{"isError": err != nil || toolFailed, "content": content})
		default:
			writePluginHookMCPError(w, request.ID, -32601, "unsupported method")
		}
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	set := &pluginHookMCPSet{server: server, listener: listener, cleanup: probe.Close}
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); _ = server.Serve(listener) }()
	go func() {
		select {
		case <-ctx.Done():
			set.Close()
		case <-serverDone:
		}
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"multica": map[string]any{"type": "http", "url": "http://" + listener.Addr().String() + path}}})
	return raw, set, err
}

var errHarnessIssueUpdateBody = errors.New("issue update requires a non-empty JSON object body")

type harnessCommentParentError struct{ allowed []string }

func (e *harnessCommentParentError) Error() string {
	return "comment reply parent is outside the current task"
}

type harnessBusinessHTTPError struct {
	statusCode     int
	allowedMethods []string
}

func (e *harnessBusinessHTTPError) Error() string {
	return fmt.Sprintf("business request rejected (HTTP %d)", e.statusCode)
}

func harnessPlatformErrorMessage(err error) string {
	var parent *harnessCommentParentError
	if errors.As(err, &parent) {
		return "Multica comment reply requires body.parent_id set to a current task comment ID: " + strings.Join(parent.allowed, ", ") + ". Request was not sent; use the intended covered comment, not a historical thread root."
	}
	if errors.Is(err, errHarnessIssueUpdateBody) {
		return `Multica issue update requires a non-empty JSON object in body, for example {"body":{"status":"in_progress"}}. Request was not sent; read the issue, then submit only the intended changed fields.`
	}
	message := "Multica operation failed"
	var response *harnessBusinessHTTPError
	if errors.As(err, &response) {
		message = fmt.Sprintf("Multica API returned HTTP %d", response.statusCode)
		if response.statusCode == http.StatusMethodNotAllowed {
			message += " (method not allowed)"
			if len(response.allowedMethods) > 0 {
				message += "; allowed methods: " + strings.Join(response.allowedMethods, ", ")
			}
		}
	}
	return message + "; inspect the current business state before submitting a corrected request."
}

func harnessBusinessRequest(ctx context.Context, run *Client, base string, task Task, env map[string]string, raw []byte) ([]byte, error) {
	var input struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return nil, errors.New("invalid business request")
	}
	switch input.Method {
	case "GET", "POST", "PATCH", "PUT", "DELETE":
	default:
		return nil, errors.New("unsupported method")
	}
	if task.Ontology != nil && (input.Method != "GET" || input.Path != "/api/workspaces/"+task.WorkspaceID+"/ontology/role-consumer") {
		return nil, errors.New("raw business API disabled for ontology run")
	}
	u, err := url.Parse(input.Path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "\\") {
		return nil, errors.New("invalid business path")
	}
	allowed := false
	for _, root := range []string{"/api/issues", "/api/comments", "/api/projects", "/api/agents", "/api/skills", "/api/squads", "/api/autopilots", "/api/members", "/api/issue-statuses"} {
		allowed = allowed || u.Path == root || strings.HasPrefix(u.Path, root+"/")
	}
	ontologyRoot := "/api/workspaces/" + task.WorkspaceID + "/ontology/extractions"
	allowed = allowed || u.Path == ontologyRoot || strings.HasPrefix(u.Path, ontologyRoot+"/")
	allowed = allowed || (input.Method == http.MethodGet && u.Path == "/api/workspaces/"+task.WorkspaceID+"/ontology/role-consumer")
	if !allowed || strings.Contains(u.Path, "credential") || strings.Contains(u.Path, "webhook-connection") || strings.HasSuffix(u.Path, "/env") {
		return nil, errors.New("business endpoint unavailable")
	}
	issueID := strings.TrimPrefix(u.Path, "/api/issues/")
	if input.Method == http.MethodPut && issueID != u.Path && issueID != "" && !strings.Contains(issueID, "/") {
		var fields map[string]json.RawMessage
		if json.Unmarshal(input.Body, &fields) != nil || len(fields) == 0 {
			return nil, errHarnessIssueUpdateBody
		}
	}
	if input.Method == http.MethodPost && task.TriggerCommentID != "" && u.Path == "/api/issues/"+task.IssueID+"/comments" {
		allowed := append([]string{task.TriggerCommentID}, task.CoalescedCommentIDs...)
		var body struct {
			ParentID string `json:"parent_id"`
		}
		valid := false
		if json.Unmarshal(input.Body, &body) == nil && body.ParentID != "" {
			for _, id := range allowed {
				valid = valid || body.ParentID == id
			}
		}
		if !valid {
			return nil, &harnessCommentParentError{allowed: allowed}
		}
	}
	if task.IssueID == "" && task.QuickCreatePrompt != "" && input.Method == "POST" && u.Path == "/api/issues" {
		var body map[string]any
		if json.Unmarshal(input.Body, &body) != nil || body == nil {
			return nil, errors.New("quick-create requires an issue body")
		}
		// Preserve the product's selected fields and deterministic inbox lookup
		// through the ordinary issue API, just as the CLI create flow does.
		body["origin_type"], body["origin_id"] = "quick_create", task.ID
		for name, value := range map[string]string{"priority": task.QuickCreatePriority, "due_date": task.QuickCreateDueDate, "project_id": task.ProjectID, "parent_issue_id": task.ParentIssueID} {
			if value != "" {
				body[name] = value
			}
		}
		body["attachment_ids"] = task.QuickCreateAttachmentIDs
		if id, _ := body["assignee_id"].(string); id == "" {
			body["assignee_type"], body["assignee_id"] = "agent", task.AgentID
			if task.SquadID != "" {
				body["assignee_type"], body["assignee_id"] = "squad", task.SquadID
			}
		}
		input.Body, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, input.Method, strings.TrimRight(base, "/")+u.String(), bytes.NewReader(input.Body))
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(env["MULTICA_TOKEN"], "mat_") {
		return nil, errors.New("task-scoped credential required")
	}
	request.Header.Set("Authorization", "Bearer "+env["MULTICA_TOKEN"])
	request.Header.Set("X-Workspace-ID", task.WorkspaceID)
	request.Header.Set("Content-Type", "application/json")
	response, err := run.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	limit := int64(1 << 20)
	if task.OntologyExtractionID != "" && input.Method == http.MethodGet && u.Path == ontologyRoot+"/"+task.OntologyExtractionID {
		limit = 4 << 20
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("business response exceeds limit")
	}
	if response.StatusCode >= 300 {
		failure := &harnessBusinessHTTPError{statusCode: response.StatusCode}
		// Only known method names are exposed. API error bodies and arbitrary
		// header values may carry private content and stay out of model history.
		if response.StatusCode == http.StatusMethodNotAllowed {
			for _, value := range response.Header.Values("Allow") {
				for _, method := range strings.Split(value, ",") {
					method = strings.TrimSpace(method)
					switch method {
					case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
						failure.allowedMethods = append(failure.allowedMethods, method)
					}
				}
			}
		}
		return nil, failure
	}
	return body, nil
}
