package handler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTrainingHandoffReachedThroughActualClaim(t *testing.T) {
	s, in := trainingProcessScope(t)
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	squad := in["squad_id"].(string)
	role := in["binding_ids"].([]string)[0]
	first := testutil.Call(t, testHandler.ListOntologyRoleBindings, s.request("GET", "/", s.owner, nil)).Want(200).Map()["items"].([]any)[0].(map[string]any)
	roleInput := first["input"].(map[string]any)
	runtime := dbfx.Runtime(t, "Data preparation runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.member})
	agent := dbfx.Agent(t, "Data preparation member", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.member})
	dbfx.Insert(t, "squad_member", map[string]any{"squad_id": squad, "member_id": agent, "member_type": "agent"})
	roleInput["agent_id"], roleInput["role"], roleInput["client_token"] = agent, "Data preparation", uuid.NewString()
	second := testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, roleInput)).Want(201).Map()
	in["binding_ids"] = []string{role, second["id"].(string)}
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, in)).Want(201).Map()
	g1 := approveTrainingProcess(t, s, p)
	id := p["id"].(string)
	params := []string{"processId", id}
	issue := dbfx.Issue(t, "Prepare data after approved objectives", map[string]any{"workspace_id": s.ws})
	task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad,
		"accountable_user_id": s.member, "originator_user_id": s.member})
	link := map[string]any{"task_id": task, "expected_revision": 1, "client_token": uuid.NewString()}
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, link, params...)).Want(201)

	body := map[string]any{"task_id": task, "expected_revision": 1, "client_token": uuid.NewString(), "next_work": "Verify the reviewed dataset delivery."}
	offer := testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, body, params...)).Want(201).Map()
	if offer["state"] != "offered" || offer["recipient_user_id"] != s.member || offer["g1_review_id"] != g1["id"] {
		t.Fatalf("handoff omitted fixed authority or recipient: %v", offer)
	}
	replay := testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, body, params...)).Want(201).Map()
	if replay["id"] != offer["id"] {
		t.Fatal("retry duplicated the handoff")
	}
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.ListTrainingHandoffs, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	foreignSquad := dbfx.Squad(t, "Another squad using the same agent", agent, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
	foreignIssue := dbfx.Issue(t, "Another squad's data", map[string]any{"workspace_id": s.ws})
	foreignTask := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": foreignIssue, "squad_id": foreignSquad,
		"status": "completed", "accountable_user_id": s.member, "originator_user_id": s.member})
	testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, map[string]any{
		"task_id": foreignTask, "expected_revision": 1, "client_token": uuid.NewString(), "next_work": "Use another squad's task",
	}, params...)).Want(409)

	req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
	req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
	claim := testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(req, "runtimeId", runtime)).Want(200).Map()["task"].(map[string]any)
	if claim["id"] != task {
		t.Fatalf("wrong recipient claim: %v", claim["id"])
	}
	consumer := s.request("GET", "/", s.member, nil)
	testutil.WithHeaders(consumer, "Authorization", "Bearer "+claim["auth_token"].(string), "X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent)
	roleView := testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumer).Want(200).Map()
	handoff, _ := roleView["training_process"].(map[string]any)["handoff"].(map[string]any)
	if handoff["id"] != offer["id"] || handoff["g1_review_id"] != g1["id"] || handoff["stage"] != "data_preparation" {
		t.Fatalf("consumer did not receive the fixed evidence and next stage: %v", handoff)
	}
	progress := roleView["training_process_progress"].(map[string]any)
	if progress["g1_review_id"] != g1["id"] || progress["dataset_state"] != "waiting" {
		t.Fatalf("recovery did not distinguish verified G1 from pending data: %v", progress)
	}
	fresh := &Handler{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter}
	recovered := testutil.Call(t, fresh.GetTaskOntologyRoleConsumer, consumer).Want(200).Map()["training_process_progress"].(map[string]any)
	if recovered["handoff_id"] != offer["id"] || recovered["dataset_state"] != "waiting" {
		t.Fatalf("a new handler lost the fixed handoff or live state: %v", recovered)
	}
	history := testutil.Call(t, testHandler.ListTrainingHandoffs, s.request("GET", "/", s.owner, nil, params...)).Want(200).Map()["items"].([]any)
	if len(history) != 1 || history[0].(map[string]any)["state"] != "claimed" {
		t.Fatalf("claim did not preserve the unique handoff receipt: %v", history)
	}

	otherIssue := dbfx.Issue(t, "Second handoff awaiting acceptance", map[string]any{"workspace_id": s.ws})
	pendingTask := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": otherIssue, "squad_id": squad,
		"accountable_user_id": s.member, "originator_user_id": s.member})
	link["task_id"], link["client_token"] = pendingTask, uuid.NewString()
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, link, params...)).Want(201)
	body["task_id"], body["client_token"] = pendingTask, uuid.NewString()
	pending := testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, body, params...)).Want(201).Map()
	decision := map[string]any{"action": "return", "reason": "The evidence needs resubmission", "client_token": uuid.NewString()}
	ids := append(params, "handoffId", pending["id"].(string))
	for range 2 {
		result := testutil.Call(t, testHandler.DecideTrainingHandoff, s.request("POST", "/", s.member, decision, ids...)).Want(200).Map()
		if result["state"] != "returned" {
			t.Fatalf("handoff was not returned to the process: %v", result)
		}
	}
	assignPublicationReviewer(t, s, "G1", 1, s.member)
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumer).Want(409)
	history = testutil.Call(t, testHandler.ListTrainingHandoffs, s.request("GET", "/", s.owner, nil, params...)).Want(200).Map()["items"].([]any)
	if history[1].(map[string]any)["blocked_reason"] != "basis_changed" || history[0].(map[string]any)["resolution_reason"] != decision["reason"] {
		t.Fatalf("revocation erased or silently reused handoff evidence: %v", history)
	}
}
