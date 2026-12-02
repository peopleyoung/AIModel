package handler

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTrainingProcessMigrationKeepsOtherProcessesPinned(t *testing.T) {
	s, input := trainingProcessScope(t)
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	squad := input["squad_id"].(string)
	runtime := dbfx.Runtime(t, "Migration recipient runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.member})
	agent := dbfx.Agent(t, "Migration recipient", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.member})
	dbfx.Insert(t, "squad_member", map[string]any{"squad_id": squad, "member_id": agent, "member_type": "agent"})
	first := testutil.Call(t, testHandler.ListOntologyRoleBindings, s.request("GET", "/", s.owner, nil)).Want(200).Map()["items"].([]any)[0].(map[string]any)
	secondInput := first["input"].(map[string]any)
	secondInput["agent_id"], secondInput["role"], secondInput["client_token"] = agent, "Data reviewer", uuid.NewString()
	second := testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, secondInput)).Want(201).Map()
	input["binding_ids"] = append(input["binding_ids"].([]string), second["id"].(string))
	created := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	approveTrainingProcess(t, s, created)
	input["client_token"] = uuid.NewString()
	peer := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	approveTrainingProcess(t, s, peer)
	params := []string{"processId", created["id"].(string)}
	extraction := created["extraction_id"].(string)
	issue := dbfx.Issue(t, "Verify dataset after migration", map[string]any{"workspace_id": s.ws})
	task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad,
		"accountable_user_id": s.member, "originator_user_id": s.member})
	testutil.Call(t, testHandler.LinkTrainingProcessTask, s.request("POST", "/", s.owner, map[string]any{
		"task_id": task, "expected_revision": 1, "client_token": uuid.NewString(),
	}, params...)).Want(201)
	offer := map[string]any{"task_id": task, "expected_revision": 1, "client_token": uuid.NewString(), "next_work": "Review data under the original version."}
	originalHandoff := testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, offer, params...)).Want(201).Map()
	get := func(item map[string]any) map[string]any {
		t.Helper()
		return testutil.Call(t, testHandler.GetTrainingProcess, s.request("GET", "/", s.owner, nil,
			"processId", item["id"].(string))).Want(200).Map()
	}
	var candidate struct {
		Candidate service.OntologyCandidate `json:"candidate"`
	}
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.owner, nil, "extractionId", extraction)).Want(200).JSON(&candidate)
	current := candidate.Candidate
	review := testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, map[string]any{
		"expected_revision": current.Revision, "candidate_digest": current.Digest, "base_version": 1, "client_token": uuid.NewString(),
	}, "extractionId", extraction))
	var nextReview service.OntologyPublicationReview
	review.Want(201).JSON(&nextReview)
	decidePublication(t, s, current, nextReview, "approve", 200)
	target := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil,
		"extractionId", extraction, "version", "2")).Want(200).Map()
	if before := get(created); before["version"] != float64(1) || before["stage"] != "data_preparation" {
		t.Fatalf("new publication replaced the process's fixed version: %v", before)
	}
	input = map[string]any{"expected_revision": 1, "target_version": 2, "target_digest": target["content_digest"]}
	preview := testutil.Call(t, testHandler.PreviewTrainingMigration, s.request("POST", "/", s.owner, input, params...)).Want(200).Map()
	if preview["compatible"] != true || preview["can_confirm"] != true {
		t.Fatalf("unchanged role definitions failed compatibility: %v", preview)
	}
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.PreviewTrainingMigration, other.request("POST", "/", other.owner, input, params...)).Want(404)
	peerParams := []string{"processId", peer["id"].(string)}
	peerPreview := testutil.Call(t, testHandler.PreviewTrainingMigration, s.request("POST", "/", s.owner, input, peerParams...)).Want(200).Map()
	input["preview_digest"] = preview["digest"]
	input["confirmed"] = true
	input["reason"] = "Reviewed both fixed versions and their gate impact"
	input["client_token"] = uuid.NewString()
	testutil.Call(t, testHandler.ConfirmTrainingMigration, s.request("POST", "/", s.member, input, params...)).Want(403)
	input["target_digest"] = created["ontology_digest"]
	testutil.Call(t, testHandler.ConfirmTrainingMigration, s.request("POST", "/", s.owner, input, params...)).Want(409)
	input["target_digest"] = target["content_digest"]
	for range 2 {
		migrated := testutil.Call(t, testHandler.ConfirmTrainingMigration, s.request("POST", "/", s.owner, input, params...)).Want(200).Map()["process"].(map[string]any)
		if migrated["version"] != float64(2) || migrated["revision"] != float64(2) ||
			migrated["stage"] != "objectives" || migrated["migration"] == nil {
			t.Fatalf("migration did not preserve its decision or require G1 again: %v", migrated)
		}
	}
	input["preview_digest"], input["client_token"] = peerPreview["digest"], uuid.NewString()
	testutil.Call(t, testHandler.ConfirmTrainingMigration, s.request("POST", "/", s.owner, input, peerParams...)).Want(409)

	migrated := get(created)
	approveTrainingProcess(t, s, migrated)
	offer["expected_revision"], offer["client_token"] = 2, uuid.NewString()
	offer["next_work"] = "Review data under the confirmed version."
	nextHandoff := testutil.Call(t, testHandler.CreateTrainingHandoff, s.request("POST", "/", s.owner, offer, params...)).Want(201).Map()
	if nextHandoff["id"] == originalHandoff["id"] || nextHandoff["ontology_version"] != float64(2) {
		t.Fatalf("handoff inherited the old ontology: %v", nextHandoff)
	}
	req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
	req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
	claim := testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(req, "runtimeId", runtime)).Want(200).Map()["task"].(map[string]any)
	consumer := s.request("GET", "/", s.member, nil)
	testutil.WithHeaders(consumer, "Authorization", "Bearer "+claim["auth_token"].(string), "X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent)
	view := testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumer).Want(200).Map()
	if view["consumer"].(map[string]any)["version"] != float64(2) ||
		view["training_process_progress"].(map[string]any)["handoff_id"] != nextHandoff["id"] {
		t.Fatalf("recipient did not resume on the confirmed role and handoff: %v", view)
	}

	if unaffected := get(peer); unaffected["version"] != float64(1) || unaffected["stage"] != "data_preparation" {
		t.Fatalf("migration affected another process's fixed authority: %v", unaffected)
	}
	draftInput := reviewedCandidateInput(current)
	for i := range draftInput.Artifacts {
		if draftInput.Artifacts[i].Name == "m1-object-model.yaml" {
			draftInput.Artifacts[i].Content = strings.Replace(draftInput.Artifacts[i].Content, "cn_name: Repair order", "cn_name: Repair request", 1)
		}
	}
	var draft, ready service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, draftInput, "extractionId", extraction)).Want(201).JSON(&draft)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(draft), "extractionId", extraction)).Want(201).JSON(&ready)
	var incompatibleReview service.OntologyPublicationReview
	testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, map[string]any{
		"expected_revision": ready.Revision, "candidate_digest": ready.Digest, "base_version": 2, "client_token": uuid.NewString(),
	}, "extractionId", extraction)).Want(201).JSON(&incompatibleReview)
	decidePublication(t, s, ready, incompatibleReview, "approve", 200)
	incompatible := testutil.Call(t, testHandler.PreviewTrainingMigration, s.request("POST", "/", s.owner, map[string]any{
		"expected_revision": 2, "target_version": 3, "target_digest": incompatibleReview.ContentDigest,
	}, params...)).Want(200).Map()
	if incompatible["compatible"] != false || incompatible["can_confirm"] != false || len(incompatible["changes"].([]any)) != 1 {
		t.Fatalf("effective ontology changes were treated as compatible: %v", incompatible)
	}

	var firstReview service.OntologyPublicationReview
	firstPublication := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil,
		"extractionId", extraction, "version", "1")).Want(200).Map()
	reviews := testutil.Call(t, testHandler.ListOntologyPublicationReviews, s.request("GET", "/", s.owner, nil,
		"extractionId", extraction)).Want(200).Map()["items"].([]any)
	for _, item := range reviews {
		raw := item.(map[string]any)
		if raw["id"] == firstPublication["review_id"] {
			firstReview.ID = raw["id"].(string)
			firstReview.ContentDigest = raw["content_digest"].(string)
		}
	}
	firstReview.Events = []service.StageReviewEvent{{Sequence: 2}}
	decidePublication(t, s, current, firstReview, "revoke", 200)
	if denied := get(peer); denied["blocked_reason"] != "binding_or_publication_unavailable" || denied["version"] != float64(1) || denied["reviews"].([]any)[0].(map[string]any)["state"] != "invalidated" {
		t.Fatalf("revocation failed to block the old process while keeping its lineage: %v", denied)
	}
	if unaffected := get(created); unaffected["version"] != float64(2) || unaffected["stage"] != "data_preparation" {
		t.Fatalf("revoking version 1 also revoked migrated version 2: %v", unaffected)
	}
}
