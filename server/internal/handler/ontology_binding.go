package handler

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

func (h *Handler) ontologyBindings() *service.OntologyBindingService {
	return &service.OntologyBindingService{Queries: h.Queries, TxStarter: h.TxStarter}
}

func (h *Handler) PreviewOntologyRoleBinding(w http.ResponseWriter, r *http.Request) {
	ws, user, member, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	if !roleAllowed(member.Role, "owner", "admin") {
		writeError(w, 403, "workspace administrator required")
		return
	}
	var input service.OntologyRoleBindingInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	consumer, err := h.ontologyBindings().Preview(r.Context(), ws, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"consumer": consumer, "consumer_digest": service.OntologyConsumerDigest(consumer), "execution_enabled": false, "execution": service.OntologyBindingExecution(input, consumer)})
}

func (h *Handler) SaveOntologyRoleBinding(w http.ResponseWriter, r *http.Request) {
	ws, user, _, ok := h.ontologySourceMaterialAccess(w, r, true)
	if !ok {
		return
	}
	var input service.OntologyRoleBindingInput
	if !decodeCandidate(w, r, &input) {
		return
	}
	binding, err := h.ontologyBindings().Save(r.Context(), ws, parseUUID(user), input)
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 201, binding)
}

func (h *Handler) ListOntologyRoleBindings(w http.ResponseWriter, r *http.Request) {
	ws, user, member, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	if isMachineCredentialActor(r) {
		writeError(w, 403, "use the current run's role consumer")
		return
	}
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "unsupported binding query")
		return
	}
	items, err := h.ontologyBindings().List(r.Context(), ws, parseUUID(user))
	if err != nil {
		publicationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "can_manage": roleAllowed(member.Role, "owner", "admin")})
}

// GetTaskOntologyRoleConsumer takes its task identity from authenticated
// middleware; neither the model nor a human token may substitute that scope.
func (h *Handler) GetTaskOntologyRoleConsumer(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := h.ontologySourceMaterialAccess(w, r, false)
	if !ok {
		return
	}
	if r.Header.Get("X-Actor-Source") != "task_token" || len(r.URL.Query()) != 0 {
		writeError(w, 403, "active task credential required")
		return
	}
	id, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task_id")
	if !ok {
		return
	}
	task, err := h.Queries.GetAgentTask(r.Context(), id)
	if err != nil || task.AgentID.String() != r.Header.Get("X-Agent-ID") || (task.Status != "running" && task.Status != "dispatched") {
		writeError(w, 403, "active task credential required")
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	credential, err := h.Queries.GetTaskTokenByHash(r.Context(), auth.HashToken(token))
	if err != nil || !strings.HasPrefix(token, "mat_") || credential.TaskID != task.ID || credential.AgentID != task.AgentID || credential.WorkspaceID != ws ||
		!task.DispatchedAt.Valid || !credential.CreatedAt.Valid || credential.CreatedAt.Time.Before(task.DispatchedAt.Time) {
		writeError(w, 403, "active claim credential required")
		return
	}
	runtime, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID)
	if err != nil || runtime.WorkspaceID != ws || !runtime.OwnerID.Valid {
		writeError(w, 403, "run workspace unavailable")
		return
	}
	run, err := h.ontologyBindings().ResolveRun(r.Context(), ws, runtime.OwnerID, task, false)
	if err != nil || run == nil {
		writeError(w, 409, "role binding or published version unavailable")
		return
	}
	var training *service.TrainingExecutionView
	if run.TrainingProcess != nil && run.Execution != nil && slices.ContainsFunc(run.Execution.Behaviors, func(behavior ontologyexec.Behavior) bool {
		return behavior.Executable && behavior.ConnectorVersion == ontologyexec.TrainingSubmission
	}) {
		training, err = h.ontologyBehaviors().TrainingExecutionView(r.Context(), ws, auth.HashToken(token))
		if err != nil {
			ontologyBehaviorError(w, err)
			return
		}
	}
	var progress *service.TrainingHandoffProgress
	if run.TrainingProcess != nil && run.TrainingProcess.Handoff != nil {
		recovered, err := h.trainingDatasets().RecoverHandoff(r.Context(), ws, task, *run.TrainingProcess.Handoff)
		if err != nil {
			publicationError(w, err)
			return
		}
		progress = &recovered
	}
	writeJSON(w, 200, struct {
		*service.OntologyRunBinding
		*service.TrainingExecutionView
		Progress *service.TrainingHandoffProgress `json:"training_process_progress,omitempty"`
	}{run, training, progress})
}

func (h *Handler) appendOntologyClaim(r *http.Request, task db.AgentTaskQueue, runtime db.AgentRuntime, resp *AgentTaskResponse, useRefs bool) error {
	compatible := requestHasClientCapability(r, "ontology-behaviors-v1")
	run, err := h.ontologyBindings().ResolveRun(r.Context(), runtime.WorkspaceID, runtime.OwnerID, task, compatible)
	if err != nil {
		return err
	}
	isolate := run != nil
	if !isolate && (resp.PriorSessionID != "" || resp.PriorWorkDir != "") {
		isolate, err = h.Queries.OntologyResumeContainsBinding(r.Context(), db.OntologyResumeContainsBindingParams{
			WorkspaceID: runtime.WorkspaceID, AgentID: task.AgentID,
			SessionID: resp.PriorSessionID, WorkDir: resp.PriorWorkDir,
		})
		if err != nil {
			return err
		}
	}
	if isolate {
		// Role definitions must not inherit another dispatch's conversation or
		// generated skill files, including when leaving a bound squad.
		resp.PriorSessionID, resp.PriorWorkDir = "", ""
		resp.NewCommentsDeltaKnown, resp.IssueStateDeltaKnown = false, false
		resp.NewCommentCount, resp.NewCommentsSince, resp.IssueChangedFields = 0, "", nil
	}
	if run == nil {
		return nil
	}
	if !compatible {
		return fmt.Errorf("%w: update the daemon for ontology behavior restrictions", service.ErrOntologyExtractionConflict)
	}
	resp.Ontology = run
	skill := run.Skill()
	if useRefs {
		_, refs := service.BuildAgentSkillBundles([]service.AgentSkillData{skill})
		resp.Agent.SkillRefs = append(resp.Agent.SkillRefs, refs...)
	} else {
		resp.Agent.Skills = append(resp.Agent.Skills, skill)
	}
	resp.Agent.Instructions += "\n\n## Fixed business role\nRead the fixed definitions and mappings with multica_get_role_view. The task-scoped " + skill.Name + " skill and role.json retain the same audit snapshot. Use multica_execute_behavior only for the explicit mappings. Look up an uncertain operation with multica_get_behavior_operation before retrying the same operation ID. Raw APIs, shell, files and external integrations are disabled for this run. These definitions grant no additional tool, data, shell or credential permissions.\n"
	return nil
}
