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
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

// This MCP endpoint exposes product operations using existing authorization.
// It contains no Harness history, executor, replay or model transport.
func startTaskHarnessPlatform(ctx context.Context, task Task, run *Client, baseURL string, env map[string]string, workDir string, permissions harness.Config) (json.RawMessage, *pluginHookMCPSet, error) {
	return startTaskHarnessPlatformWithAudit(ctx, task, run, baseURL, env, workDir, permissions, nil)
}

func startTaskHarnessPlatformWithAudit(ctx context.Context, task Task, run *Client, baseURL string, env map[string]string, workDir string, permissions harness.Config, audit capabilityAuditSink) (json.RawMessage, *pluginHookMCPSet, error) {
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
	requestSchema := json.RawMessage(`{"type":"object","properties":{"method":{"type":"string","enum":["GET","POST","PATCH","PUT","DELETE"]},"path":{"type":"string"},"body":{"type":"object","additionalProperties":true,"description":"该接口的 JSON 请求体。更新工单时必填非空对象，例如 {\"status\":\"in_progress\"}；GET 请求可省略。"}},"required":["method","path"],"additionalProperties":false}`)
	attachmentSchema := json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"授权给当前任务的附件 UUID"}},"required":["id"],"additionalProperties":false}`)
	zipInspectSchema := json.RawMessage(`{"type":"object","properties":{"attachment_id":{"type":"string","description":"待只读检视的 ZIP 附件 UUID"}},"required":["attachment_id"],"additionalProperties":false}`)
	emptySchema := json.RawMessage(`{"type":"object","properties":{},"required":[],"additionalProperties":false}`)
	issuePostCommentSchema := json.RawMessage(`{"type":"object","properties":{"content":{"type":"string","description":"评论正文（Markdown）"},"parent_id":{"type":"string","description":"可选；回复当前任务触发评论时的父评论 UUID"}},"required":["content"],"additionalProperties":false}`)
	issueUpdateStatusSchema := json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["in_progress","blocked","in_review"],"description":"目标流转状态（仅允许 in_progress、blocked、in_review；最终 done 由人类成员确认）"}},"required":["status"],"additionalProperties":false}`)

	hasIssue := strings.TrimSpace(task.IssueID) != ""
	tools := []map[string]any{
		descriptor("workspace_api_request", `调用当前工作空间业务 API。仅支持相对路径 /api/issues、/api/comments、/api/projects、/api/agents、/api/skills、/api/squads、/api/autopilots、/api/members 或 /api/issue-statuses。更新工单字段（含状态）请使用 PUT /api/issues/{id} 并附带非空 body，不支持 PATCH。写操作前请先读取当前状态，切勿自动重复不确定的写请求。`, requestSchema),
		descriptor("read_attachment", "读取当前任务授权的附件内容（包括图片像素与限长文本文件）。", attachmentSchema),
		descriptor("list_workspace_members", "列出当前工作空间成员（user_id、姓名、角色），用于选择任务负责人、标注员或审核员。", emptySchema),
		descriptor("inspect_zip_attachment", "只读检视当前任务授权的 ZIP 压缩包附件目录，返回图片数量、分辨率、格式与校验摘要，不写入任何资产。", zipInspectSchema),
	}
	if hasIssue {
		tools = append(tools,
			descriptor("issue_get_current", "读取当前工单的标题、正文、状态、优先级、项目、父工单及附件列表（作用域锁定在当前工单）。", emptySchema),
			descriptor("issue_list_comments", "读取当前工单的全部评论线程列表（作用域锁定在当前工单）。", emptySchema),
			descriptor("issue_post_comment", "向当前工单发布评论或回复触发评论（作用域锁定在当前工单）。", issuePostCommentSchema),
			descriptor("issue_update_status", "更新当前工单的流转状态（仅允许流转到 in_progress、blocked 或 in_review）。", issueUpdateStatusSchema),
		)
	}
	tools = append(tools, harnessAssetTools()...)
	claim := harness.Claim{Attempt: task.Attempt, DispatchedAt: task.DispatchedAt}
	annotationBase := "/api/daemon/tasks/" + task.ID + "/harness/"

	// Universal read-only platform tools (and current-issue tools for issue-bound runs)
	// are automatically exposed via EffectiveBuiltinToolNamesForTask(hasIssue).
	if task.CapabilityPolicy != nil && task.CapabilityPolicy.IsStrict() {
		effective := task.CapabilityPolicy.EffectiveBuiltinToolNamesForTask(hasIssue)
		allowed := make(map[string]bool, len(effective))
		for _, t := range effective {
			allowed[t] = true
		}
		filtered := tools[:0:0]
		for _, t := range tools {
			if name, _ := t["name"].(string); allowed[name] {
				filtered = append(filtered, t)
			}
		}
		tools = filtered
		catalog := annotationToolCatalogForSnap(task.CapabilityPolicy, annotationBase, claim)
		tools = append(tools, catalog...)
	} else {
		if permissions.WriteFiles {
			tools = append(tools, descriptor("download_attachment", "将当前任务授权的附件原始字节保存到工作目录相对路径（下载不等同于已检视内容）。", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"path":{"type":"string"}},"required":["id","path"],"additionalProperties":false}`)))
		}
		if taskCanUploadArtifact(task) {
			tools = append(tools, descriptor("upload_artifact", "上传工作目录中的本地文件到当前工单或会话，服务端确认后返回附件 ID 与访问链接。切勿重复不确定的上传。", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)))
		}
	}
	// Pre-compile JSON Schema validators, canonical schema digests, and per-tool
	// call counters for built-in MCP tools when running under a strict capability policy.
	strictPolicyMode := task.CapabilityPolicy != nil && task.CapabilityPolicy.IsStrict()
	builtinSchemas := make(map[string]*remotemcp.CompiledToolSchema, len(tools))
	builtinDigests := make(map[string]string, len(tools))
	builtinCallCounts := make(map[string]*atomic.Int64, len(tools))
	var totalBuiltinCalls atomic.Int64
	if strictPolicyMode {
		for _, t := range tools {
			name, _ := t["name"].(string)
			if name == "" {
				continue
			}
			rawSchema, mErr := json.Marshal(t["inputSchema"])
			if mErr == nil {
				builtinDigests[name] = remotemcp.DigestBytes(rawSchema)
				if compiled, cErr := remotemcp.CompileToolSchema(rawSchema); cErr == nil {
					builtinSchemas[name] = compiled
				}
			}
			builtinCallCounts[name] = &atomic.Int64{}
		}
	}
	emitBuiltinAudit := func(toolName, argsSHA, argsPreview, status, errorCode string, started time.Time) {
		if audit == nil || !strictPolicyMode || toolName == "" {
			return
		}
		audit.Record(capabilityAuditEvent{
			ServerName:       agentpolicy.BuiltinMCPServerName,
			ToolName:         toolName,
			SchemaDigest:     builtinDigests[toolName],
			ArgumentsSHA256:  argsSHA,
			ArgumentsPreview: argsPreview,
			Status:           status,
			ErrorCode:        errorCode,
			DurationMs:       int32(time.Since(started).Milliseconds()),
		})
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
			writePluginHookMCPResult(w, request.ID, map[string]any{"protocolVersion": pluginHookMCPProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": agentpolicy.BuiltinMCPServerName, "version": "1"}})
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			writePluginHookMCPResult(w, request.ID, map[string]any{"tools": tools})
		case "tools/call":
			started := time.Now()
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(request.Params, &call) != nil {
				writePluginHookMCPError(w, request.ID, -32602, "invalid tool call")
				return
			}
			timeout := 60 * time.Second
			c, done := context.WithTimeout(r.Context(), timeout)
			defer done()
			var content []map[string]any
			var err error
			var operationError string
			text := func(raw []byte) { content = []map[string]any{{"type": "text", "text": string(raw)}} }
			strictPolicy := strictPolicyMode
			toolPermitted := !strictPolicy || task.CapabilityPolicy.AllowsToolForTask(call.Name, hasIssue)
			argsSHA, argsPreview := "", ""
			if strictPolicy {
				argsSHA, argsPreview = remotemcp.RedactAndPreviewArguments(call.Arguments)
				if !toolPermitted {
					emitBuiltinAudit(call.Name, argsSHA, argsPreview, "denied_policy", "tool_forbidden_by_policy", started)
					text([]byte("tool is forbidden by agent capability policy"))
					writePluginHookMCPResult(w, request.ID, map[string]any{"isError": true, "content": content})
					return
				}
				if totalBuiltinCalls.Add(1) > remoteMCPMaxCalls {
					emitBuiltinAudit(call.Name, argsSHA, argsPreview, "denied_limit", "task_max_calls_exceeded", started)
					writePluginHookMCPError(w, request.ID, -32002, "built-in MCP task call limit exceeded")
					return
				}
				if validator := builtinSchemas[call.Name]; validator != nil {
					if valErr := validator.ValidateArguments(call.Arguments); valErr != nil {
						emitBuiltinAudit(call.Name, argsSHA, argsPreview, "denied_schema", "arguments_schema_invalid", started)
						writePluginHookMCPError(w, request.ID, -32602, fmt.Sprintf("tool %q arguments failed schema validation: %v", call.Name, valErr))
						return
					}
				}
				if maxCalls := task.CapabilityPolicy.BuiltinToolMaxCalls(call.Name); maxCalls > 0 {
					if counter := builtinCallCounts[call.Name]; counter != nil && counter.Add(1) > int64(maxCalls) {
						emitBuiltinAudit(call.Name, argsSHA, argsPreview, "denied_limit", "tool_max_calls_exceeded", started)
						writePluginHookMCPError(w, request.ID, -32002, fmt.Sprintf("built-in tool %q exceeded max_calls (%d)", call.Name, maxCalls))
						return
					}
				}
			}
			switch {
			case !toolPermitted:
				err = errors.New("tool is forbidden by agent capability policy")
			case call.Name == "annotation_read_image":
				var args struct {
					TaskID string `json:"task_id"`
					ItemID string `json:"item_id"`
				}
				if json.Unmarshal(call.Arguments, &args) != nil {
					err = errors.New("invalid annotation image arguments")
					break
				}
				var img struct {
					Filename    string `json:"filename"`
					ContentType string `json:"content_type"`
					Width       int    `json:"width"`
					Height      int    `json:"height"`
					DataBase64  string `json:"data_base64"`
				}
				err = run.postJSON(c, annotationBase+"annotation/image", map[string]any{"claim": claim, "task_id": args.TaskID, "item_id": args.ItemID}, &img)
				if err == nil {
					content = []map[string]any{
						{"type": "text", "text": fmt.Sprintf("Image %s (%dx%d, %s)", img.Filename, img.Width, img.Height, img.ContentType)},
						{"type": "image", "mimeType": img.ContentType, "data": img.DataBase64},
					}
				}
			case isAnnotationDomainTool(call.Name):
				var response json.RawMessage
				err = run.postJSON(c, annotationBase+"annotation", map[string]any{"claim": claim, "tool": call.Name, "arguments": call.Arguments}, &response)
				var requestErr *requestError
				if errors.As(err, &requestErr) {
					var body struct {
						Error string `json:"error"`
					}
					if json.Unmarshal([]byte(requestErr.Body), &body) == nil {
						operationError = body.Error
					}
				}
				text(response)
			case call.Name == "inspect_zip_attachment" || call.Name == "multica_inspect_zip_attachment":
				var args struct {
					AttachmentID string `json:"attachment_id"`
				}
				if json.Unmarshal(call.Arguments, &args) != nil {
					err = errors.New("invalid attachment_id")
					break
				}
				var response json.RawMessage
				err = run.postJSON(c, annotationBase+"zip-inspect", map[string]any{"claim": claim, "attachment_id": args.AttachmentID}, &response)
				text(response)
			case call.Name == "issue_get_current" && hasIssue:
				var raw []byte
				raw, err = harnessCurrentIssueGet(c, run, baseURL, task, env)
				text(raw)
			case call.Name == "issue_list_comments" && hasIssue:
				var raw []byte
				raw, err = harnessCurrentIssueListComments(c, run, baseURL, task, env)
				text(raw)
			case call.Name == "issue_post_comment" && hasIssue:
				var raw []byte
				raw, err = harnessCurrentIssuePostComment(c, run, baseURL, task, env, call.Arguments)
				text(raw)
			case call.Name == "issue_update_status" && hasIssue:
				var raw []byte
				raw, err = harnessCurrentIssueUpdateStatus(c, run, baseURL, task, env, call.Arguments)
				text(raw)
			case call.Name == "list_workspace_members" || call.Name == "multica_list_members":
				var raw []byte
				raw, err = harnessListMembersRequest(c, run, baseURL, task, env)
				text(raw)
			case isHarnessAssetTool(call.Name):
				var raw []byte
				raw, err = harnessAssetRequest(c, run, baseURL, task, env, call.Name, call.Arguments)
				text(raw)
			case !strictPolicy && (call.Name == "workspace_api_request" || call.Name == "multica_request"):
				var raw []byte
				raw, err = harnessBusinessRequest(c, run, baseURL, task, env, call.Arguments)
				text(raw)
			case call.Name == "read_attachment" || call.Name == "multica_read_attachment":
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
			case !strictPolicy && (call.Name == "download_attachment" || call.Name == "multica_download_attachment") && permissions.WriteFiles:
				var raw []byte
				raw, err = downloadHarnessAttachment(c, run, task, workDir, call.Arguments)
				text(raw)
			case !strictPolicy && (call.Name == "upload_artifact" || call.Name == "multica_upload_artifact") && taskCanUploadArtifact(task):
				var raw []byte
				raw, err = uploadHarnessArtifact(c, run, baseURL, task, env, workDir, call.Arguments)
				text(raw)
			default:
				err = errors.New("tool is unavailable for this run")
			}
			if err != nil {
				if operationError == "" {
					operationError = harnessPlatformErrorMessage(err)
				}
				if strictPolicy {
					status := "upstream_error"
					errCode := "tool_execution_error"
					var reqErr *requestError
					if errors.As(err, &reqErr) {
						errCode = fmt.Sprintf("http_%d", reqErr.StatusCode)
						if reqErr.StatusCode == http.StatusForbidden {
							status = "denied_claim"
						}
					}
					emitBuiltinAudit(call.Name, argsSHA, argsPreview, status, errCode, started)
				}
				text([]byte(operationError))
			} else if strictPolicy {
				emitBuiltinAudit(call.Name, argsSHA, argsPreview, "allowed", "", started)
			}
			writePluginHookMCPResult(w, request.ID, map[string]any{"isError": err != nil, "content": content})
		default:
			writePluginHookMCPError(w, request.ID, -32601, "unsupported method")
		}
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	set := &pluginHookMCPSet{server: server, listener: listener}
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); _ = server.Serve(listener) }()
	go func() {
		select {
		case <-ctx.Done():
			set.Close()
		case <-serverDone:
		}
	}()
	serverConfig := map[string]any{"type": "http", "url": "http://" + listener.Addr().String() + path}
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{agentpolicy.BuiltinMCPServerName: serverConfig}})
	return raw, set, err
}

func annotationToolCatalogForSnap(snap *agentpolicy.Snapshot, base string, claim harness.Claim) []map[string]any {
	effectiveBuiltins := snap.EffectiveBuiltinToolNames()
	out := make([]map[string]any, 0, len(snap.Policy.AllowedTools))
	for _, t := range builtinAnnotationToolsCatalog(base, claim) {
		if slices.Contains(effectiveBuiltins, t.Name) {
			out = append(out, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema})
		}
	}
	return out
}

func isAnnotationDomainTool(name string) bool {
	return strings.HasPrefix(name, "annotation_")
}

func builtinAnnotationToolsCatalog(annotationBase string, _ harness.Claim) []agentpolicy.ToolDescriptor {
	_ = annotationBase
	schema := func(props map[string]any, req []string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false})
		return raw
	}
	return []agentpolicy.ToolDescriptor{
		{Name: "annotation_get_spec", Description: "Read the label specification and image summary for a dataset asset version.", ReadOnly: true, InputSchema: schema(map[string]any{"asset_id": map[string]any{"type": "string"}, "version_id": map[string]any{"type": "string"}}, []string{"asset_id", "version_id"})},
		{Name: "annotation_list_tasks", Description: "List built-in annotation tasks.", ReadOnly: true, InputSchema: schema(map[string]any{"version_id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}}, []string{})},
		{Name: "annotation_get_task", Description: "Read one annotation task with its items and review status.", ReadOnly: true, InputSchema: schema(map[string]any{"task_id": map[string]any{"type": "string"}}, []string{"task_id"})},
		{Name: "annotation_read_image", Description: "Read pixel data for one image in an annotation task.", ReadOnly: true, InputSchema: schema(map[string]any{"task_id": map[string]any{"type": "string"}, "item_id": map[string]any{"type": "string"}}, []string{"task_id", "item_id"})},
		{Name: "annotation_propose_asset_import", Description: "发起将 ZIP 压缩包导入为平台数据集资产的人工确认提案，需等待人类成员在确认卡上确认后解包入库。", InputSchema: schema(map[string]any{
			"attachment_id": map[string]any{"type": "string"},
			"name":          map[string]any{"type": "string"},
			"version_label": map[string]any{"type": "string"},
			"project_id":    map[string]any{"type": "string"},
			"auto_publish":  map[string]any{"type": "boolean"},
		}, []string{"attachment_id", "name"})},
		{Name: "annotation_propose_task", Description: "Propose a human-confirmed built-in annotation task for a published verified dataset version. Supports bbox, polygon, and mask geometry types and labels with id/name/color.", InputSchema: schema(map[string]any{
			"asset_id":       map[string]any{"type": "string"},
			"version_id":     map[string]any{"type": "string"},
			"title":          map[string]any{"type": "string"},
			"annotator_id":   map[string]any{"type": "string"},
			"reviewer_id":    map[string]any{"type": "string"},
			"instructions":   map[string]any{"type": "string"},
			"geometry_types": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"allow_empty":    map[string]any{"type": "boolean"},
			"labels": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":          map[string]any{"type": "string"},
						"name":        map[string]any{"type": "string"},
						"color":       map[string]any{"type": "string"},
						"hotkey":      map[string]any{"type": "string"},
						"description": map[string]any{"type": "string"},
					},
					"required": []string{"id", "name", "color"},
				},
			},
			"file_ids":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"operation_id": map[string]any{"type": "string"},
		}, []string{"asset_id", "version_id", "title", "annotator_id", "reviewer_id"})},
		{Name: "annotation_save_ai_draft", Description: "Save AI preannotation drafts (bbox/polygon/mask) for one image. Never overwrites human decisions.", InputSchema: schema(map[string]any{
			"task_id": map[string]any{"type": "string"},
			"item_id": map[string]any{"type": "string"},
			"marks":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			"note":    map[string]any{"type": "string"},
		}, []string{"task_id", "item_id", "marks"})},
	}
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
		return "回复当前工单评论时，parent_id 必须为当前任务覆盖的评论 ID：" + strings.Join(parent.allowed, ", ") + "。请求未发送，请使用目标评论 ID 而非历史主贴 ID。"
	}
	if errors.Is(err, errHarnessIssueUpdateBody) {
		return `更新工单时请求体必须为非空 JSON 对象，例如 {"body":{"status":"in_progress"}}。请求未发送，请先读取工单再提交目标变更字段。`
	}
	message := "平台操作执行失败"
	var response *harnessBusinessHTTPError
	if errors.As(err, &response) {
		message = fmt.Sprintf("平台接口返回 HTTP %d", response.statusCode)
		if response.statusCode == http.StatusMethodNotAllowed {
			message += "（不支持的请求方法）"
			if len(response.allowedMethods) > 0 {
				message += "；允许的方法：" + strings.Join(response.allowedMethods, ", ")
			}
		}
	}
	return message + "；请先检查当前业务状态后再提交修正后的请求。"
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
	u, err := url.Parse(input.Path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "\\") {
		return nil, errors.New("invalid business path")
	}
	allowed := false
	for _, root := range []string{"/api/issues", "/api/comments", "/api/projects", "/api/agents", "/api/skills", "/api/squads", "/api/autopilots", "/api/members", "/api/issue-statuses"} {
		allowed = allowed || u.Path == root || strings.HasPrefix(u.Path, root+"/")
	}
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
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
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

func harnessListMembersRequest(ctx context.Context, run *Client, base string, task Task, env map[string]string) ([]byte, error) {
	if !strings.HasPrefix(env["MULTICA_TOKEN"], "mat_") {
		return nil, errors.New("task-scoped credential required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/api/members", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+env["MULTICA_TOKEN"])
	req.Header.Set("X-Workspace-ID", task.WorkspaceID)
	resp, err := run.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("members response exceeds limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &harnessBusinessHTTPError{statusCode: resp.StatusCode}
	}
	var rawMembers []struct {
		UserID string `json:"user_id"`
		Name   string `json:"name"`
		Role   string `json:"role"`
	}
	if err := json.Unmarshal(body, &rawMembers); err != nil {
		return nil, errors.New("invalid members response")
	}
	return json.Marshal(map[string]any{"members": rawMembers})
}

func harnessCurrentIssueGet(ctx context.Context, run *Client, base string, task Task, env map[string]string) ([]byte, error) {
	if strings.TrimSpace(task.IssueID) == "" {
		return nil, errors.New("current task has no assigned issue")
	}
	payload, _ := json.Marshal(map[string]any{
		"method": http.MethodGet,
		"path":   "/api/issues/" + url.PathEscape(task.IssueID),
	})
	return harnessBusinessRequest(ctx, run, base, task, env, payload)
}

func harnessCurrentIssueListComments(ctx context.Context, run *Client, base string, task Task, env map[string]string) ([]byte, error) {
	if strings.TrimSpace(task.IssueID) == "" {
		return nil, errors.New("current task has no assigned issue")
	}
	payload, _ := json.Marshal(map[string]any{
		"method": http.MethodGet,
		"path":   "/api/issues/" + url.PathEscape(task.IssueID) + "/comments",
	})
	return harnessBusinessRequest(ctx, run, base, task, env, payload)
}

func harnessCurrentIssuePostComment(ctx context.Context, run *Client, base string, task Task, env map[string]string, rawArgs []byte) ([]byte, error) {
	if strings.TrimSpace(task.IssueID) == "" {
		return nil, errors.New("current task has no assigned issue")
	}
	var args struct {
		Content  string `json:"content"`
		ParentID string `json:"parent_id"`
	}
	if json.Unmarshal(rawArgs, &args) != nil || strings.TrimSpace(args.Content) == "" {
		return nil, errors.New("comment content is required")
	}
	body := map[string]any{"content": args.Content}
	if pid := strings.TrimSpace(args.ParentID); pid != "" {
		body["parent_id"] = pid
	} else if task.TriggerCommentID != "" {
		body["parent_id"] = task.TriggerCommentID
	}
	payload, _ := json.Marshal(map[string]any{
		"method": http.MethodPost,
		"path":   "/api/issues/" + url.PathEscape(task.IssueID) + "/comments",
		"body":   body,
	})
	return harnessBusinessRequest(ctx, run, base, task, env, payload)
}

func harnessCurrentIssueUpdateStatus(ctx context.Context, run *Client, base string, task Task, env map[string]string, rawArgs []byte) ([]byte, error) {
	if strings.TrimSpace(task.IssueID) == "" {
		return nil, errors.New("current task has no assigned issue")
	}
	var args struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(rawArgs, &args) != nil || !agentpolicy.IsStrictAllowedIssueStatus(args.Status) {
		return nil, fmt.Errorf("status must be one of: %s", strings.Join(agentpolicy.StrictAllowedIssueStatuses, ", "))
	}
	payload, _ := json.Marshal(map[string]any{
		"method": http.MethodPut,
		"path":   "/api/issues/" + url.PathEscape(task.IssueID),
		"body":   map[string]any{"status": strings.TrimSpace(args.Status)},
	})
	return harnessBusinessRequest(ctx, run, base, task, env, payload)
}
