package handler

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func testTrainingRunAcceptance(t *testing.T, scope, other ontologyMaterialTestScope, process string, run service.TrainingRun, plan service.TrainingPlanInput, monitor bool) {
	t.Helper()
	params := []string{"processId", process, "runId", run.ID.String()}
	get := func() map[string]any {
		t.Helper()
		return testutil.Call(t, testHandler.GetTrainingRunAcceptance, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).Map()
	}
	testutil.Call(t, testHandler.GetTrainingRunAcceptance, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	initial := get()
	if initial["state"] != "missing_evidence" || initial["accepted"] != nil {
		t.Fatalf("training success granted acceptance: %v", initial)
	}
	assignPublicationReviewer(t, scope, "G4", 0, scope.owner)
	body := map[string]any{
		"client_token": uuid.NewString(), "status": "completed", "code_sha256": strings.Repeat("a", 64),
		"environment_sha256": strings.Repeat("b", 64), "device": "synthetic CPU",
		"metrics": map[string]any{"recall": 0.96}, "reference": "Synthetic evaluation transcript 1",
		"limitations": "Single held-out example", "protocol": "Fixed held-out split; evaluator v1; CPU", "errors": []map[string]string{{"path": "train.bin", "analysis": "False positive"}},
	}
	testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.member, body, params...)).Want(403)
	nonHuman := scope.request("POST", "/", scope.owner, body, params...)
	nonHuman.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.CreateTrainingEvaluation, nonHuman).Want(403)
	testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.owner, body, params...)).Want(400)
	body["errors"] = []map[string]string{{"path": "test.bin", "analysis": "False positive"}}
	body["metrics"] = map[string]string{"recall": "NaN"}
	testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.owner, body, params...)).Want(400)
	body["metrics"] = map[string]any{"recall": 0.96}
	record := testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.owner, body, params...)).Want(201).Map()
	token := uuid.NewString()
	request := map[string]any{"evaluation_id": record["id"], "evidence_digest": record["digest"], "client_token": token}
	if record["source"] != "independent_verification" || record["split"] != "test" || record["model_version_id"] != run.OutputVersionID.String() {
		t.Fatalf("evaluation was not pinned: %v", record)
	}
	testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.owner, body, params...)).Want(201)
	body["client_token"], body["device"], body["protocol"] = uuid.NewString(), "synthetic GPU", "Different test protocol"
	different := testutil.Call(t, testHandler.CreateTrainingEvaluation, scope.request("POST", "/", scope.owner, body, params...)).Want(201).Map()
	if record["comparison_digest"] == "" || record["comparison_digest"] == different["comparison_digest"] {
		t.Fatal("different devices produced comparable evidence")
	}
	open := func() map[string]any {
		t.Helper()
		return testutil.Call(t, testHandler.RequestTrainingAcceptanceReview, scope.request("POST", "/", scope.owner, request, params...)).Want(201).Map()
	}
	request["evaluation_id"], request["evidence_digest"] = different["id"], different["digest"]
	review := open()
	decision := map[string]any{"action": "approve", "content_digest": review["content_digest"], "expected_event": 1,
		"client_token": uuid.NewString(), "reason": "Review the linked false positive", "confirmed": true}
	decide := func(actor string, want int) {
		t.Helper()
		testutil.Call(t, testHandler.DecideTrainingAcceptanceReview, scope.request("POST", "/", actor, decision,
			append(params, "reviewId", review["id"].(string))...)).Want(want)
	}
	decide(scope.owner, 409)
	decision["action"] = "return"
	decide(scope.member, 403)
	decide(scope.owner, 200)
	if get()["state"] != "returned" {
		t.Fatal("returned decision was not retained")
	}
	if !monitor {
		testTrainingIteration(t, scope, other, process, run, review, plan)
	}
	request["client_token"], request["evaluation_id"], request["evidence_digest"] = uuid.NewString(), record["id"], record["digest"]
	review = open()
	decision["content_digest"] = review["content_digest"]
	decision["action"], decision["client_token"], decision["reason"] = "approve", uuid.NewString(), "Recall matches the original objective"
	decide(scope.owner, 200)
	decide(scope.owner, 200)
	accepted := get()
	if accepted["state"] != "approved" || accepted["accepted"].(map[string]any)["model_version_id"] != run.OutputVersionID.String() {
		t.Fatalf("exact candidate not accepted: %v", accepted)
	}
	var output service.AssetRecord
	testutil.Call(t, testHandler.GetAsset, scope.request("GET", "/", scope.owner, nil,
		"assetId", run.OutputAssetID.String(), "versionId", run.OutputVersionID.String())).Want(200).JSON(&output)
	if output.Version.PublicationStatus != "draft" {
		t.Fatalf("acceptance published the version: %+v", output.Version)
	}
	testTrainingRelease(t, scope, other, process, run, review["id"].(string), monitor)
	assignPublicationReviewer(t, scope, "G4", 1, scope.member)
	if revoked := get(); revoked["state"] != "invalidated" || revoked["accepted"] != nil {
		t.Fatalf("revoked reviewer retained acceptance: %v", revoked)
	}
}
