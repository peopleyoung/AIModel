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
)

// DataProcessingTools returns the 10 Chinese-described dataset processing tools
// exposed on POST /mcp/data-processing.
func DataProcessingTools() []ToolDefinition {
	strProp := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	boolProp := func(desc string) map[string]any {
		return map[string]any{"type": "boolean", "description": desc}
	}
	intProp := func(desc string) map[string]any {
		return map[string]any{"type": "integer", "description": desc}
	}
	numProp := func(desc string) map[string]any {
		return map[string]any{"type": "number", "description": desc}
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
	sourceVersionItem := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"asset_id":   strProp("源数据集资产 UUID"),
			"version_id": strProp("源数据集版本 UUID"),
			"alias":      strProp("可选：源数据集别名（用于路径冲突前缀或标签区分）"),
		},
		"required": []string{"asset_id", "version_id"},
	}
	videoSourceProp := map[string]any{
		"type":        "object",
		"description": "视频来源对象（kind 可选 attachment、asset_file 或 local_path）",
		"properties": map[string]any{
			"kind":          strProp("来源类型：attachment（会话/工单附件）、asset_file（托管资产视频文件）、local_path（受控服务器本地目录）"),
			"attachment_id": strProp("kind=attachment 时的附件 UUID"),
			"asset_id":      strProp("kind=asset_file 时的资产 UUID"),
			"version_id":    strProp("kind=asset_file 时的版本 UUID"),
			"file_id":       strProp("可选：kind=asset_file 时的文件 UUID"),
			"root_index":    intProp("kind=local_path 时的受控目录序号（从 0 开始）"),
			"relative_path": strProp("相对路径（kind=local_path 或 asset_file）"),
		},
		"required": []string{"kind"},
	}
	extractParamsProp := map[string]any{
		"type":        "object",
		"description": "视频抽帧参数",
		"properties": map[string]any{
			"mode":               strProp("抽帧模式：fps | interval_sec | interval_frames | uniform_count | scene_change"),
			"fps":                numProp("mode=fps 时的每秒抽帧率（如 1、0.5、2）"),
			"interval_sec":       numProp("mode=interval_sec 时的时间间隔（秒）"),
			"interval_frames":    intProp("mode=interval_frames 时的帧步长"),
			"uniform_count":      intProp("mode=uniform_count 时的均匀抽取总帧数"),
			"scene_threshold":    numProp("mode=scene_change 时的场景变化阈值（0.05-0.95，默认 0.3）"),
			"start_sec":          numProp("可选：起始时间（秒）"),
			"end_sec":            numProp("可选：结束时间（秒）"),
			"output_format":      strProp("输出图像格式：jpg 或 png（默认 jpg）"),
			"jpeg_quality":       intProp("JPEG 质量 50-100（默认 92）"),
			"max_side":           intProp("可选：最长边等比缩放像素上限（0 表示保持原始分辨率）"),
			"max_frames":         intProp("最大抽帧数硬上限（默认 2000，最高 10000）"),
			"dedup_adjacent":     boolProp("可选：是否对相邻相似帧执行 dHash 去重"),
			"adjacent_max_hamming": intProp("可选：相邻去重汉明距离阈值（默认 4）"),
		},
	}
	cleanParamsProp := map[string]any{
		"type":        "object",
		"description": "数据清洗与去重规则配置",
		"properties": map[string]any{
			"remove_corrupt":          boolProp("是否剔除损坏或无法解码的图片"),
			"min_width":               intProp("最小允许宽度（像素，默认 32）"),
			"min_height":              intProp("最小允许高度（像素，默认 32）"),
			"dedup_exact":             boolProp("是否按 SHA-256 执行完全重复去重"),
			"dedup_near":              boolProp("是否按 64-bit dHash 执行近似重复去重（每簇保留最清晰样本）"),
			"near_max_hamming":        intProp("近似去重汉明距离阈值（默认 4）"),
			"remove_blur":             boolProp("是否剔除低清晰度模糊图片"),
			"blur_variance_min":       numProp("拉普拉斯方差最低清晰度阈值（默认 40）"),
			"remove_exposure_outlier": boolProp("是否剔除过暗或过曝异常图片"),
			"min_brightness":          numProp("平均亮度下限 0-255（默认 15）"),
			"max_brightness":          numProp("平均亮度上限 0-255（默认 240）"),
			"remove_unannotated":      boolProp("可选：若含 COCO 标注，是否剔除未标注图片"),
			"clamp_out_of_bounds_bbox": boolProp("是否自动裁剪越界矩形框至图像边界内"),
		},
	}

	return []ToolDefinition{
		{
			Name:        "data_list_local_entries",
			Description: "只读浏览受控服务器本地导入目录（DATA_IMPORT_LOCAL_ROOTS）中的子目录、视频及图像文件列表。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"root_index": intProp("受控根目录序号（默认 0）"),
				"path":       strProp("相对目录路径（留空浏览根目录）"),
			}, []string{}),
		},
		{
			Name:        "data_probe_video",
			Description: "只读探测视频时长、帧率、分辨率、编码及按指定策略抽帧的预计帧数与体积。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"source": videoSourceProp,
				"params": extractParamsProp,
			}, []string{"source"}),
		},
		{
			Name:        "data_analyze_dataset",
			Description: "对指定数据集版本执行只读质量体检与去重诊断（损坏图、极小图、模糊度、过暗/过曝、SHA-256 完全重复与 dHash 近似重复簇、越界标注）。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"asset_id":   strProp("数据集资产 UUID"),
				"version_id": strProp("数据集版本 UUID"),
				"params":     cleanParamsProp,
			}, []string{"asset_id", "version_id"}),
		},
		{
			Name:        "data_preview_merge",
			Description: "只读预演多版本数据集合并结果，统计输入总图数、跨源去重数、路径冲突数与合并后标签列表。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"sources": map[string]any{
					"type":        "array",
					"description": "待合并的源数据集版本列表（至少 2 个，最多 20 个）",
					"items":       sourceVersionItem,
				},
				"options": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"dedup_by_sha256":             boolProp("是否按 SHA-256 跨源去重"),
						"path_conflict_strategy":      strProp("路径冲突策略：prefix_with_alias 或 rename_suffix"),
						"label_merge_strategy":        strProp("标签合并策略：by_name | mapping | keep_separate"),
						"label_mapping":               map[string]any{"type": "object", "description": "label_merge_strategy=mapping 时的原标签到目标标签映射表"},
						"duplicate_annotation_policy": strProp("重复图片标注合并策略：keep_first 或 union"),
					},
				},
			}, []string{"sources"}),
		},
		{
			Name:        "data_propose_merge",
			Description: "发起需人工确认的多版本数据集合并提案；确认后由后台队列异步合并图像与 COCO 标注并发布新数据集版本。",
			InputSchema: objSchema(map[string]any{
				"sources": map[string]any{
					"type":        "array",
					"description": "待合并的源数据集版本列表（2-20 个）",
					"items":       sourceVersionItem,
				},
				"options": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"dedup_by_sha256":             boolProp("是否按 SHA-256 跨源去重"),
						"path_conflict_strategy":      strProp("路径冲突策略：prefix_with_alias 或 rename_suffix"),
						"label_merge_strategy":        strProp("标签合并策略：by_name | mapping | keep_separate"),
						"label_mapping":               map[string]any{"type": "object", "description": "标签重映射表"},
						"duplicate_annotation_policy": strProp("重复图片标注合并策略：keep_first 或 union"),
					},
				},
				"target_asset_id":         strProp("可选：输出为已有数据集的新版本时填写资产 UUID"),
				"suggested_name":          strProp("新建数据集时的建议名称"),
				"suggested_version_label": strProp("输出版本标签（如 v1-merged）"),
				"title":                   strProp("可选：提案标题"),
				"operation_id":            strProp("可选：幂等操作 ID"),
			}, []string{"sources"}),
		},
		{
			Name:        "data_propose_augment",
			Description: "发起需人工确认的数据增强提案（支持无损正交旋转 90/180/270°、水平/垂直翻转、亮度/对比度/伽马调整，支持按倍数扩充如 2 倍/3 倍且自动同步变换已发布审核数据集的 bbox/polygon/mask 标注，上限 10 倍与 20000 张）。",
			InputSchema: objSchema(map[string]any{
				"asset_id":   strProp("源数据集资产 UUID"),
				"version_id": strProp("源数据集版本 UUID（支持已发布及人工审核通过的标注数据集）"),
				"params": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"multiplier":        numProp("目标扩充倍数（1.1 - 10.0，例如 2 表示扩充为 2 倍、3 表示扩充为 3 倍）"),
						"include_originals": boolProp("是否保留原图（默认 true，原图零拷贝复用）"),
						"ops": map[string]any{
							"type":        "array",
							"description": "启用的增强算子列表：horizontal_flip | vertical_flip | rotate_90 | rotate_180 | rotate_270 | brightness | contrast | gamma",
							"items":       map[string]any{"type": "string"},
						},
						"seed":              intProp("可选：固定随机种子保证可复现"),
						"jpeg_quality":      intProp("可选：输出 JPEG 质量 50-100（默认 92）"),
						"require_re_review": boolProp("可选：若源版本已人工审核通过，是否强制新版本重新进入待审核状态（默认 false 继承 approved）"),
					},
					"required": []string{"multiplier"},
				},
				"target_asset_id":         strProp("可选：输出到指定数据集资产 UUID（留空则追加为源资产新版本或按 suggested_name 新建）"),
				"suggested_name":          strProp("可选：新建数据集资产名称"),
				"suggested_version_label": strProp("可选：新版本标签（如 v1-aug3x）"),
				"title":                   strProp("可选：提案标题"),
				"operation_id":            strProp("可选：幂等操作 ID"),
			}, []string{"asset_id", "version_id", "params"}),
		},
		{
			Name:        "data_propose_extract_frames",
			Description: "发起需人工确认的视频抽帧提案（支持会话附件、托管大文件资产或受控服务器本地目录视频）；确认后异步抽帧并发布为新数据集版本。",
			InputSchema: objSchema(map[string]any{
				"source":                  videoSourceProp,
				"params":                  extractParamsProp,
				"target_asset_id":         strProp("可选：追加到已有数据集资产 UUID"),
				"suggested_name":          strProp("可选：新建数据集资产名称"),
				"suggested_version_label": strProp("可选：版本标签（如 v1）"),
				"title":                   strProp("可选：提案标题"),
				"operation_id":            strProp("可选：幂等操作 ID"),
			}, []string{"source", "params"}),
		},
		{
			Name:        "data_propose_clean",
			Description: "发起需人工确认的数据清洗与去重提案；确认后零拷贝复用保留图片、剔除异常/重复图并生成 CLEANING_REPORT.json 发布新版本。",
			InputSchema: objSchema(map[string]any{
				"asset_id":                strProp("源数据集资产 UUID"),
				"version_id":              strProp("源数据集版本 UUID"),
				"params":                  cleanParamsProp,
				"target_asset_id":         strProp("可选：输出到指定数据集资产 UUID"),
				"suggested_name":          strProp("可选：新建数据集名称"),
				"suggested_version_label": strProp("可选：新版本标签（如 v1-cleaned）"),
				"title":                   strProp("可选：提案标题"),
				"operation_id":            strProp("可选：幂等操作 ID"),
			}, []string{"asset_id", "version_id"}),
		},
		{
			Name:        "data_list_jobs",
			Description: "查询当前工作空间的数据处理与模型预标注任务列表及执行状态。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"job_type": strProp("可选：任务类型（merge | augment | extract_frames | clean | model_preannotate）"),
				"status":   strProp("可选：任务状态（proposed | queued | running | succeeded | failed | cancelled | dismissed）"),
				"asset_id": strProp("可选：按关联数据集资产 UUID 筛选"),
				"limit":    intProp("返回条数上限（1-100，默认 20）"),
			}, []string{}),
		},
		{
			Name:        "data_get_job",
			Description: "查询单个数据处理或模型预标注任务的实时进度、产出资产版本与完整处理报告。",
			Annotations: map[string]any{"readOnlyHint": true},
			InputSchema: objSchema(map[string]any{
				"job_id": strProp("数据处理任务 UUID"),
			}, []string{"job_id"}),
		},
	}
}

func (s *Server) callDataProcessingTool(ctx context.Context, r *http.Request, name string, args json.RawMessage) ([]map[string]any, error) {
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
		return nil, errors.New("缺少有效的任务执行上下文凭据，无法调用数据处理服务")
	}
	attempt, err := strconv.Atoi(attemptStr)
	if err != nil || attempt <= 0 {
		return nil, errors.New("无效的任务重试序号")
	}
	validTool := false
	for _, t := range DataProcessingTools() {
		if t.Name == name {
			validTool = true
			break
		}
	}
	if !validTool {
		return nil, fmt.Errorf("未知的数据处理工具: %s", name)
	}
	claim := map[string]any{
		"attempt":       attempt,
		"dispatched_at": dispatchedAt,
	}
	body, status, err := s.postBackendJSON(ctx,
		s.backendBaseURL+"/api/daemon/tasks/"+url.PathEscape(taskID)+"/harness/data-processing",
		daemonToken,
		map[string]any{
			"claim":     claim,
			"tool":      name,
			"arguments": json.RawMessage(args),
		},
	)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, errors.New(extractBackendError(body, status))
	}
	return []map[string]any{{"type": "text", "text": string(body)}}, nil
}
