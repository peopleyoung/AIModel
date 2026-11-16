package daemon

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/pkg/llm"
	"github.com/multica-ai/multica/server/pkg/nativeruntime"
)

func TestNativeAcceptanceScenarioCapabilityContracts(t *testing.T) {
	model := llm.Capabilities{StreamingToolCalls: true, ImageInput: true, ContextTokens: 32768, MaxOutputTokens: 2048, MaxToolArgumentBytes: 65536, MaxTools: 32}
	for _, scenario := range []struct {
		name         string
		task         Task
		permissions  tools.Permissions
		environment  string
		services     nativeruntime.Config
		definitions  []llm.Tool
		requirements []string
	}{
		{
			name:         "YANG-12 data annotation",
			task:         Task{ChatSessionID: "chat", ChatMessageAttachments: []ChatAttachmentMeta{{ID: "frame", ContentType: "image/png"}}, RequiredCapabilities: []string{"workspace.image_input", "data.structured_read", "integrations.mcp"}},
			definitions:  []llm.Tool{{Name: "read_file"}, {Name: "read_structured"}, {Name: "read_image"}, {Name: "multica_read_attachment"}, {Name: "mcp_labeling"}, {Name: "native_runtime_info"}},
			requirements: []string{"workspace.image_input", "data.structured_read", "integrations.mcp"},
		},
		{
			name:         "code modification",
			task:         Task{IssueID: "issue", RequiredCapabilities: []string{"workspace.write", "process.shell"}},
			permissions:  tools.Permissions{WriteFiles: true, Shell: true},
			definitions:  []llm.Tool{{Name: "read_file"}, {Name: "apply_patch"}, {Name: "shell"}, {Name: "native_runtime_info"}},
			requirements: []string{"workspace.write", "process.shell"},
		},
		{
			name:         "batch files",
			task:         Task{RequiredCapabilities: []string{"data.structured_read"}},
			definitions:  []llm.Tool{{Name: "read_file"}, {Name: "read_structured"}, {Name: "native_runtime_info"}},
			requirements: []string{"data.structured_read"},
		},
		{
			name:         "remote training",
			task:         Task{RequiredCapabilities: []string{"jobs.persistent", "integrations.service.multica_jobs", "process.shell"}},
			environment:  "multica_jobs",
			services:     nativeruntime.Config{Services: []nativeruntime.Service{{Name: "multica_jobs", AllowWrite: true}}},
			permissions:  tools.Permissions{Shell: true},
			definitions:  []llm.Tool{{Name: "read_file"}, {Name: "shell"}, {Name: "persistent_job"}, {Name: "native_runtime_info"}},
			requirements: []string{"jobs.persistent", "integrations.service.multica_jobs", "process.shell"},
		},
		{
			name:         "approved web connector",
			task:         Task{RequiredCapabilities: []string{"integrations.mcp"}},
			definitions:  []llm.Tool{{Name: "read_file"}, {Name: "mcp_browser_click"}, {Name: "mcp_browser_read"}, {Name: "native_runtime_info"}},
			requirements: []string{"integrations.mcp"},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			inventory := nativeCapabilities(model, scenario.definitions, scenario.environment, false, scenario.task)
			inventory = appendNativeServiceCapabilities(inventory, scenario.services, scenario.environment, nil)
			if err := checkNativeCapabilityRequirements(scenario.requirements, inventory); err != nil {
				t.Fatalf("scenario preflight failed: %v", err)
			}
			selected, _, err := selectNativeTools(scenario.task, scenario.definitions, model.MaxTools)
			if err != nil {
				t.Fatal(err)
			}
			selectedNames := map[string]bool{}
			for _, definition := range selected {
				selectedNames[definition.Name] = true
			}
			for _, requirement := range scenario.task.RequiredCapabilities {
				matched := false
				for _, definition := range selected {
					if nativeCapabilityRequiresTool(requirement, definition.Name) {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("required capability %q did not retain an authorized tool; selected=%v", requirement, selectedNames)
				}
			}
		})
	}
}
