// Package mcptools implements a standalone, stateless Streamable HTTP MCP server
// exposing domain capability suites (/mcp/annotation, /mcp/assets and /mcp/training) backed
// strictly by main backend REST APIs with zero direct database dependencies.
package mcptools

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	HeaderTaskDaemonToken = "X-Task-Daemon-Token"
	HeaderTaskAgentToken  = "X-Task-Agent-Token"
	HeaderTaskID          = "X-Task-ID"
	HeaderTaskAttempt     = "X-Task-Attempt"
	HeaderTaskDispatched  = "X-Task-Dispatched-At"
	HeaderWorkspaceID     = "X-Workspace-ID"
	HeaderWorkspaceSlug   = "X-Workspace-Slug"

	maxMCPRequestBytes  = 1 << 20
	maxBackendRespBytes = 4 << 20
)

// Config configures the standalone MCP tools HTTP handler.
type Config struct {
	BackendBaseURL string
	SharedSecret   string
	HTTPClient     *http.Client
}

// ToolDefinition describes one MCP tool with canonical Chinese metadata and JSON Schema.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Annotations map[string]any `json:"annotations,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Server serves /healthz and the domain MCP capability suites.
type Server struct {
	backendBaseURL string
	sharedSecret   string
	client         *http.Client
	mux            *http.ServeMux
}

// NewServer constructs a stateless Streamable HTTP MCP handler.
func NewServer(cfg Config) *Server {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	s := &Server{
		backendBaseURL: strings.TrimRight(strings.TrimSpace(cfg.BackendBaseURL), "/"),
		sharedSecret:   strings.TrimSpace(cfg.SharedSecret),
		client:         httpClient,
		mux:            http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("POST /mcp/annotation", s.handleSuite("data-annotation", AnnotationTools(), s.callAnnotationTool))
	s.mux.HandleFunc("POST /mcp/assets", s.handleSuite("asset-catalog", AssetTools(), s.callAssetTool))
	s.mux.HandleFunc("POST /mcp/data-processing", s.handleSuite("data-processing", DataProcessingTools(), s.callDataProcessingTool))
	s.mux.HandleFunc("POST /mcp/training", s.handleSuite("training", TrainingTools(), s.callTrainingTool))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// AnnotationTools returns the 7 Chinese-described 2D data annotation tools.
func AnnotationTools() []ToolDefinition {
	strProp := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	boolProp := func(desc string) map[string]any {
		return map[string]any{"type": "boolean", "description": desc}
	}
	objSchema := func(props map[string]any, required []string) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             required,
			"additionalProperties": false,
		}
	}
	return []ToolDefinition{
		{
			Name:        "annotation_get_spec",
			Description: "读取指定数据集资产版本的标注规范、标签定义及可标注图像统计信息。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"asset_id":   strProp("数据集资产 UUID"),
				"version_id": strProp("数据集资产版本 UUID"),
			}, []string{"asset_id", "version_id"}),
		},
		{
			Name:        "annotation_list_tasks",
			Description: "查询当前工作空间内的 2D 数据标注任务列表，支持按数据集版本或任务状态筛选。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"version_id": strProp("可选：按数据集资产版本 UUID 筛选"),
				"status":     strProp("可选：按标注任务状态筛选（如 pending、in_progress、in_review、approved）"),
			}, []string{}),
		},
		{
			Name:        "annotation_get_task",
			Description: "读取单个标注任务的详细信息、任务图像条目列表与审核状态。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"task_id": strProp("标注任务 UUID"),
			}, []string{"task_id"}),
		},
		{
			Name:        "annotation_read_image",
			Description: "读取标注任务中指定图像条目的像素内容，供视觉理解与 AI 预标注分析使用。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"task_id": strProp("标注任务 UUID"),
				"item_id": strProp("标注任务图像条目 UUID"),
			}, []string{"task_id", "item_id"}),
		},
		{
			Name:        "annotation_propose_asset_import",
			Description: "发起需人工确认的 ZIP 附件导入提案；成员在对话卡片中确认后，系统将解包并校验图片登记为托管数据集资产。",
			InputSchema: objSchema(map[string]any{
				"attachment_id": strProp("待导入的 ZIP 附件 UUID"),
				"name":          strProp("目标数据集资产名称"),
				"version_label": strProp("可选：初始版本标签（如 v1）"),
				"project_id":    strProp("可选：关联项目 UUID"),
				"auto_publish":  boolProp("可选：导入校验完成后是否自动发布版本"),
			}, []string{"attachment_id", "name"}),
		},
		{
			Name:        "annotation_propose_task",
			Description: "针对已发布且校验通过的数据集版本发起需人工确认的 2D 标注任务提案，支持矩形框（bbox）、多边形（polygon）和分割掩码（mask）。",
			InputSchema: objSchema(map[string]any{
				"asset_id":     strProp("数据集资产 UUID"),
				"version_id":   strProp("已发布且校验通过的数据集版本 UUID"),
				"title":        strProp("标注任务标题"),
				"annotator_id": strProp("标注员成员 UUID"),
				"reviewer_id":  strProp("审核员成员 UUID"),
				"instructions": strProp("可选：标注规范与操作说明"),
				"geometry_types": map[string]any{
					"type":        "array",
					"description": "可选：允许的 2D 标注几何类型列表（bbox、polygon、mask）",
					"items":       map[string]any{"type": "string"},
				},
				"allow_empty": boolProp("可选：是否允许将无目标图像标记为空标注后提交审核"),
				"labels": map[string]any{
					"type":        "array",
					"description": "可选：标签类别定义列表（每项包含 id、name、color）",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":          strProp("标签唯一标识"),
							"name":        strProp("标签显示名称"),
							"color":       strProp("标签十六进制颜色（如 #ef4444）"),
							"hotkey":      strProp("可选：快捷键"),
							"description": strProp("可选：标签判定说明"),
						},
						"required": []string{"id", "name", "color"},
					},
				},
				"file_ids": map[string]any{
					"type":        "array",
					"description": "可选：限定纳入该任务的图像文件 UUID 列表",
					"items":       map[string]any{"type": "string"},
				},
				"operation_id": strProp("可选：幂等操作 ID，用于防止重复创建提案"),
			}, []string{"asset_id", "version_id", "title", "annotator_id", "reviewer_id"}),
		},
		{
			Name:        "annotation_save_ai_draft",
			Description: "为标注任务中的指定图像保存 AI 预标注草稿（支持 bbox、polygon、mask），不会覆盖人工已提交或已审核结果。",
			InputSchema: objSchema(map[string]any{
				"task_id": strProp("标注任务 UUID"),
				"item_id": strProp("标注任务图像条目 UUID"),
				"marks": map[string]any{
					"type":        "array",
					"description": "AI 预标注图形列表",
					"items":       map[string]any{"type": "object"},
				},
				"note": strProp("可选：预标注说明或置信度备注"),
			}, []string{"task_id", "item_id", "marks"}),
		},
		{
			Name:        "annotation_find_matching_models",
			Description: "检索当前工作空间内与指定标注任务标签及几何类型兼容的已发布校验模型版本，按评估指标（如 mAP50_95、mAP50、F1）从高到低排序并推荐最优模型。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"task_id":        strProp("标注任务 UUID"),
				"metric_key":     strProp("可选：优先排序的评估指标键名（默认按 mAP50_95 -> mAP50 -> F1 顺序）"),
				"allow_superset": boolProp("可选：是否允许包含任务全部标签的超集模型参与候选（默认 true，且完全一致优先于超集）"),
			}, []string{"task_id"}),
		},
		{
			Name:        "annotation_propose_model_preannotate",
			Description: "发起需人工确认的模型批量推理预标注提案：自动加载标签一致且评估结果最优的平台模型（或用户指定的特定模型版本）对任务图像执行批量推理，结果仅写入 AI 草稿层（ai_draft），绝不覆盖人工标注。",
			InputSchema: objSchema(map[string]any{
				"task_id": strProp("目标标注任务 UUID"),
				"params": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"selection_mode":              strProp("选模模式：best_matching（自动选择标签一致且评估最优模型）或 explicit（指定具体模型）"),
						"model_asset_id":              strProp("selection_mode=explicit 时指定的模型资产 UUID"),
						"model_version_id":            strProp("可选：指定的具体模型版本 UUID"),
						"metric_key":                  strProp("可选：优先评估指标键名"),
						"allow_superset":              boolProp("可选：是否允许超集标签模型（默认 true）"),
						"allow_partial_labels":        boolProp("可选：显式指定模型时是否允许仅覆盖部分任务标签"),
						"label_mapping":               map[string]any{"type": "object", "description": "可选：模型类别名到标注任务标签 ID 的显式映射"},
						"confidence_threshold":        map[string]any{"type": "number", "description": "置信度阈值（默认 0.25）"},
						"iou_threshold":               map[string]any{"type": "number", "description": "NMS IoU 阈值（默认 0.45）"},
						"max_detections":              map[string]any{"type": "integer", "description": "单图最大检测数（默认 100）"},
						"scope":                       strProp("推理范围：unannotated_only | all_without_human_marks | specific_items"),
						"overwrite_existing_ai_draft": boolProp("是否覆盖已有 AI 草稿（默认 false）"),
					},
				},
				"title":        strProp("可选：提案标题"),
				"operation_id": strProp("可选：幂等操作 ID"),
			}, []string{"task_id"}),
		},
	}
}

// AssetTools returns the 4 Chinese-described read-only asset catalog tools (no multica prefix).
func AssetTools() []ToolDefinition {
	strProp := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	limitProp := map[string]any{
		"type":        "integer",
		"description": "分页返回条数上限（1-100，默认 20）",
		"minimum":     1,
		"maximum":     100,
		"default":     20,
	}
	objSchema := func(props map[string]any, required []string) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             required,
			"additionalProperties": false,
		}
	}
	return []ToolDefinition{
		{
			Name:        "asset_search",
			Description: "搜索当前工作空间的共享数据集与模型资产目录（默认仅返回已发布且未归档资产），返回发布状态、校验状态、人工审核状态、匹配版本及页面链接，不下载源文件内容。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"search":       strProp("可选：按名称或关键字搜索"),
				"kind":         strProp("可选：资产类型（dataset 或 model）"),
				"publication":  strProp("可选：发布状态筛选（published、draft、all、archived）"),
				"format":       strProp("可选：数据集或模型格式筛选"),
				"framework":    strProp("可选：训练框架筛选"),
				"task_type":    strProp("可选：任务类型筛选"),
				"verification": strProp("可选：校验状态筛选（pending、verified、failed）"),
				"review":       strProp("可选：人工审核状态筛选（unknown、pending、approved、rejected）"),
				"project_id":   strProp("可选：按项目 UUID 筛选"),
				"tag":          strProp("可选：按标签筛选"),
				"sort":         strProp("可选：排序方式（updated_desc 或 name_asc）"),
				"cursor":       strProp("可选：下一页分页游标"),
				"limit":        limitProp,
			}, []string{}),
		},
		{
			Name:        "asset_get",
			Description: "读取单个资产及其指定版本的声明详情、校验状态、人工审核状态与托管存储位置信息（不下载源文件内容）。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"asset_id":   strProp("资产 UUID"),
				"version_id": strProp("可选：指定读取的资产版本 UUID"),
			}, []string{"asset_id"}),
		},
		{
			Name:        "asset_list_versions",
			Description: "分页列出指定资产的历史版本声明列表与页面链接（已发布版本声明不可变）。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"asset_id": strProp("资产 UUID"),
				"cursor":   strProp("可选：下一页分页游标"),
				"limit":    limitProp,
			}, []string{"asset_id"}),
		},
		{
			Name:        "asset_get_lineage",
			Description: "分页查询指定资产直接声明的上游来源版本血缘关系（仅代表登记的来源声明）。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"asset_id": strProp("资产 UUID"),
				"cursor":   strProp("可选：下一页分页游标"),
				"limit":    limitProp,
			}, []string{"asset_id"}),
		},
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type toolCallHandler func(ctx context.Context, r *http.Request, name string, args json.RawMessage) ([]map[string]any, error)

func (s *Server) checkSharedSecret(r *http.Request) bool {
	if s.sharedSecret == "" {
		return true
	}
	if secret := strings.TrimSpace(r.Header.Get("X-MCP-Tools-Secret")); secret != "" {
		return subtle.ConstantTimeCompare([]byte(secret), []byte(s.sharedSecret)) == 1
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		token := strings.TrimSpace(auth[len("bearer "):])
		return subtle.ConstantTimeCompare([]byte(token), []byte(s.sharedSecret)) == 1
	}
	return false
}

func (s *Server) handleSuite(serverName string, tools []ToolDefinition, caller toolCallHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.checkSharedSecret(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxMCPRequestBytes+1))
		if err != nil || len(raw) > maxMCPRequestBytes {
			writeRPCError(w, nil, -32600, "请求体无效或超出大小限制")
			return
		}
		var req rpcRequest
		if err := json.Unmarshal(raw, &req); err != nil || req.JSONRPC != "2.0" {
			writeRPCError(w, req.ID, -32600, "无效的 JSON-RPC 2.0 请求")
			return
		}
		switch req.Method {
		case "initialize":
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &params)
			supported := remotemcp.SupportedProtocolVersions()
			negotiated := supported[0]
			if slices.Contains(supported, params.ProtocolVersion) {
				negotiated = params.ProtocolVersion
			}
			writeRPCResult(w, req.ID, map[string]any{
				"protocolVersion": negotiated,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{
					"name":    serverName,
					"version": "1.0.0",
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "ping":
			writeRPCResult(w, req.ID, map[string]any{})
		case "tools/list":
			writeRPCResult(w, req.ID, map[string]any{"tools": tools})
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
				writeRPCError(w, req.ID, -32602, "tools/call 参数无效")
				return
			}
			args := params.Arguments
			if len(bytes.TrimSpace(args)) == 0 {
				args = json.RawMessage(`{}`)
			}
			content, callErr := caller(r.Context(), r, params.Name, args)
			if callErr != nil {
				writeRPCResult(w, req.ID, map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": callErr.Error()}},
				})
				return
			}
			writeRPCResult(w, req.ID, map[string]any{
				"isError": false,
				"content": content,
			})
		default:
			writeRPCError(w, req.ID, -32601, "不支持的 MCP 方法: "+req.Method)
		}
	}
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) callAnnotationTool(ctx context.Context, r *http.Request, name string, args json.RawMessage) ([]map[string]any, error) {
	if s.backendBaseURL == "" {
		return nil, errors.New("未配置后端服务地址 BACKEND_BASE_URL")
	}
	taskID := strings.TrimSpace(r.Header.Get(HeaderTaskID))
	attemptStr := strings.TrimSpace(r.Header.Get(HeaderTaskAttempt))
	dispatchedAt := strings.TrimSpace(r.Header.Get(HeaderTaskDispatched))
	daemonToken := strings.TrimSpace(r.Header.Get(HeaderTaskDaemonToken))
	if daemonToken == "" && s.sharedSecret == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			daemonToken = strings.TrimSpace(auth[len("bearer "):])
		}
	}
	if _, err := util.ParseUUID(taskID); err != nil || daemonToken == "" || dispatchedAt == "" {
		return nil, errors.New("缺少有效的任务执行上下文凭据，无法调用数据标注服务")
	}
	attempt, err := strconv.Atoi(attemptStr)
	if err != nil || attempt <= 0 {
		return nil, errors.New("无效的任务重试序号")
	}
	claim := map[string]any{
		"attempt":       attempt,
		"dispatched_at": dispatchedAt,
	}

	if name == "annotation_read_image" {
		var parsed struct {
			TaskID string `json:"task_id"`
			ItemID string `json:"item_id"`
		}
		if json.Unmarshal(args, &parsed) != nil || parsed.TaskID == "" || parsed.ItemID == "" {
			return nil, errors.New("annotation_read_image 缺少必需参数 task_id 或 item_id")
		}
		body, status, err := s.postBackendJSON(ctx,
			s.backendBaseURL+"/api/daemon/tasks/"+url.PathEscape(taskID)+"/harness/annotation/image",
			daemonToken,
			map[string]any{"claim": claim, "task_id": parsed.TaskID, "item_id": parsed.ItemID},
		)
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, errors.New(extractBackendError(body, status))
		}
		var img struct {
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			Width       int    `json:"width"`
			Height      int    `json:"height"`
			DataBase64  string `json:"data_base64"`
		}
		if err := json.Unmarshal(body, &img); err != nil || img.DataBase64 == "" {
			return nil, errors.New("标注图像响应解析失败")
		}
		return []map[string]any{
			{"type": "text", "text": fmt.Sprintf("图像 %s（%dx%d，%s）", img.Filename, img.Width, img.Height, img.ContentType)},
			{"type": "image", "mimeType": img.ContentType, "data": img.DataBase64},
		}, nil
	}

	validTool := false
	for _, t := range AnnotationTools() {
		if t.Name == name {
			validTool = true
			break
		}
	}
	if !validTool {
		return nil, fmt.Errorf("未知的标注工具: %s", name)
	}
	body, status, err := s.postBackendJSON(ctx,
		s.backendBaseURL+"/api/daemon/tasks/"+url.PathEscape(taskID)+"/harness/annotation",
		daemonToken,
		map[string]any{"claim": claim, "tool": name, "arguments": json.RawMessage(args)},
	)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, errors.New(extractBackendError(body, status))
	}
	return []map[string]any{{"type": "text", "text": string(body)}}, nil
}

func (s *Server) callAssetTool(ctx context.Context, r *http.Request, name string, args json.RawMessage) ([]map[string]any, error) {
	if s.backendBaseURL == "" {
		return nil, errors.New("未配置后端服务地址 BACKEND_BASE_URL")
	}
	wsID := strings.TrimSpace(r.Header.Get(HeaderWorkspaceID))
	wsSlug := strings.TrimSpace(r.Header.Get(HeaderWorkspaceSlug))
	agentToken := strings.TrimSpace(r.Header.Get(HeaderTaskAgentToken))
	if agentToken == "" && s.sharedSecret == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			agentToken = strings.TrimSpace(auth[len("bearer "):])
		}
	}
	if _, err := util.ParseUUID(wsID); err != nil || !strings.HasPrefix(agentToken, "mat_") {
		return nil, errors.New("缺少有效的工作空间或智能体任务令牌，无法查询资产目录")
	}

	var toolDef *ToolDefinition
	for _, t := range AssetTools() {
		if t.Name == name {
			cp := t
			toolDef = &cp
			break
		}
	}
	if toolDef == nil {
		return nil, fmt.Errorf("未知的资产目录工具: %s", name)
	}

	var rawArgs map[string]json.RawMessage
	if json.Unmarshal(args, &rawArgs) != nil || rawArgs == nil {
		return nil, errors.New("资产查询参数必须是 JSON 对象")
	}
	props, _ := toolDef.InputSchema["properties"].(map[string]any)
	values := make(map[string]string, len(rawArgs))
	for k, v := range rawArgs {
		if _, ok := props[k]; !ok {
			return nil, fmt.Errorf("不支持的资产查询参数: %s", k)
		}
		if k == "limit" {
			var lim int
			if json.Unmarshal(v, &lim) != nil || lim < 1 || lim > 100 {
				return nil, errors.New("参数 limit 必须是 1 到 100 之间的整数")
			}
			values[k] = strconv.Itoa(lim)
		} else {
			var str string
			if json.Unmarshal(v, &str) != nil || len(str) > 4096 {
				return nil, fmt.Errorf("参数 %s 格式无效", k)
			}
			values[k] = str
		}
	}

	path := "/api/workspaces/" + url.PathEscape(wsID) + "/assets"
	if name != "asset_search" {
		if _, err := util.ParseUUID(values["asset_id"]); err != nil {
			return nil, errors.New("asset_id 必须是有效的 UUID")
		}
		path += "/" + url.PathEscape(values["asset_id"])
	}
	switch name {
	case "asset_get":
		if values["version_id"] != "" {
			if _, err := util.ParseUUID(values["version_id"]); err != nil {
				return nil, errors.New("version_id 必须是有效的 UUID")
			}
			path += "/versions/" + url.PathEscape(values["version_id"])
		}
	case "asset_list_versions":
		path += "/versions"
	case "asset_get_lineage":
		path += "/lineage"
	}

	query := url.Values{}
	for k, v := range values {
		if k != "asset_id" && k != "version_id" && v != "" {
			query.Set(k, v)
		}
	}
	if name != "asset_get" && query.Get("limit") == "" {
		query.Set("limit", "20")
	}
	targetURL := s.backendBaseURL + path
	if encoded := query.Encode(); encoded != "" {
		targetURL += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+agentToken)
	req.Header.Set("X-Workspace-ID", wsID)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求后端资产接口失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendRespBytes+1))
	if err != nil || len(body) > maxBackendRespBytes {
		return nil, errors.New("资产接口响应超出大小限制")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New(extractBackendError(body, resp.StatusCode))
	}

	var output map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&output) != nil || output == nil {
		return nil, errors.New("资产接口返回的 JSON 无效")
	}
	slug := wsSlug
	if slug == "" {
		slug = wsID
	}
	pageURL := func(assetID, versionID string) string {
		if assetID == "" {
			return ""
		}
		p := "/" + url.PathEscape(slug) + "/assets/" + url.PathEscape(assetID)
		if versionID != "" {
			p += "?version=" + url.QueryEscape(versionID)
		}
		return p
	}
	strVal := func(m map[string]any, key string) string { v, _ := m[key].(string); return v }
	annotate := func(item map[string]any) {
		if a, ok := item["asset"].(map[string]any); ok {
			v, _ := item["version"].(map[string]any)
			item["files_managed"], _ = v["files_managed"].(bool)
			item["matched_version_id"] = strVal(v, "id")
			item["page_url"] = pageURL(strVal(a, "id"), strVal(v, "id"))
		} else if source := strVal(item, "source_asset_id"); source != "" {
			item["source_page_url"] = pageURL(source, strVal(item, "source_version_id"))
			item["page_url"] = pageURL(values["asset_id"], strVal(item, "version_id"))
		} else {
			item["page_url"] = pageURL(values["asset_id"], strVal(item, "id"))
		}
	}
	allManaged := false
	if items, ok := output["items"].([]any); ok {
		allManaged = len(items) > 0
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				annotate(m)
				managed, _ := m["files_managed"].(bool)
				allManaged = allManaged && managed
			}
		}
	} else {
		annotate(output)
		allManaged, _ = output["files_managed"].(bool)
	}
	output["all_files_managed"] = allManaged
	encoded, err := json.Marshal(output)
	if err != nil {
		return nil, err
	}
	return []map[string]any{{"type": "text", "text": string(encoded)}}, nil
}

func (s *Server) postBackendJSON(ctx context.Context, endpoint, bearer string, payload any) ([]byte, int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("请求后端接口失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendRespBytes+1))
	if err != nil || len(body) > maxBackendRespBytes {
		return nil, resp.StatusCode, errors.New("后端响应超出大小限制")
	}
	return body, resp.StatusCode, nil
}

func extractBackendError(body []byte, status int) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && strings.TrimSpace(parsed.Error) != "" {
		return parsed.Error
	}
	return fmt.Sprintf("后端服务返回错误（HTTP %d）", status)
}
