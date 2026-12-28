package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

var trainingToolNames = []string{"training_list_datasets", "training_get_dataset", "training_list_workers", "training_get_capabilities", "training_preview_recipe", "training_list_jobs", "training_get_job", "training_get_logs", "training_get_metrics", "training_propose_job", "training_propose_cancel"}

func trainingObject(properties map[string]any, required ...string) map[string]any {
	if len(required) == 0 {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}
func trainingString(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}
func trainingInteger(description string, minimum, maximum int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum, "description": description}
}

// TrainingTools returns the fixed MCP training capability suite.
func TrainingTools() []ToolDefinition {
	recipe := trainingrecipe.Schema()
	str := func(d string) map[string]any { return trainingString(d) }
	return []ToolDefinition{
		{Name: "training_list_datasets", Description: "列出当前工作空间内满足训练前置条件的数据集版本。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"project_id": str("可选项目 UUID"), "class_names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "task_type": str("yolo_detect 或 yolo_seg"), "cursor": str("分页游标"), "limit": trainingInteger("返回上限", 1, 100)})},
		{Name: "training_get_dataset", Description: "读取数据集版本清单、类别、切分、审核状态和训练资格。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"asset_id": str("数据集资产 UUID"), "version_id": str("数据集版本 UUID")}, "asset_id", "version_id")},
		{Name: "training_list_workers", Description: "查询 CPU/GPU Worker 在线状态、标签、显存和可用槽位。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"labels": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}, "compute_type": map[string]any{"type": "string", "enum": []string{"cpu", "gpu"}, "description": "可选计算类型"}, "min_free_memory_bytes": trainingInteger("最低空闲显存", 0, 1<<62), "gpu_count": trainingInteger("请求 GPU 数量", 0, 8)})},
		{Name: "training_get_capabilities", Description: "读取 V1 YOLO 配方、参数和资源范围。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{})},
		{Name: "training_preview_recipe", Description: "验证 Canonical Recipe 并返回确定性清单摘要、告警和资源估算。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"recipe": recipe}, "recipe")},
		{Name: "training_list_jobs", Description: "查询训练提案、作业状态和待处理取消提案。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"status": str("作业状态"), "dataset_version_id": str("数据集版本 UUID"), "cursor": str("分页游标"), "limit": trainingInteger("返回上限", 1, 100)})},
		{Name: "training_get_job", Description: "读取训练作业、配方、Worker、产物、错误和待处理取消提案。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"job_id": str("训练作业 UUID")}, "job_id")},
		{Name: "training_get_logs", Description: "使用序列游标增量读取脱敏训练日志。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"job_id": str("作业 UUID"), "after_seq": trainingInteger("上次读取序列", 0, 1<<31), "limit": trainingInteger("返回上限", 1, 1000)}, "job_id")},
		{Name: "training_get_metrics", Description: "使用序列游标增量读取训练指标。", Annotations: map[string]any{"readOnlyHint": true}, InputSchema: trainingObject(map[string]any{"job_id": str("作业 UUID"), "after_seq": trainingInteger("上次读取序列", 0, 1<<31), "limit": trainingInteger("返回上限", 1, 1000)}, "job_id")},
		{Name: "training_propose_job", Description: "只创建等待人类确认的训练提案。", InputSchema: trainingObject(map[string]any{"recipe": recipe, "title": str("提案标题"), "issue_id": str("关联工单 UUID"), "chat_session_id": str("关联会话 UUID"), "operation_id": str("幂等操作 ID")}, "recipe")},
		{Name: "training_propose_cancel", Description: "只创建等待人类确认的作业取消提案。", InputSchema: trainingObject(map[string]any{"job_id": str("作业 UUID"), "reason": str("取消原因"), "operation_id": str("幂等操作 ID")}, "job_id", "reason")},
	}
}

func (s *Server) callTrainingTool(ctx context.Context, r *http.Request, name string, args json.RawMessage) ([]map[string]any, error) {
	if s.backendBaseURL == "" {
		return nil, errors.New("训练后端不可用")
	}
	if !slicesContains(trainingToolNames, name) {
		return nil, errors.New("未知训练工具")
	}
	taskID := strings.TrimSpace(r.Header.Get(HeaderTaskID))
	daemon := strings.TrimSpace(r.Header.Get(HeaderTaskDaemonToken))
	if daemon == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			daemon = strings.TrimSpace(auth[len("bearer "):])
		}
	}
	attempt, e := strconv.Atoi(strings.TrimSpace(r.Header.Get(HeaderTaskAttempt)))
	if e != nil || attempt < 1 || daemon == "" || r.Header.Get(HeaderTaskDispatched) == "" {
		return nil, errors.New("训练任务上下文无效")
	}
	if _, e = util.ParseUUID(taskID); e != nil {
		return nil, errors.New("训练任务上下文无效")
	}
	claim := map[string]any{"attempt": attempt, "dispatched_at": r.Header.Get(HeaderTaskDispatched)}
	body, status, e := s.postBackendJSON(ctx, s.backendBaseURL+"/api/daemon/tasks/"+url.PathEscape(taskID)+"/harness/training", daemon, map[string]any{"claim": claim, "tool": name, "arguments": json.RawMessage(args)})
	if e != nil {
		return nil, errors.New("训练服务暂时不可用")
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("训练请求被拒绝（%d）", status)
	}
	if len(body) > maxBackendRespBytes {
		return nil, errors.New("训练响应超出限制")
	}
	return []map[string]any{{"type": "text", "text": string(body)}}, nil
}

func slicesContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
