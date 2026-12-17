package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
)

// Asset tools share the ordinary API's filters and authorization. Workspace and
// credential come only from the run; model arguments cannot select either.
func harnessAssetTools() []map[string]any {
	stringProperty := func() map[string]any { return map[string]any{"type": "string"} }
	tool := func(name, description string, fields []string, required []string) map[string]any {
		properties := map[string]any{}
		for _, field := range fields {
			properties[field] = stringProperty()
		}
		if name != "asset_get" {
			properties["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20}
		}
		return map[string]any{"name": name, "description": description, "annotations": map[string]any{"readOnlyHint": true}, "inputSchema": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}
	}
	return []map[string]any{
		tool("asset_search", "检索当前工作空间的共享数据集与模型资产目录（只读）。默认仅返回已发布且未归档资产，支持按 kind(dataset/model)、publication、verification、review、project_id、tag 等筛选。", []string{"search", "kind", "publication", "format", "framework", "task_type", "verification", "review", "project_id", "tag", "sort", "cursor"}, []string{}),
		tool("asset_get", "查看指定资产及其特定版本的元数据、发布状态、校验状态与托管状态（只读，不下载原始文件）。", []string{"asset_id", "version_id"}, []string{"asset_id"}),
		tool("asset_list_versions", "列出指定资产在当前工作空间中的版本列表（只读）。", []string{"asset_id", "cursor"}, []string{"asset_id"}),
		tool("asset_get_lineage", "查询指定资产的声明式血缘关系与来源版本（只读）。", []string{"asset_id", "cursor"}, []string{"asset_id"}),
	}
}
func canonicalHarnessAssetToolName(name string) string {
	switch name {
	case "asset_search", "multica_search_assets":
		return "asset_search"
	case "asset_get", "multica_get_asset":
		return "asset_get"
	case "asset_list_versions", "multica_list_asset_versions":
		return "asset_list_versions"
	case "asset_get_lineage", "multica_get_asset_lineage":
		return "asset_get_lineage"
	default:
		return ""
	}
}
func isHarnessAssetTool(name string) bool {
	return canonicalHarnessAssetToolName(name) != ""
}
func harnessAssetRequest(ctx context.Context, run *Client, base string, task Task, env map[string]string, name string, raw []byte) ([]byte, error) {
	canonical := canonicalHarnessAssetToolName(name)
	if canonical == "" || !strings.HasPrefix(env["MULTICA_TOKEN"], "mat_") {
		return nil, errors.New("asset tool unavailable")
	}
	strictPolicy := task.CapabilityPolicy != nil && task.CapabilityPolicy.IsStrict()
	if strictPolicy && !task.CapabilityPolicy.AllowsTool(name) && !task.CapabilityPolicy.AllowsTool(canonical) {
		return nil, errors.New("asset tool is not allowed by the agent's capability policy")
	}
	if _, err := util.ParseUUID(task.WorkspaceID); err != nil {
		return nil, errors.New("invalid task workspace")
	}
	var arguments map[string]json.RawMessage
	if json.Unmarshal(raw, &arguments) != nil || arguments == nil {
		return nil, errors.New("invalid asset arguments")
	}
	allowed := map[string]bool{}
	for _, descriptor := range harnessAssetTools() {
		if descriptor["name"] == canonical {
			schema := descriptor["inputSchema"].(map[string]any)
			for key := range schema["properties"].(map[string]any) {
				allowed[key] = true
			}
		}
	}
	values := map[string]string{}
	for key, value := range arguments {
		if !allowed[key] {
			return nil, errors.New("unsupported asset argument")
		}
		if key == "limit" {
			var limit int
			if json.Unmarshal(value, &limit) != nil || limit < 1 || limit > 100 {
				return nil, errors.New("invalid page limit")
			}
			values[key] = strconv.Itoa(limit)
		} else {
			var text string
			if json.Unmarshal(value, &text) != nil || len(text) > 4096 {
				return nil, errors.New("invalid asset argument")
			}
			values[key] = text
		}
	}
	path := "/api/workspaces/" + url.PathEscape(task.WorkspaceID) + "/assets"
	if canonical != "asset_search" {
		if _, err := util.ParseUUID(values["asset_id"]); err != nil {
			return nil, errors.New("asset_id must be a UUID")
		}
		path += "/" + url.PathEscape(values["asset_id"])
	}
	switch canonical {
	case "asset_get":
		if values["version_id"] != "" {
			if _, err := util.ParseUUID(values["version_id"]); err != nil {
				return nil, errors.New("version_id must be a UUID")
			}
			path += "/versions/" + url.PathEscape(values["version_id"])
		}
	case "asset_list_versions":
		path += "/versions"
	case "asset_get_lineage":
		path += "/lineage"
	}
	query := url.Values{}
	for key, value := range values {
		if key != "asset_id" && key != "version_id" && value != "" {
			query.Set(key, value)
		}
	}
	if canonical != "asset_get" && query.Get("limit") == "" {
		query.Set("limit", "20")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+env["MULTICA_TOKEN"])
	request.Header.Set("X-Workspace-ID", task.WorkspaceID)
	response, err := run.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("asset response exceeds limit")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &harnessBusinessHTTPError{statusCode: response.StatusCode}
	}
	var output map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&output) != nil || output == nil {
		return nil, errors.New("invalid asset response")
	}
	slug := task.WorkspaceSlug
	if slug == "" {
		slug = task.WorkspaceID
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
	str := func(m map[string]any, key string) string { v, _ := m[key].(string); return v }
	annotate := func(item map[string]any) {
		if a, ok := item["asset"].(map[string]any); ok {
			v, _ := item["version"].(map[string]any)
			item["files_managed"], _ = v["files_managed"].(bool)
			item["matched_version_id"] = str(v, "id")
			item["page_url"] = pageURL(str(a, "id"), str(v, "id"))
		} else if source := str(item, "source_asset_id"); source != "" {
			item["source_page_url"] = pageURL(source, str(item, "source_version_id"))
			item["page_url"] = pageURL(values["asset_id"], str(item, "version_id"))
		} else {
			item["page_url"] = pageURL(values["asset_id"], str(item, "id"))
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
	output["files_managed"] = allManaged
	output["source_files_fetched"] = false
	result, err := json.Marshal(output)
	if len(result) > 1<<20 {
		return nil, errors.New("asset response exceeds limit")
	}
	return result, err
}
