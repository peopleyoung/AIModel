package daemon

import (
	"encoding/json"
	"errors"

	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

type ontologyTaskBinding struct {
	TaskID       string               `json:"task_id"`
	Attempt      int32                `json:"attempt"`
	DispatchedAt string               `json:"dispatched_at"`
	Execution    *ontologyexec.Policy `json:"execution"`
}

// Apply this before preparing directories, connector brokers or skill files.
// The copy preserves the user's saved agent configuration.
func isolateOntologyTask(task Task) (Task, error) {
	if task.Ontology == nil {
		return task, nil
	}
	p := task.Ontology
	if p.Execution == nil || p.Execution.Contract != ontologyexec.Contract || p.TaskID != task.ID || p.Attempt != task.Attempt || p.DispatchedAt != task.DispatchedAt || task.Preannotation != nil {
		return task, errors.New("unsupported or mismatched ontology execution policy")
	}
	task.RemoteMCPConnections = nil
	task.PluginHookTools = nil
	task.ConnectedApps = nil
	task.Repos = nil
	task.ProjectResources = nil
	task.PriorSessionID = ""
	task.PriorWorkDir = ""
	if task.Agent != nil {
		copy := *task.Agent
		task.Agent = &copy
		copy.CustomEnv = nil
		copy.McpConfig = nil
		copy.RuntimeConfig = json.RawMessage(`{"write_files":false,"shell":false}`)
	}
	return task, nil
}
