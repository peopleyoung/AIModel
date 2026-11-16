package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/pkg/llm"
	"github.com/multica-ai/multica/server/pkg/nativeruntime"
)

const nativeCapabilityVersion = "1"

type nativeCapability struct {
	ID                      string   `json:"id"`
	Version                 string   `json:"version"`
	Available               bool     `json:"available"`
	Status                  string   `json:"status"`
	RequiredPermissions     []string `json:"required_permissions,omitempty"`
	ModelRequirements       []string `json:"model_requirements,omitempty"`
	EnvironmentRequirements []string `json:"environment_requirements,omitempty"`
	HealthCheck             string   `json:"health_check"`
	Reason                  string   `json:"reason,omitempty"`
}

func nativeCapabilities(model llm.Capabilities, definitions []llm.Tool, environment string, pdfTextAvailable bool, task Task) []nativeCapability {
	available := make(map[string]bool, len(definitions))
	for _, definition := range definitions {
		available[definition.Name] = true
	}
	status := func(ok bool) string {
		if ok {
			return "available"
		}
		return "unavailable"
	}
	capability := func(id, tool, reason, health string, requiredPermissions, modelRequirements, environmentRequirements []string) nativeCapability {
		ok := capabilityToolAvailable(tool, available)
		item := nativeCapability{ID: id, Version: nativeCapabilityVersion, Available: ok, Status: status(ok), HealthCheck: health, RequiredPermissions: requiredPermissions, ModelRequirements: modelRequirements, EnvironmentRequirements: environmentRequirements}
		if !ok {
			item.Reason = reason
		}
		return item
	}
	modelCapability := func(id string, ok bool, reason, requirement string) nativeCapability {
		item := nativeCapability{ID: id, Version: nativeCapabilityVersion, Available: ok, Status: status(ok), HealthCheck: "operator-verified model deployment capability"}
		if requirement != "" {
			item.ModelRequirements = []string{requirement}
		}
		if !ok {
			item.Reason = reason
		}
		return item
	}
	environmentRequirement := []string{environment}
	if environment == "local" {
		environmentRequirement = []string{runtime.GOOS}
	}
	terminalEnvironment := []string{"linux"}
	canUpload := nativeCanUploadArtifact(task)
	officeAvailable := capabilityToolAvailable("read_document", available)
	pdfAvailable := officeAvailable && pdfTextAvailable
	pdfCapability := nativeCapability{ID: "documents.pdf_text", Version: nativeCapabilityVersion, Available: pdfAvailable, Status: status(pdfAvailable), HealthCheck: "pdftotext executable availability checked on execution host", EnvironmentRequirements: environmentRequirement, Reason: unavailableReason(!pdfAvailable, "install pdftotext on the execution host; OCR is not supported")}
	return []nativeCapability{
		modelCapability("model.tool_calls", model.StreamingToolCalls, "configured model does not have verified streaming tool-call support", "streaming_tool_calls"),
		modelCapability("model.image_input", model.ImageInput, "configured model does not accept image input", "image_input"),
		{ID: "workspace.image_input", Version: nativeCapabilityVersion, Available: model.ImageInput && capabilityToolAvailable("read_image", available), Status: status(model.ImageInput && capabilityToolAvailable("read_image", available)), HealthCheck: "image reader, execution host limits and configured model capability checked", ModelRequirements: []string{"image_input"}, EnvironmentRequirements: environmentRequirement, Reason: unavailableReason(!model.ImageInput || !capabilityToolAvailable("read_image", available), "image input requires a vision model and read_image tool")},
		capability("workspace.read", "read_file", "file reading is not exposed for this run", "environment root opened and read tool registered", nil, nil, environmentRequirement),
		capability("data.structured_read", "read_structured", "structured data reading is not exposed for this run", "CSV/JSON/JSONL parser registered with bounded scan and output", nil, nil, environmentRequirement),
		{ID: "documents.office_text", Version: nativeCapabilityVersion, Available: officeAvailable, Status: status(officeAvailable), HealthCheck: "DOCX/PPTX/XLSX parser registration checked", EnvironmentRequirements: environmentRequirement, Reason: unavailableReason(!officeAvailable, "Office document parsing is not exposed for this run")},
		pdfCapability,
		capability("workspace.write", "apply_patch", "file writing is not authorized for this run", "write permission and patch tool registration checked", []string{"write_files"}, nil, environmentRequirement),
		capability("process.shell", "shell", "shell execution is not authorized for this run", "shell permission and execution host initialized", []string{"shell"}, nil, environmentRequirement),
		capability("process.terminal", "terminal", "interactive terminal is not exposed for this execution environment or permission set", "PTY platform support and terminal tool registration checked", []string{"shell"}, nil, terminalEnvironment),
		capability("jobs.persistent", "persistent_job", "no persistent job service is configured for this run", "configured service credentials and persistent job tool registration checked", []string{"multica_jobs:allow_write"}, nil, []string{"multica_jobs"}),
		capability("integrations.mcp", "mcp_", "no approved MCP tools are enabled for this run", "MCP initialization and approved tool discovery completed", nil, []string{"tool_calls"}, environmentRequirement),
		capability("attachments.download", "multica_download_attachment", "attachment download requires file write permission", "run-scoped attachment authorization and execution environment import registered", []string{"task_attachment_access", "write_files"}, nil, environmentRequirement),
		capability("attachments.text_read", "multica_read_attachment", "attachment reading is not available for this run", "authorized attachment tool registered", []string{"task_attachment_access"}, nil, nil),
		capability("artifacts.upload", "multica_upload_artifact", "this run's delivery surface does not accept file uploads", "delivery surface and artifact upload tool registration checked", []string{"artifact_upload"}, nil, nil),
		{ID: "artifacts.channel_delivery", Version: nativeCapabilityVersion, Available: canUpload, Status: status(canUpload), HealthCheck: "current task delivery surface inspected", Reason: unavailableReason(!canUpload, "this run has no file-capable delivery surface")},
	}
}

func unavailableReason(unavailable bool, reason string) string {
	if unavailable {
		return reason
	}
	return ""
}

func capabilityToolAvailable(name string, tools map[string]bool) bool {
	if name == "mcp_" {
		for tool := range tools {
			if strings.HasPrefix(tool, name) {
				return true
			}
		}
		return false
	}
	return tools[name]
}

func nativeRequiredCapabilities(task Task) []string {
	required := append([]string(nil), task.RequiredCapabilities...)
	attachments := append([]ChatAttachmentMeta(nil), task.ChatMessageAttachments...)
	if task.QuickCreatePrompt != "" && len(task.QuickCreateSourceContext) > 0 {
		var snapshot struct {
			SourceIssue struct {
				Attachments []ChatAttachmentMeta `json:"attachments"`
			} `json:"source_issue"`
			CommentThread []struct {
				Attachments []ChatAttachmentMeta `json:"attachments"`
			} `json:"comment_thread"`
		}
		if json.Unmarshal(task.QuickCreateSourceContext, &snapshot) == nil {
			attachments = append(attachments, snapshot.SourceIssue.Attachments...)
			for _, comment := range snapshot.CommentThread {
				attachments = append(attachments, comment.Attachments...)
			}
		}
	}
	for _, attachment := range attachments {
		if strings.HasPrefix(strings.ToLower(attachment.ContentType), "image/") {
			required = append(required, "model.image_input")
			break
		}
	}
	sort.Strings(required)
	unique := required[:0]
	for _, id := range required {
		if id != "" && (len(unique) == 0 || unique[len(unique)-1] != id) {
			unique = append(unique, id)
		}
	}
	return unique
}

func checkNativeCapabilityRequirements(required []string, inventory []nativeCapability) error {
	byID := make(map[string]nativeCapability, len(inventory))
	for _, capability := range inventory {
		byID[capability.ID] = capability
	}
	var missing []string
	for _, id := range required {
		capability, exists := byID[id]
		if !exists {
			missing = append(missing, fmt.Sprintf("%s (not configured or unsupported capability identifier)", id))
			continue
		}
		if !capability.Available {
			reason := capability.Reason
			if reason == "" {
				reason = "health check did not confirm availability"
			}
			if capability.Status == "unknown" {
				reason = "availability is unknown: " + reason
			}
			missing = append(missing, fmt.Sprintf("%s: %s", id, reason))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("native run requirements are not satisfied: %s", strings.Join(missing, "; "))
}

func appendNativeServiceCapabilities(inventory []nativeCapability, config nativeruntime.Config, environment string, health map[string]tools.ServiceHealth) []nativeCapability {
	for _, service := range config.Services {
		status := "unknown"
		reason := "service is configured, but no generic health endpoint is defined"
		healthCheck := "service configuration inspected; health_path is not configured"
		if service.Name == "multica_jobs" && environment == "multica_jobs" {
			status = "available"
			reason = "remote execution environment health probe succeeded"
			healthCheck = "GET v1/environment succeeded on execution host"
		} else if probe, ok := health[service.Name]; ok {
			status = probe.Status
			reason = probe.Reason
			healthCheck = probe.Check
		}
		inventory = append(inventory, nativeCapability{
			ID: "integrations.service." + service.Name, Version: nativeCapabilityVersion,
			Available: status == "available", Status: status,
			RequiredPermissions: []string{"service:" + service.Name},
			ModelRequirements:   []string{"tool_calls"}, EnvironmentRequirements: []string{environment},
			HealthCheck: healthCheck,
			Reason:      unavailableReason(status != "available", reason),
		})
		if service.Name == "multica_jobs" {
			for i := range inventory {
				if inventory[i].ID == "jobs.persistent" {
					inventory[i].Available = status == "available"
					inventory[i].Status = status
					inventory[i].Reason = unavailableReason(status != "available", reason)
					inventory[i].HealthCheck = healthCheck
				}
			}
		}
	}
	return inventory
}

func formatNativeCapabilities(capabilities []nativeCapability) string {
	var b strings.Builder
	b.WriteString("Native capability inventory for this run (authoritative; do not assume unavailable capabilities):\n")
	for _, capability := range capabilities {
		state := capability.Status
		if !capability.Available {
			state += ": " + capability.Reason
		}
		fmt.Fprintf(&b, "- %s@%s: %s\n", capability.ID, capability.Version, state)
	}
	b.WriteString("If a required capability is unavailable, stop dependent work, report the specific missing capability and evidence, and do not retry with tools that cannot provide it.\n")
	return b.String()
}

func validateNativeToolInventory(capabilities llm.Capabilities, definitions []llm.Tool) error {
	if err := capabilities.Validate(); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(definitions))
	for _, definition := range definitions {
		if definition.Name == "" {
			return errors.New("native tool inventory contains an unnamed tool")
		}
		if _, exists := seen[definition.Name]; exists {
			return fmt.Errorf("native tool inventory contains duplicate tool %q", definition.Name)
		}
		seen[definition.Name] = struct{}{}
	}
	if len(definitions) > capabilities.MaxTools {
		return fmt.Errorf("native tool inventory has %d tools but the configured model allows %d; disable unused MCP tools or integrations", len(definitions), capabilities.MaxTools)
	}
	return nil
}

func (h *nativeToolHost) configureToolBudget(maxTools int) error {
	selected, omitted, err := selectNativeTools(h.task, h.allDefinitions(), maxTools)
	if err != nil {
		return err
	}
	h.selectedTools = selected
	h.exposedTools = make(map[string]struct{}, len(selected))
	for _, definition := range selected {
		h.exposedTools[definition.Name] = struct{}{}
	}
	h.toolSelectionReady = true
	if omitted > 0 {
		h.toolSelectionNote = fmt.Sprintf("Tool budget: exposed %d tools and omitted %d lower-priority tools. Selection follows task type and existing permissions; omitted tools are unavailable to this run.", len(selected), omitted)
	}
	return nil
}

func selectNativeTools(task Task, definitions []llm.Tool, maxTools int) ([]llm.Tool, int, error) {
	if maxTools <= 0 {
		return nil, 0, errors.New("configured model does not allow any tools")
	}
	type rankedTool struct {
		tool  llm.Tool
		rank  int
		order int
	}
	ranked := make([]rankedTool, 0, len(definitions))
	requiredTools := make(map[string]bool)
	for _, requirement := range task.RequiredCapabilities {
		for _, definition := range definitions {
			if nativeCapabilityRequiresTool(requirement, definition.Name) {
				requiredTools[definition.Name] = true
				break
			}
		}
	}
	for i, definition := range definitions {
		rank := nativeToolPriority(task, definition.Name)
		if requiredTools[definition.Name] {
			rank = 0
		}
		ranked = append(ranked, rankedTool{tool: definition, rank: rank, order: i})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].rank != ranked[j].rank {
			return ranked[i].rank < ranked[j].rank
		}
		return ranked[i].order < ranked[j].order
	})
	mandatory := 0
	for _, item := range ranked {
		if item.rank == 0 {
			mandatory++
		}
	}
	if mandatory > maxTools {
		return nil, 0, fmt.Errorf("native runtime requires %d task-critical tools but the configured model allows %d", mandatory, maxTools)
	}
	selected := ranked
	if len(selected) > maxTools {
		selected = selected[:maxTools]
	}
	selectedTools := make([]llm.Tool, len(selected))
	for i, item := range selected {
		selectedTools[i] = item.tool
	}
	return selectedTools, len(definitions) - len(selectedTools), nil
}

func nativeToolPriority(task Task, name string) int {
	switch name {
	case "read_rules", "read_file", "list_directory", "search_text", "native_runtime_info":
		return 0
	case "read_structured", "read_document", "read_image":
		return 3
	case "make_directory", "apply_patch", "shell", "job_output", "job_list", "job_search", "job_kill":
		return 1
	case "multica_get_issue", "multica_list_comments", "multica_list_projects", "multica_create_comment", "multica_update_issue_status":
		if task.IssueID != "" || task.ChatSessionID != "" {
			return 0
		}
		return 3
	case "multica_read_attachment", "multica_download_attachment":
		if len(task.IssueAttachments) > 0 || len(task.ChatMessageAttachments) > 0 || len(task.QuickCreateAttachmentIDs) > 0 || len(task.QuickCreateSourceContext) > 0 {
			return 0
		}
		return 4
	case "multica_upload_artifact":
		return 1
	case "multica_create_issue":
		if task.QuickCreatePrompt != "" {
			return 1
		}
		return 5
	case "multica_record_squad_evaluation":
		if task.IsLeaderTask {
			return 1
		}
		return 5
	case "load_skill":
		return 2
	case "terminal":
		return 4
	case "http_request", "persistent_job":
		return 3
	case "multica_read_context":
		if task.ChatSessionID != "" || task.AutopilotID != "" || task.QuickCreatePrompt != "" {
			return 2
		}
		return 5
	}
	if strings.HasPrefix(name, "mcp_") {
		return 3
	}
	if strings.HasPrefix(name, "multica_manage_") {
		return 5
	}
	return 4
}

func nativeCapabilityRequiresTool(capability, tool string) bool {
	if strings.HasPrefix(capability, "integrations.service.") {
		return tool == "http_request" || tool == "persistent_job"
	}
	switch capability {
	case "workspace.read":
		return tool == "read_file" || tool == "list_directory" || tool == "search_text" || tool == "read_rules"
	case "workspace.write":
		return tool == "apply_patch" || tool == "make_directory"
	case "process.shell":
		return tool == "shell" || tool == "job_output" || tool == "job_list" || tool == "job_search" || tool == "job_kill"
	case "process.terminal":
		return tool == "terminal"
	case "jobs.persistent":
		return tool == "persistent_job"
	case "integrations.mcp":
		return strings.HasPrefix(tool, "mcp_")
	case "attachments.download":
		return tool == "multica_download_attachment"
	case "attachments.text_read":
		return tool == "multica_read_attachment"
	case "artifacts.upload":
		return tool == "multica_upload_artifact"
	case "data.structured_read":
		return tool == "read_structured"
	case "documents.office_text", "documents.pdf_text":
		return tool == "read_document"
	case "workspace.image_input":
		return tool == "read_image"
	default:
		return false
	}
}

func nativeCapabilityJSON(capabilities []nativeCapability) json.RawMessage {
	raw, _ := json.Marshal(capabilities)
	return raw
}
