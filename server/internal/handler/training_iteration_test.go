package handler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func testTrainingIteration(t *testing.T, scope, other ontologyMaterialTestScope, process string, run service.TrainingRun, review map[string]any, plan service.TrainingPlanInput) {
	t.Helper()
	params := []string{"processId", process, "runId", run.ID.String(), "reviewId", review["id"].(string)}
	proposal := map[string]any{
		"client_token": uuid.NewString(), "return_event": 2, "evidence_digest": review["content_digest"],
		"name": "Repair detector follow-up", "areas": []string{"data", "objective"},
		"rationale": "Review the false positive before adding manually reviewed examples.",
		"objective": map[string]any{"goal": "Detect surface defects", "scope": "Repair images",
			"success_criteria": "Recall >= 98%", "evaluation_protocol": "Fixed held-out split; evaluator v1; CPU"},
	}
	testutil.Call(t, testHandler.ProposeTrainingIteration, scope.request("POST", "/", scope.member, proposal, params...)).Want(403)
	testutil.Call(t, testHandler.ProposeTrainingIteration, other.request("POST", "/", other.owner, proposal, params...)).Want(404)
	proposal["return_event"] = 3
	testutil.Call(t, testHandler.ProposeTrainingIteration, scope.request("POST", "/", scope.owner, proposal, params...)).Want(409)
	proposal["return_event"] = 2
	propose := func() map[string]any {
		t.Helper()
		return testutil.Call(t, testHandler.ProposeTrainingIteration, scope.request("POST", "/", scope.owner, proposal, params...)).Want(201).Map()
	}
	draft := propose()
	if draft["id"] != propose()["id"] || draft["successor_id"] != nil || draft["return_event"].(map[string]any)["reason"] != "Review the linked false positive" {
		t.Fatal("proposal replay lost the return receipt or created a successor", draft)
	}

	heldOut := reviewedDatasetManifest()
	heldOut.Samples = []service.DatasetSample{{Path: "replacement.bin", Split: "test", State: "negative", Annotations: []service.DatasetAnnotation{}}}
	testAsset := managedTrainingDatasetForTask(t, scope, heldOut, false, "detection", "replacement.bin")
	originalToken := proposal["client_token"]
	proposal["client_token"] = uuid.NewString()
	proposal["test_revision"] = service.TrainingTestRevision{
		Dataset: trainingDatasetInput(testAsset).Dataset, Split: "test", Source: "Separately reviewed calibration data",
	}
	alternative := propose()
	if alternative["test_revised"] != true || alternative["test_source"] != "Separately reviewed calibration data" {
		t.Fatal("explicit test replacement did not keep separate provenance", alternative)
	}
	delete(proposal, "test_revision")
	proposal["client_token"] = originalToken

	confirmParams := []string{"processId", process, "iterationId", draft["id"].(string)}
	confirmation := map[string]any{"client_token": uuid.NewString(), "proposal_digest": draft["proposal_digest"], "confirmed": false}
	confirm := func(actor string, want int) map[string]any {
		t.Helper()
		return testutil.Call(t, testHandler.ConfirmTrainingIteration, scope.request("POST", "/", actor, confirmation, confirmParams...)).Want(want).Map()
	}
	confirm(scope.owner, 400)
	confirmation["confirmed"] = true
	confirm(scope.member, 403)
	confirmed := confirm(scope.owner, 200)
	successor := confirmed["successor_id"].(string)
	if confirm(scope.owner, 200)["successor_id"] != successor {
		t.Fatal("confirmation retry started a separate iteration")
	}
	confirmation["client_token"], confirmation["proposal_digest"] = uuid.NewString(), alternative["proposal_digest"]
	confirmParams[3] = alternative["id"].(string)
	confirm(scope.owner, 409)

	next := []string{"processId", successor}
	current := testutil.Call(t, testHandler.GetTrainingProcess, scope.request("GET", "/", scope.owner, nil, next...)).Want(200).Map()
	if current["stage"] != "objectives" || len(current["reviews"].([]any)) != 0 {
		t.Fatal("successor inherited approval for a different objective", current)
	}
	approveTrainingProcess(t, scope, current)
	changed := reviewedDatasetManifest()
	changed.Samples[1].Annotations = []service.DatasetAnnotation{{Class: "defect", Box: []float64{0, 0, 0.25, 0.25}}}
	changed.Samples[1].State = "reviewed"
	revised := trainingDatasetInput(managedTrainingDataset(t, scope, changed, false))
	testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, revised, next...)).Want(409)
	sameTest := reviewedDatasetManifest()
	sameTest.Samples[0].Annotations[0].Box = []float64{0, 0, 0.25, 0.25}
	revised = trainingDatasetInput(managedTrainingDataset(t, scope, sameTest, false))
	delivery := testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, revised, next...)).Want(201).Map()
	if delivery["state"] != "ready" || len(delivery["reviews"].([]any)) != 0 {
		t.Fatal("delivered revision reused the earlier G2 review", delivery)
	}
	decideDataset(t, scope, current, requestDatasetReview(t, scope, current, delivery), scope.owner, "approve", 1, 200)
	auth := testutil.Call(t, testHandler.GetTrainingInputAuthorization, scope.request("GET", "/", scope.owner, nil, next...)).Want(200).Map()
	if auth["state"] == "authorized" {
		t.Fatal("successor inherited predecessor's input authorization")
	}
	plan.Spec.Dataset, plan.ClientToken = revised.Dataset, uuid.NewString()
	originalBudget := plan.Resources
	plan.Resources.CPUs = 1000
	testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, plan, next...)).Want(409)
	plan.Resources = originalBudget
	plan.Spec.EvaluationProtocol = "Unconfirmed changed protocol"
	testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, plan, next...)).Want(409)
	plan.Spec.EvaluationProtocol = ""
	testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, plan, next...)).Want(201)
	history := testutil.Call(t, testHandler.ListTrainingIterations, scope.request("GET", "/", scope.owner, nil, next...)).Want(200).Map()
	if history["incoming"].(map[string]any)["id"] != draft["id"] {
		t.Fatal("successor history lost the exact iteration proposal", history)
	}
	prior := testutil.Call(t, testHandler.GetTrainingRunAcceptance, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).Map()
	if prior["state"] != "returned" || prior["reviews"].([]any)[0].(map[string]any)["content_digest"] != review["content_digest"] {
		t.Fatal("creating the successor rewrote earlier G4 evidence", prior)
	}
}
