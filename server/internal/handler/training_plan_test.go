package handler

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/trainingexec"
)

func TestTrainingPlanG3ApprovalPinsConfigAndIsIndependentOfAuthorization(t *testing.T) {
	scope, process := trainingDatasetReadyProcess(t)
	id := process["id"].(string)
	params := []string{"processId", id}
	assignPublicationReviewer(t, scope, "G2", 0, scope.owner)
	record := managedTrainingDataset(t, scope, reviewedDatasetManifest(), false)
	input := trainingDatasetInput(record)
	dataset := testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, input, params...)).Want(201).Map()
	g2 := requestDatasetReview(t, scope, process, dataset)
	testutil.Call(t, testHandler.DecideTrainingDatasetReview, scope.request("POST", "/", scope.owner,
		map[string]any{"action": "approve", "content_digest": g2["content_digest"], "expected_event": 1, "client_token": uuid.NewString(), "reason": "Confirmed the exact G2 evidence", "confirmed": true},
		"processId", id, "reviewId", g2["id"].(string))).Want(200)
	old := testHandler.AssetTraining
	runner := &fakeTrainingExecutor{}
	testHandler.AssetTraining = &service.AssetTrainingService{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter, Transfers: testHandler.AssetTransfers, Executors: map[string]trainingexec.Executor{"test-runner": runner}, Root: t.TempDir(), PlanningConfigKeys: map[string][]string{"test-runner": {"epochs"}}, PlanningLimits: map[string]trainingexec.Resources{"test-runner": {CPUs: 4, MemoryMiB: 4096, GPUs: 0}}}
	t.Cleanup(func() { testHandler.AssetTraining = old })
	dbfx.Cleanup(t, "DELETE FROM training_plan_revision WHERE workspace_id=$1", scope.ws)
	body := map[string]any{"client_token": uuid.NewString(), "expected_revision": 0, "reason": "Set finite training plan",
		"spec":      map[string]any{"runner_id": "test-runner", "dataset": input.Dataset, "code_sha256": strings.Repeat("a", 64), "environment_sha256": strings.Repeat("b", 64), "config": map[string]any{"epochs": 2}, "output_name": "Defect detector", "timeout_seconds": 600},
		"resources": map[string]any{"cpus": 2, "memory_mib": 2048, "gpus": 0}, "stop_conditions": "Stop after two epochs or when the runtime budget expires."}
	view := testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, body, params...)).Want(201).Map()
	current := view["current"].(map[string]any)
	reviewRequest := map[string]any{"expected_revision": 1, "content_digest": current["content_digest"], "client_token": uuid.NewString()}
	waiting := testutil.Call(t, testHandler.RequestTrainingPlanReview, scope.request("POST", "/", scope.owner, reviewRequest, params...)).Want(201).Map()
	if waiting["waiting_for_reviewer"] != true {
		t.Fatalf("unconfigured reviewer did not block G3: %v", waiting)
	}
	assignPublicationReviewer(t, scope, "G3", 0, scope.owner)
	reviewRequest["client_token"] = uuid.NewString()
	review := testutil.Call(t, testHandler.RequestTrainingPlanReview, scope.request("POST", "/", scope.owner, reviewRequest, params...)).Want(201).Map()
	reviewID := review["id"].(string)
	decision := map[string]any{"action": "approve", "content_digest": review["content_digest"], "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed budget and fixed configuration", "confirmed": true}
	testutil.Call(t, testHandler.DecideTrainingPlanReview, scope.request("POST", "/", scope.member, decision, "processId", id, "reviewId", reviewID)).Want(403)
	testutil.Call(t, testHandler.DecideTrainingPlanReview, scope.request("POST", "/", scope.owner, decision, "processId", id, "reviewId", reviewID)).Want(200)
	approved := testutil.Call(t, testHandler.GetTrainingPlan, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).Map()
	if approved["state"] != "approved" || approved["authorization_state"] != "awaiting_authorization" {
		t.Fatalf("G3 changed input authorization: %v", approved)
	}
	body["expected_revision"], body["client_token"] = 1, uuid.NewString()
	body["spec"].(map[string]any)["config"] = map[string]any{"command": "test command must be rejected"}
	testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, body, params...)).Want(400)
	body["spec"].(map[string]any)["config"] = map[string]any{"epochs": 3}
	changed := testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, body, params...)).Want(201).Map()
	if changed["state"] != "ready" || len(runner.requests) != 0 {
		t.Fatalf("parameter change retained G3 approval or executed training: %v", changed)
	}
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetTrainingPlan, other.request("GET", "/", other.owner, nil, params...)).Want(404)
}
