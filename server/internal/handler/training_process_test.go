package handler

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

func trainingProcessScope(t *testing.T, connectors ...string) (ontologyMaterialTestScope, map[string]any) {
	t.Helper()
	s, c := publicationScope(t)
	if slices.Contains(connectors, ontologyexec.DeploymentStatus) {
		input := reviewedCandidateInput(c)
		for i := range input.Artifacts {
			if input.Artifacts[i].Name == "m2-behavior-model.yaml" {
				input.Artifacts[i].Content = strings.Replace(input.Artifacts[i].Content, "events: [OwnerAssigned]}]", "events: [OwnerAssigned]}, {name: ReadDeployment, cn_name: Deployment status, type: 查询, object: RepairOrder, params: [], returns: [], writes: []}]", 1)
			}
		}
		var changed service.OntologyCandidate
		testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, input, "extractionId", c.ExtractionID)).Want(201).JSON(&changed)
		testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(changed), "extractionId", c.ExtractionID)).Want(201).JSON(&c)
	}
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	decidePublication(t, s, c, preparePublicationReview(t, s, c), "approve", 200)
	for _, table := range []string{"ontology_role_binding", "ontology_run_binding", "training_process", "training_process_revision", "training_process_task", "training_process_issue", "training_process_handoff", "training_iteration"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	runtime := dbfx.Runtime(t, "Training process runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	agent := dbfx.Agent(t, "Training lead", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	squad := dbfx.Squad(t, "Existing training squad", agent, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
	var pub service.OntologyPublication
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).JSON(&pub)
	role := map[string]any{"squad_id": squad, "agent_id": agent, "extraction_id": c.ExtractionID, "version": 1, "content_digest": pub.ContentDigest, "role": "Training", "element_ids": []string{c.Elements[0].ID}, "modules": []any{}, "expected_revision": 0, "client_token": uuid.NewString(), "state": "active"}
	if len(connectors) != 0 {
		var ids []string
		var mappings []service.OntologyBehaviorMapping
		for _, connector := range connectors {
			behavior := "assign_owner"
			if connector == ontologyexec.DeploymentStatus {
				behavior = "ReadDeployment"
			}
			for _, element := range c.Elements {
				if element.Name == behavior && element.Section == "behaviors" {
					ids = append(ids, element.ID)
					mappings = append(mappings, service.OntologyBehaviorMapping{BehaviorID: element.ID, ConnectorVersion: connector})
					break
				}
			}
		}
		if len(mappings) != len(connectors) {
			t.Fatal("missing mapped behavior in test publication")
		}
		role["element_ids"], role["behavior_mappings"] = ids, mappings
	}
	binding := testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, role)).Want(201).Map()
	return s, map[string]any{"name": "Inspect repair models", "squad_id": squad, "owner_id": s.owner, "binding_ids": []string{binding["id"].(string)}, "objective": map[string]any{"goal": "Detect damaged parts", "scope": "Repair images", "success_criteria": "Recall >= 95%", "evaluation_protocol": "Fixed held-out split; evaluator v1; CPU"}, "expected_revision": 0, "client_token": uuid.NewString(), "reason": "Initial business objective"}
}

func TestTrainingProcessPinsObjectivesAndRequiresHumanG1(t *testing.T) {
	s, input := trainingProcessScope(t)
	created := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	id := created["id"].(string)
	if created["stage"] != "objectives" || created["blocked_reason"] != "g1_not_requested" {
		t.Fatalf("missing G1 gate: %v", created)
	}
	retry := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	if retry["id"] != id {
		t.Fatal("create retry duplicated the process")
	}
	request := map[string]any{"expected_revision": 1, "content_digest": created["content_digest"], "client_token": uuid.NewString()}
	pending := testutil.Call(t, testHandler.RequestTrainingProcessReview, s.request("POST", "/", s.owner, request, "processId", id)).Want(201).Map()
	if pending["waiting_for_reviewer"] != true {
		t.Fatal("unconfigured reviewer must wait")
	}
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	request["client_token"] = uuid.NewString()
	pending = testutil.Call(t, testHandler.RequestTrainingProcessReview, s.request("POST", "/", s.owner, request, "processId", id)).Want(201).Map()
	decision := map[string]any{"action": "approve", "content_digest": pending["content_digest"], "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed exact objectives and evaluation protocol", "confirmed": true}
	testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.member, decision, "processId", id, "reviewId", pending["id"].(string))).Want(403)
	testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.owner, decision, "processId", id, "reviewId", pending["id"].(string))).Want(200)
	testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.owner, decision, "processId", id, "reviewId", pending["id"].(string))).Want(200)
	ready := testutil.Call(t, testHandler.GetTrainingProcess, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if ready["stage"] != "data_preparation" || ready["blocked_reason"] != "" {
		t.Fatalf("G1 did not unlock the next stage: %v", ready)
	}
}

func approveTrainingProcess(t *testing.T, s ontologyMaterialTestScope, p map[string]any) map[string]any {
	t.Helper()
	review := testutil.Call(t, testHandler.RequestTrainingProcessReview, s.request("POST", "/", s.owner, map[string]any{"expected_revision": p["revision"], "content_digest": p["content_digest"], "client_token": uuid.NewString()}, "processId", p["id"].(string))).Want(201).Map()
	testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.owner, map[string]any{"action": "approve", "content_digest": review["content_digest"], "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed exact training goal and protocol", "confirmed": true}, "processId", p["id"].(string), "reviewId", review["id"].(string))).Want(200)
	return review
}
func TestTrainingProcessInvalidatesOnlyChangedObjectiveAndRetainsEvidence(t *testing.T) {
	s, input := trainingProcessScope(t)
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	id := p["id"].(string)
	review := approveTrainingProcess(t, s, p)
	input["name"] = "Renamed training effort"
	input["expected_revision"] = 1
	input["client_token"] = uuid.NewString()
	input["reason"] = "Clarify the display name"
	meta := testutil.Call(t, testHandler.ReviseTrainingProcess, s.request("POST", "/", s.owner, input, "processId", id)).Want(201).Map()
	if meta["content_digest"] != p["content_digest"] || meta["stage"] != "data_preparation" {
		t.Fatalf("metadata changed objective authority: %v", meta)
	}
	objective := input["objective"].(map[string]any)
	objective["success_criteria"] = "Recall >= 98%"
	input["expected_revision"] = 2
	input["client_token"] = uuid.NewString()
	input["reason"] = "Raise acceptance recall"
	next := testutil.Call(t, testHandler.ReviseTrainingProcess, s.request("POST", "/", s.owner, input, "processId", id)).Want(201).Map()
	if next["content_digest"] == p["content_digest"] || next["stage"] != "objectives" || next["blocked_reason"] != "g1_invalidated" {
		t.Fatalf("changed objective reused G1: %v", next)
	}
	historical := next["reviews"].([]any)[0].(map[string]any)
	if historical["id"] != review["id"] || historical["state"] != "invalidated" || historical["evidence"].(map[string]any)["name"] != p["name"] {
		t.Fatalf("lost original evidence: %v", historical)
	}
	testutil.Call(t, testHandler.ReviseTrainingProcess, s.request("POST", "/", s.member, input, "processId", id)).Want(403)
	input["client_token"] = uuid.NewString()
	testutil.Call(t, testHandler.ReviseTrainingProcess, s.request("POST", "/", s.owner, input, "processId", id)).Want(409)
	history := testutil.Call(t, testHandler.ListTrainingProcessHistory, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if len(history["items"].([]any)) != 3 {
		t.Fatal("revisions were overwritten")
	}
}
func TestTrainingProcessG1RefusalAndRevocationBlockProgress(t *testing.T) {
	for _, action := range []string{"reject", "return", "revoke", "reviewer_removed", "member_removed"} {
		t.Run(action, func(t *testing.T) {
			s, input := trainingProcessScope(t)
			assignPublicationReviewer(t, s, "G1", 0, s.owner)
			p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
			id := p["id"].(string)
			request := map[string]any{"expected_revision": 1, "content_digest": p["content_digest"], "client_token": uuid.NewString()}
			review := testutil.Call(t, testHandler.RequestTrainingProcessReview, s.request("POST", "/", s.owner, request, "processId", id)).Want(201).Map()
			if action == "reviewer_removed" {
				assignPublicationReviewer(t, s, "G1", 1, s.member)
			} else if action == "member_removed" {
				dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", s.ws, s.owner)
			} else {
				decision := map[string]any{"action": action, "content_digest": review["content_digest"], "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed current evidence", "confirmed": true}
				if action == "revoke" {
					decision["action"] = "approve"
					testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.owner, decision, "processId", id, "reviewId", review["id"].(string))).Want(200)
					decision["action"] = "revoke"
					decision["expected_event"] = 2
					decision["client_token"] = uuid.NewString()
				}
				testutil.Call(t, testHandler.DecideTrainingProcessReview, s.request("POST", "/", s.owner, decision, "processId", id, "reviewId", review["id"].(string))).Want(200)
			}
			view := testutil.Call(t, testHandler.GetTrainingProcess, s.request("GET", "/", s.member, nil, "processId", id)).Want(200).Map()
			if view["stage"] != "objectives" || view["blocked_reason"] == "" {
				t.Fatalf("%s allowed progression: %v", action, view)
			}
		})
	}
}
func TestTrainingProcessRejectsMachineAndForeignWorkspace(t *testing.T) {
	s, input := trainingProcessScope(t)
	req := s.request("POST", "/", s.owner, input)
	testutil.WithHeaders(req, "X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.CreateTrainingProcess, req).Want(403)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetTrainingProcess, other.request("GET", "/", other.owner, nil, "processId", p["id"].(string))).Want(404)
	input["binding_ids"] = []string{uuid.NewString()}
	input["client_token"] = uuid.NewString()
	testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(404)
}

func TestTrainingProcessRealClaimInheritsFixedContextAndRejectsChangedGoal(t *testing.T) {
	s, input := trainingProcessScope(t)
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	id := p["id"].(string)
	agent := p["roles"].([]any)[0].(map[string]any)["agent_id"].(string)
	var runtime string
	dbfx.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", agent).Scan(&runtime)
	issue := dbfx.Issue(t, "Training process coordination", map[string]any{"workspace_id": s.ws})
	task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": input["squad_id"]})
	link := map[string]any{"task_id": task, "expected_revision": 1, "client_token": uuid.NewString()}
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, link, "processId", id)).Want(201)
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, link, "processId", id)).Want(201)
	changedLink := map[string]any{"task_id": task, "expected_revision": 2, "client_token": link["client_token"]}
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, changedLink, "processId", id)).Want(409)

	claim := func() *AgentTaskResponse {
		req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
		req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
		var response struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(req, "runtimeId", runtime)).Want(200).JSON(&response)
		return response.Task
	}
	if got := claim(); got != nil {
		t.Fatal("claimed a training process run without G1")
	}
	approveTrainingProcess(t, s, p)
	dbfx.Exec(t, "UPDATE agent_task_queue SET fire_at=now()-interval '1 second' WHERE id=$1", task)
	// A normal role revision must not silently replace an active process pin.
	var roles struct {
		Items []service.OntologyRoleBinding `json:"items"`
	}
	testutil.Call(t, testHandler.ListOntologyRoleBindings, s.request("GET", "/", s.owner, nil)).Want(200).JSON(&roles)
	binding := roles.Items[0].Input
	binding.Role = "Changed role for future processes"
	binding.ExpectedRevision = 1
	binding.ClientToken = uuid.NewString()
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, binding)).Want(201)
	got := claim()
	if got == nil || got.Ontology == nil || got.Ontology.TrainingProcess == nil {
		t.Fatal("G1-approved run lost its training process context")
	}
	if got.Ontology.TrainingProcess.ID != id || got.Ontology.TrainingProcess.ContentDigest != p["content_digest"] || got.Ontology.Consumer.Role != "Training" || got.Ontology.TrainingProcess.Objective.Goal != "Detect damaged parts" {
		t.Fatalf("run did not inherit fixed objectives and role: %+v", got.Ontology)
	}
	// New runs of the same issue inherit the business context without a
	// caller-supplied process ID or another manual association.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	nextTask := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": input["squad_id"]})
	next := claim()
	if next == nil || next.ID != nextTask || next.Ontology == nil || next.Ontology.TrainingProcess == nil || next.Ontology.TrainingProcess.ID != id {
		t.Fatal("follow-up run lost the issue's fixed training context")
	}
	got = next
	task = nextTask
	objective := input["objective"].(map[string]any)
	objective["evaluation_protocol"] = "Changed split and evaluator v2"
	input["expected_revision"] = 1
	input["client_token"] = uuid.NewString()
	input["reason"] = "Change evaluation protocol"
	testutil.Call(t, testHandler.ReviseTrainingProcess, s.request("POST", "/", s.owner, input, "processId", id)).Want(201)
	start := newDaemonTokenRequest("POST", "/", map[string]any{"runtime_id": runtime, "dispatched_at": *got.DispatchedAt}, s.ws, runtimeDaemonID(t, runtime))
	testutil.Call(t, testHandler.StartTask, testutil.WithURLParams(start, "taskId", task)).Want(409)
	consumer := s.request("GET", "/", s.owner, nil)
	consumer.Header.Set("Authorization", "Bearer "+got.AuthToken)
	testutil.WithHeaders(consumer, "X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent)
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumer).Want(409)
}

func TestTrainingProcessConcurrentRevisionsUseExactExpectedRevision(t *testing.T) {
	s, input := trainingProcessScope(t)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	id := p["id"].(string)
	results := make(chan int, 2)
	for _, name := range []string{"First concurrent edit", "Second concurrent edit"} {
		revision := make(map[string]any, len(input))
		for key, value := range input {
			revision[key] = value
		}
		revision["name"], revision["expected_revision"], revision["client_token"] = name, 1, uuid.NewString()
		request := s.request("POST", "/", s.owner, revision, "processId", id)
		go func() {
			recorder := httptest.NewRecorder()
			testHandler.ReviseTrainingProcess(recorder, request)
			results <- recorder.Code
		}()
	}
	first, second := <-results, <-results
	if !(first == 201 && second == 409 || first == 409 && second == 201) {
		t.Fatalf("concurrent revisions returned %d and %d", first, second)
	}
	history := testutil.Call(t, testHandler.ListTrainingProcessHistory, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if len(history["items"].([]any)) != 2 {
		t.Fatal("a concurrent edit overwrote or duplicated a revision")
	}
}

func TestTrainingProcessApprovedReviewerLossAndExpiryBlockProgress(t *testing.T) {
	for _, change := range []string{"reviewer_removed", "expired"} {
		t.Run(change, func(t *testing.T) {
			s, input := trainingProcessScope(t)
			assignPublicationReviewer(t, s, "G1", 0, s.owner)
			p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
			review := approveTrainingProcess(t, s, p)
			if change == "reviewer_removed" {
				assignPublicationReviewer(t, s, "G1", 1, s.member)
			} else {
				dbfx.Exec(t, "UPDATE stage_review SET expires_at=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2", s.ws, review["id"])
			}
			view := testutil.Call(t, testHandler.GetTrainingProcess, s.request("GET", "/", s.owner, nil, "processId", p["id"].(string))).Want(200).Map()
			if view["stage"] != "objectives" || view["blocked_reason"] == "" {
				t.Fatalf("%s reused an unavailable approval", change)
			}
		})
	}
}
