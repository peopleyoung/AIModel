package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type testTrainingDeploymentConnector struct {
	submissions int
	reads       int
	request     service.TrainingDeploymentRequest
	state       string
	changed     bool
}

func (f *testTrainingDeploymentConnector) Submit(_ context.Context, request service.TrainingDeploymentRequest) (service.TrainingDeploymentObservation, error) {
	f.submissions++
	f.request = request
	return service.TrainingDeploymentObservation{}, errors.New("fixture lost response after accepting the operation")
}

func (f *testTrainingDeploymentConnector) Observe(_ context.Context, request service.TrainingDeploymentRequest, externalID string) (service.TrainingDeploymentObservation, error) {
	f.reads++
	if request.DeploymentID != f.request.DeploymentID || request.Plan.ContentDigest != f.request.Plan.ContentDigest {
		return service.TrainingDeploymentObservation{}, errors.New("fixture lookup used a different operation")
	}
	if externalID != "" && externalID != "fixture-external-deployment" {
		return service.TrainingDeploymentObservation{}, errors.New("fixture lookup used a different external ID")
	}
	plan := request.Plan
	o := service.TrainingDeploymentObservation{
		DeploymentID: request.DeploymentID, ExternalID: "fixture-external-deployment",
		WorkspaceID: plan.WorkspaceID, TargetEnvironment: plan.Target.Environment, TargetService: plan.Target.Service,
		ModelVersionID: plan.ModelVersionID, ModelManifest: plan.ModelManifest, ProgramDigest: plan.Spec.ProgramDigest,
		ConfigurationDigest: plan.Spec.ConfigurationDigest, Coverage: request.Coverage,
		ValidationPolicy: plan.Spec.ValidationPolicy, ReleaseDigest: plan.ContentDigest, ConnectorVersion: plan.Target.ConnectorVersion,
		PolicyDigest: plan.Target.PolicyDigest, State: f.state, ObservedAt: time.Now().UTC(),
	}
	if f.state == "ready" {
		o.HealthEvidence = "fixture-health-report-1"
	}
	if f.changed {
		o.TargetService = "different-service"
	}
	return o, nil
}

func testTrainingDeployment(t *testing.T, scope, other ontologyMaterialTestScope, process string, release service.TrainingReleaseRevision, review service.TrainingReleaseReview) {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM training_deployment WHERE workspace_id=$1", scope.ws)
	original := testHandler.TrainingDeploymentConnector
	connector := &testTrainingDeploymentConnector{state: "accepted"}
	testHandler.TrainingDeploymentConnector = connector
	t.Cleanup(func() { testHandler.TrainingDeploymentConnector = original })
	params := []string{"processId", process}
	input := service.TrainingDeploymentInput{ReleaseID: release.ID, ContentDigest: release.ContentDigest,
		ReviewID: uuid.NewString(), ClientToken: uuid.NewString(), Reason: "Start the approved rollout", Confirmed: true}
	submit := func(actor string, status int) service.TrainingDeployment {
		t.Helper()
		call := testutil.Call(t, testHandler.SubmitTrainingDeployment, scope.request("POST", "/", actor, input, params...)).Want(status)
		var out service.TrainingDeployment
		if status == 202 {
			call.JSON(&out)
		}
		return out
	}
	submit(scope.owner, 409)
	input.ReviewID = review.ID
	submit(scope.member, 403)
	input.ContentDigest = release.Spec.ConfigurationDigest
	submit(scope.owner, 409)
	input.ContentDigest = release.ContentDigest
	testutil.Call(t, testHandler.SubmitTrainingDeployment, other.request("POST", "/", other.owner, input, params...)).Want(404)
	if connector.submissions != 0 {
		t.Fatal("blocked requests reached the deployment connector")
	}
	deployment := submit(scope.owner, 202)
	if deployment.State != "unknown" || deployment.ExternalID != "" || deployment.ID == release.ModelVersionID || connector.submissions != 1 {
		t.Fatalf("lost response did not preserve an uncertain original operation: %+v", deployment)
	}
	again := submit(scope.owner, 202)
	if again.ID != deployment.ID || connector.submissions != 1 {
		t.Fatalf("duplicate request resubmitted: %+v", again)
	}
	input.ClientToken = uuid.NewString()
	submit(scope.owner, 409)
	params = append(params, "deploymentId", deployment.ID)
	testutil.Call(t, testHandler.ObserveTrainingDeployment, other.request("POST", "/", other.owner, nil, params...)).Want(404)
	observe := func() service.TrainingDeployment {
		t.Helper()
		var out service.TrainingDeployment
		testutil.Call(t, testHandler.ObserveTrainingDeployment, scope.request("POST", "/", scope.owner, nil, params...)).Want(200).JSON(&out)
		return out
	}
	if got := observe(); got.State != "accepted" || got.ExternalID != "fixture-external-deployment" {
		t.Fatalf("acceptance of original operation was not recovered: %+v", got)
	}
	connector.state = "unhealthy"
	if got := observe(); got.State != "unhealthy" {
		t.Fatalf("unhealthy service was treated as ready: %+v", got)
	}
	connector.state, connector.changed = "ready", true
	if got := observe(); got.State != "unknown" || got.BlockedReason != "observation_mismatch" {
		t.Fatalf("mismatched service was treated as ready: %+v", got)
	}
	connector.changed = false
	if got := observe(); got.State != "ready" || got.Observation == nil || got.Observation.HealthEvidence != "fixture-health-report-1" ||
		got.InitiatedBy != scope.owner || got.ApprovedBy != scope.member || got.Plan.ModelVersionID != release.ModelVersionID ||
		got.ReviewID != review.ID || got.Coverage != release.Spec.Batches[0] {
		t.Fatalf("ready result lost its approval or verified observations: %+v", got)
	}
	if connector.submissions != 1 || connector.reads != 4 {
		t.Fatalf("unexpected connector calls: %d submissions, %d reads", connector.submissions, connector.reads)
	}
}
