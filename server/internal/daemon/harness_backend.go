package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func (c *Client) NativeDeployment(ctx context.Context) (llm.Deployment, error) {
	return c.harnessDeployment(ctx, "")
}
func (c *Client) harnessDeployment(ctx context.Context, taskID string) (llm.Deployment, error) {
	var result llm.Deployment
	path := "/api/daemon/native/config"
	if taskID != "" {
		path += "?task_id=" + url.QueryEscape(taskID)
	}
	if err := c.getJSON(ctx, path, &result); err != nil {
		return result, err
	}
	if !result.Configured || result.Model == "" {
		return result, errors.New("请先在工作区设置中启用模型配置，再运行智能体任务")
	}
	return result, result.Capabilities.Validate()
}

func (d *Daemon) harnessBackend(ctx context.Context, task Task, workDir string, env map[string]string, mcp json.RawMessage, instructions string, taskLog *slog.Logger) (agent.Backend, func(), error) {
	if taskLog == nil {
		baseLogger := d.logger
		if baseLogger == nil {
			baseLogger = slog.Default()
		}
		taskLog = baseLogger.With("task", task.ID)
	}
	var raw json.RawMessage
	if task.Agent != nil {
		raw = task.Agent.RuntimeConfig
	}
	config, err := harness.Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	if err = config.Check(d.nativeLimits()); err != nil {
		return nil, nil, err
	}
	if task.RemoteMCPDaemonToken == "" || task.CapabilityProtocolVersion != "deepseek-harness-v1" {
		return nil, nil, errors.New("请更新并重新注册运行时守护进程与 API 服务")
	}
	distribution, err := harness.DistributionAt(d.cfg.HarnessDistribution)
	if err != nil {
		return nil, nil, err
	}
	client := NewClient(d.client.baseURL)
	client.client.Transport = d.client.client.Transport
	client.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.SetToken(task.RemoteMCPDaemonToken)
	model, err := client.harnessDeployment(ctx, task.ID)
	if err != nil {
		return nil, nil, err
	}
	strictPolicy := task.CapabilityPolicy != nil && task.CapabilityPolicy.IsStrict()
	var (
		auditRecorder *capabilityAuditRecorder
		customBrokers *remoteMCPBrokerSet
	)
	if strictPolicy {
		config = harness.Config{}
		mcp = nil
		auditRecorder = newCapabilityAuditRecorder(client, task.RemoteMCPDaemonToken, task.ID, taskLog)
		if len(task.CapabilityPolicy.CustomConnections) > 0 {
			resolveCustomCred := func(resolveCtx context.Context, contributionID string) (http.Header, error) {
				return client.ResolveRemoteMCPCredential(resolveCtx, task.RemoteMCPDaemonToken, task.ID, contributionID)
			}
			customMCPConfig, _, brokerSet, brokerErr := startTaskRemoteMCPBrokersWithOptions(
				ctx, ctx, task.ID, "native", task.CapabilityPolicy.CustomConnections, resolveCustomCred, taskLog,
				remoteMCPBrokerOptions{
					audit:          auditRecorder,
					trustedBaseURL: d.client.baseURL,
					trustedHeaders: buildTrustedPlatformMCPHeaders(task, env),
				},
			)
			if brokerErr != nil {
				auditRecorder.Close()
				return nil, nil, fmt.Errorf("start approved custom HTTP MCP brokers: %w", brokerErr)
			}
			customBrokers = brokerSet
			mcp = customMCPConfig
		}
	} else if len(mcp) > 0 {
		if injected, injErr := injectTrustedPlatformMCPHeaders(mcp, d.client.baseURL, task, env); injErr == nil {
			mcp = injected
		}
	}
	available := map[string]bool{"model.tool_calls": true, "model.image_input": model.Capabilities.ImageInput, "workspace.read": true, "workspace.image_input": model.Capabilities.ImageInput, "workspace.write": config.WriteFiles, "process.shell": config.Shell, "integrations.mcp": !strictPolicy || len(task.CapabilityPolicy.CustomConnections) > 0, "attachments.text_read": true, "attachments.download": config.WriteFiles, "artifacts.upload": taskCanUploadArtifact(task)}
	for _, required := range task.RequiredCapabilities {
		if !available[required] {
			customBrokers.Close()
			auditRecorder.Close()
			return nil, nil, fmt.Errorf("当前运行时能力不可用：%s", required)
		}
	}
	platformConfig, platform, err := startTaskHarnessPlatformWithAudit(ctx, task, client, d.client.baseURL, env, workDir, config, auditRecorder)
	if err != nil {
		customBrokers.Close()
		auditRecorder.Close()
		return nil, nil, err
	}
	cleanup := func() {
		platform.Close()
		customBrokers.Close()
		auditRecorder.Close()
	}
	merged, err := mergeTaskRemoteMCPConfig(mcp, platformConfig)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	// Scope directories are product-owned UUIDs, separate from managed checkouts
	// and their garbage collection. Upstream owns all files inside this home.
	scope := task.ID
	if task.ChatSessionID != "" {
		scope = task.ChatSessionID
	} else if task.IssueID != "" {
		scope = task.IssueID
	}
	home := filepath.Join(d.cfg.WorkspacesRoot, ".harness", task.WorkspaceID, task.AgentID, scope)
	gateway := strings.TrimRight(d.client.baseURL, "/") + fmt.Sprintf("/api/daemon/tasks/%s/harness/%d/%s/v1", task.ID, task.Attempt, url.PathEscape(task.DispatchedAt))
	profile := harness.Profile{Home: home, WorkDir: workDir, Gateway: gateway, Model: model.Model, API: model.Capabilities.API, ContextTokens: model.Capabilities.ContextTokens, MaxOutputTokens: model.Capabilities.MaxOutputTokens, ImageInput: model.Capabilities.ImageInput, StrictPolicy: strictPolicy, Permissions: config, MCP: merged, Instructions: instructions, ToolEnv: map[string]string{}}
	if task.Agent != nil && !strictPolicy && config.Shell {
		for key := range task.Agent.CustomEnv {
			upper := strings.ToUpper(key)
			if strings.HasPrefix(upper, "DSH_") || strings.HasPrefix(upper, "MULTICA_") || upper == "NODE_OPTIONS" {
				continue
			}
			profile.ShellEnvNames = append(profile.ShellEnvNames, key)
		}
	}
	if strictPolicy {
		if snap := task.CapabilityPolicy; snap != nil {
			profile.AllowedTools = snap.HarnessAllowedToolsForTask(strings.TrimSpace(task.IssueID) != "")
		}
	}
	var blocks []map[string]any
	type startupAttachment struct {
		id          string
		filename    string
		contentType string
	}
	startupItems := []startupAttachment{}
	if task.ChatSessionID != "" {
		for _, a := range task.ChatMessageAttachments {
			startupItems = append(startupItems, startupAttachment{id: a.ID, filename: a.Filename, contentType: a.ContentType})
		}
	} else if task.QuickCreatePrompt != "" {
		for _, id := range task.QuickCreateAttachmentIDs {
			startupItems = append(startupItems, startupAttachment{id: id})
		}
	}
	if len(startupItems) > 4 {
		cleanup()
		return nil, nil, errors.New("select at most four input attachments")
	}
	imageBytes := 0
	for _, item := range startupItems {
		lowerName := strings.ToLower(item.filename)
		lowerCT := strings.ToLower(item.contentType)
		isArchive := strings.HasSuffix(lowerName, ".zip") || strings.Contains(lowerCT, "zip") ||
			strings.HasSuffix(lowerName, ".tar") || strings.HasSuffix(lowerName, ".gz") ||
			strings.HasSuffix(lowerName, ".7z") || strings.HasSuffix(lowerName, ".rar")
		if isArchive {
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("附件 %s（%s，%s）为压缩包文件，未内联展开。请使用 inspect_zip_attachment（attachment_id=%s）只读检视其中的图片，并在确认后使用 annotation_propose_asset_import 发起数据集导入提案。", item.id, item.filename, item.contentType, item.id),
			})
			continue
		}
		attachment, err := client.harnessAttachment(ctx, task, item.id)
		if err != nil {
			if !strings.HasPrefix(lowerCT, "image/") && item.filename != "" {
				blocks = append(blocks, map[string]any{
					"type": "text",
					"text": fmt.Sprintf("Attachment %s (%s, %s) exceeds inline startup read limits and was not loaded inline; use an authorized inspection or download tool.", item.id, item.filename, item.contentType),
				})
				continue
			}
			cleanup()
			return nil, nil, err
		}
		if strings.HasPrefix(attachment.ContentType, "image/") {
			imageBytes += len(attachment.Data)
			if imageBytes > 4<<20 {
				cleanup()
				return nil, nil, errors.New("input images exceed the 4 MiB combined limit")
			}
			if !model.Capabilities.ImageInput {
				cleanup()
				return nil, nil, errors.New("input images require a vision-capable model")
			}
			blocks = append(blocks, map[string]any{"type": "image", "mimeType": attachment.ContentType, "data": base64.StdEncoding.EncodeToString(attachment.Data)})
		} else if inlineHarnessText(attachment) {
			blocks = append(blocks, map[string]any{"type": "text", "text": "Attached document " + attachment.Filename + ":\n" + string(attachment.Data)})
		} else {
			blocks = append(blocks, map[string]any{"type": "text", "text": fmt.Sprintf("附件 %s（%s，%s）需要使用 inspect_zip_attachment 或下载工具检视，当前未内联展开。", item.id, attachment.Filename, attachment.ContentType)})
		}
	}
	values := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		if ok && !strings.HasPrefix(upper, "DSH_") && !strings.HasPrefix(upper, "MULTICA_") && !strings.Contains(upper, "TOKEN") && !strings.Contains(upper, "KEY") && !strings.Contains(upper, "SECRET") && upper != "NODE_OPTIONS" {
			values[key] = value
		}
	}
	for key, value := range env {
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "DSH_") || upper == "NODE_OPTIONS" {
			continue
		}
		values[key] = value
	}
	values["DSH_MULTICA_MODEL_TOKEN"] = task.RemoteMCPDaemonToken
	values["PATH"] = filepath.Dir(distribution.Node) + string(os.PathListSeparator) + values["PATH"]
	launchEnv := make([]string, 0, len(values))
	for key, value := range values {
		launchEnv = append(launchEnv, key+"="+value)
	}
	diagnostics := newHarnessDiagnosticWriter(taskLog, task.ID)
	return agent.NewHarness(agent.HarnessOptions{
		Diagnostics: diagnostics,
		OnFailure: func(err error) {
			diagnostics.finalize()
			diagnostics.recordFailure(err)
		},
		Distribution: distribution,
		Profile:      profile,
		Env:          launchEnv,
		InputBlocks:  blocks,
	}), cleanup, nil
}

type harnessAttachmentData struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

func (c *Client) harnessAttachment(ctx context.Context, task Task, id string) (harnessAttachmentData, error) {
	var attachment harnessAttachmentData
	err := c.postJSON(ctx, "/api/daemon/tasks/"+task.ID+"/harness/attachment", map[string]any{"claim": harness.Claim{Attempt: task.Attempt, DispatchedAt: task.DispatchedAt}, "id": id}, &attachment)
	return attachment, err
}
func (d *Daemon) nativeLimits() harness.Limits {
	return harness.Limits{WriteFiles: d.cfg.NativeAllowWrite, Shell: d.cfg.NativeAllowShell}
}
func (d *Daemon) handleNativeModelList(ctx context.Context, rt Runtime, requestID string) {
	config, err := d.client.NativeDeployment(ctx)
	if err != nil {
		d.reportModelListResult(ctx, rt, requestID, map[string]any{"status": "failed", "error": "Workspace model is unavailable"})
		return
	}
	d.reportModelListResult(ctx, rt, requestID, map[string]any{"status": "completed", "supported": false, "models": []map[string]any{{"id": config.Model, "label": config.Model, "default": true}}})
}
