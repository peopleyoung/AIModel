package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
	"github.com/multica-ai/multica/server/pkg/nativeruntime"
)

func TestNativeCapabilitiesReflectModelAndAuthorizedTools(t *testing.T) {
	definitions := []llm.Tool{
		{Name: "read_file"},
		{Name: "shell"},
		{Name: "mcp_labeling_create"},
		{Name: "multica_read_attachment"},
	}
	caps := llm.Capabilities{StreamingToolCalls: true, ImageInput: true, ContextTokens: 8192, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 8}
	got := nativeCapabilities(caps, definitions, "local", false, Task{})
	want := map[string]bool{
		"model.tool_calls":      true,
		"model.image_input":     true,
		"workspace.image_input": false,
		"workspace.read":        true,
		"data.structured_read":  false,
		"documents.office_text": false,
		"documents.pdf_text":    false,
		"workspace.write":       false,
		"process.shell":         true,
		"process.terminal":      false,
		"jobs.persistent":       false,
		"integrations.mcp":      true,
		"attachments.text_read": true,
		"artifacts.upload":      false,
	}
	for _, capability := range got {
		if capability.ID == "" || capability.Version == "" || capability.Status == "" || capability.HealthCheck == "" {
			t.Errorf("%+v is missing capability metadata", capability)
		}
		if capability.Available != want[capability.ID] {
			t.Errorf("%s availability=%t, want %t", capability.ID, capability.Available, want[capability.ID])
		}
		if !capability.Available && capability.Reason == "" {
			t.Errorf("%s is unavailable without an explanation", capability.ID)
		}
	}
	image := capabilityByID(t, got, "model.image_input")
	if strings.Join(image.ModelRequirements, ",") != "image_input" {
		t.Fatalf("image model requirements=%v", image.ModelRequirements)
	}
	write := capabilityByID(t, got, "workspace.write")
	if strings.Join(write.RequiredPermissions, ",") != "write_files" {
		t.Fatalf("write permissions=%v", write.RequiredPermissions)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "token") || !strings.Contains(string(raw), "pdftotext") {
		t.Fatalf("capability manifest is invalid or exposed secret material: %s, %v", raw, err)
	}
}

func TestWorkspaceImageCapabilityRequiresVisionModelAndTool(t *testing.T) {
	caps := llm.Capabilities{StreamingToolCalls: true, ImageInput: true, ContextTokens: 8192, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 8}
	definitions := []llm.Tool{{Name: "read_image"}}
	got := nativeCapabilities(caps, definitions, "local", false, Task{})
	if capabilityByID(t, got, "workspace.image_input").Status != "available" {
		t.Fatal("workspace image capability should be available")
	}
	caps.ImageInput = false
	got = nativeCapabilities(caps, definitions, "local", false, Task{})
	if capabilityByID(t, got, "workspace.image_input").Status != "unavailable" {
		t.Fatal("workspace image capability ignored the model requirement")
	}
}

func capabilityByID(t *testing.T, capabilities []nativeCapability, id string) nativeCapability {
	t.Helper()
	for _, capability := range capabilities {
		if capability.ID == id {
			return capability
		}
	}
	t.Fatalf("capability %q missing", id)
	return nativeCapability{}
}

func TestNativeRequiredCapabilitiesUseStructuredClaimAndImageMetadata(t *testing.T) {
	task := Task{
		RequiredCapabilities: []string{"workspace.write", "workspace.write"},
		ChatMessageAttachments: []ChatAttachmentMeta{
			{ID: "text", ContentType: "text/plain"},
			{ID: "image", ContentType: "IMAGE/PNG"},
		},
		IssueAttachments: []ChatAttachmentMeta{{ID: "issue-image", ContentType: "image/jpeg"}},
	}
	got := nativeRequiredCapabilities(task)
	want := []string{"model.image_input", "workspace.write"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("requirements=%v, want %v", got, want)
	}
	if got := nativeRequiredCapabilities(Task{}); len(got) != 0 {
		t.Fatalf("legacy task without structured requirements was changed: %v", got)
	}
	if got := nativeRequiredCapabilities(Task{IssueID: "issue", IssueAttachments: task.IssueAttachments}); len(got) != 0 {
		t.Fatalf("on-demand dataset images must not require vision for coordination or download: %v", got)
	}
	quickCreate := Task{QuickCreatePrompt: "create from captured context", QuickCreateSourceContext: json.RawMessage(`{"source_issue":{"attachments":[]},"comment_thread":[{"attachments":[{"id":"image","content_type":"image/png"}]}]}`)}
	if got := nativeRequiredCapabilities(quickCreate); strings.Join(got, ",") != "model.image_input" {
		t.Fatalf("quick-create image requirements=%v", got)
	}
}

func TestCheckNativeCapabilityRequirementsReportsSpecificBlockers(t *testing.T) {
	inventory := []nativeCapability{
		{ID: "model.image_input", Version: "1", Available: false, Status: "unavailable", Reason: "configured model does not accept image input"},
		{ID: "workspace.write", Version: "1", Available: true, Status: "available"},
	}
	for _, test := range []struct {
		name     string
		required []string
		wantErr  string
	}{
		{name: "available", required: []string{"workspace.write"}},
		{name: "model mismatch", required: []string{"model.image_input"}, wantErr: "configured model does not accept image input"},
		{name: "unknown requirement", required: []string{"annotation.cvat"}, wantErr: "not configured or unsupported capability identifier"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := checkNativeCapabilityRequirements(test.required, inventory)
			if test.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error=%v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestNativeServiceCapabilityRemainsUnknownWithoutHealthContract(t *testing.T) {
	inventory := appendNativeServiceCapabilities(nil, nativeruntime.Config{Services: []nativeruntime.Service{{Name: "labeling", AllowWrite: true}}}, "local", nil)
	if len(inventory) != 1 || inventory[0].Available || inventory[0].Status != "unknown" {
		t.Fatalf("configured service was incorrectly considered healthy: %+v", inventory)
	}
	err := checkNativeCapabilityRequirements([]string{"integrations.service.labeling"}, inventory)
	if err == nil || !strings.Contains(err.Error(), "availability is unknown") || !strings.Contains(err.Error(), "no generic health endpoint") {
		t.Fatalf("unknown health requirement error=%v", err)
	}
}

func TestRequiredCapabilityPromotesOnlyOneMatchingConnectorTool(t *testing.T) {
	task := Task{RequiredCapabilities: []string{"integrations.mcp"}}
	definitions := []llm.Tool{{Name: "mcp_a"}, {Name: "mcp_b"}, {Name: "read_file"}, {Name: "native_runtime_info"}}
	selected, omitted, err := selectNativeTools(task, definitions, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 3 || omitted != 1 {
		t.Fatalf("selected=%v omitted=%d", selected, omitted)
	}
	mcpCount := 0
	for _, definition := range selected {
		if strings.HasPrefix(definition.Name, "mcp_") {
			mcpCount++
		}
	}
	if mcpCount != 1 {
		t.Fatalf("required MCP capability caused %d MCP tools to become mandatory", mcpCount)
	}
}

func TestValidateNativeToolInventory(t *testing.T) {
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 8192, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 2}
	for _, test := range []struct {
		name string
		defs []llm.Tool
		want string
	}{
		{name: "within limit", defs: []llm.Tool{{Name: "read_file"}, {Name: "shell"}}},
		{name: "duplicate name", defs: []llm.Tool{{Name: "read_file"}, {Name: "read_file"}}, want: `duplicate tool "read_file"`},
		{name: "unnamed tool", defs: []llm.Tool{{Name: ""}}, want: "unnamed tool"},
		{name: "over limit", defs: []llm.Tool{{Name: "one"}, {Name: "two"}, {Name: "three"}}, want: "has 3 tools but the configured model allows 2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateNativeToolInventory(caps, test.defs)
			if test.want == "" && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
			if test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("error=%v, want substring %q", err, test.want)
			}
		})
	}
}

func TestSelectNativeToolsKeepsTaskCriticalToolsWithinBudget(t *testing.T) {
	task := Task{IssueID: "issue", ChatMessageAttachments: []ChatAttachmentMeta{{ID: "image", ContentType: "image/png"}}}
	definitions := []llm.Tool{
		{Name: "multica_manage_agent"},
		{Name: "multica_get_issue"},
		{Name: "read_file"},
		{Name: "multica_create_comment"},
		{Name: "native_runtime_info"},
		{Name: "multica_read_attachment"},
		{Name: "multica_manage_squad"},
		{Name: "search_text"},
	}
	selected, omitted, err := selectNativeTools(task, definitions, 6)
	if err != nil {
		t.Fatal(err)
	}
	if omitted != 2 || len(selected) != 6 {
		t.Fatalf("selected=%d omitted=%d", len(selected), omitted)
	}
	got := map[string]bool{}
	for _, definition := range selected {
		got[definition.Name] = true
	}
	for _, required := range []string{"read_file", "search_text", "native_runtime_info", "multica_get_issue", "multica_create_comment", "multica_read_attachment"} {
		if !got[required] {
			t.Errorf("task-critical tool %q was omitted: %v", required, got)
		}
	}
	if got["multica_manage_agent"] || got["multica_manage_squad"] {
		t.Fatalf("unneeded management tools consumed the task budget: %v", got)
	}
}

func TestSelectNativeToolsRejectsBudgetBelowTaskCriticalSet(t *testing.T) {
	_, _, err := selectNativeTools(Task{IssueID: "issue"}, []llm.Tool{
		{Name: "read_file"}, {Name: "search_text"}, {Name: "native_runtime_info"},
		{Name: "multica_get_issue"}, {Name: "multica_create_comment"},
	}, 4)
	if err == nil || !strings.Contains(err.Error(), "requires 5 task-critical tools") {
		t.Fatalf("budget error=%v", err)
	}
}

func TestNativeToolHostRejectsCallsOutsideSelectedInventory(t *testing.T) {
	host := &nativeToolHost{toolSelectionReady: true, exposedTools: map[string]struct{}{"read_file": {}}}
	_, err := host.Execute(nil, llm.ToolCall{Name: "multica_manage_agent"})
	if err == nil || !strings.Contains(err.Error(), "not enabled for this task") {
		t.Fatalf("unexposed tool error=%v", err)
	}
}

func TestFormatNativeCapabilitiesExplainsBlockersAndStopsRetries(t *testing.T) {
	got := formatNativeCapabilities([]nativeCapability{{ID: "model.image_input", Available: false, Reason: "configured model does not accept image input"}})
	for _, want := range []string{"model.image_input", "configured model does not accept image input", "do not retry"} {
		if !strings.Contains(got, want) {
			t.Fatalf("capability instructions missing %q: %s", want, got)
		}
	}
}

func TestNativeCapabilityJSONIsStructured(t *testing.T) {
	got := nativeCapabilityJSON([]nativeCapability{{ID: "workspace.read", Version: "1", Available: true, Status: "available", HealthCheck: "registered"}})
	var decoded []nativeCapability
	if err := json.Unmarshal(got, &decoded); err != nil || len(decoded) != 1 || decoded[0].ID != "workspace.read" || !decoded[0].Available {
		t.Fatalf("invalid capability JSON %s: %+v, %v", got, decoded, err)
	}
}
