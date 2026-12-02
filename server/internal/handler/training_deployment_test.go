package handler

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type testTrainingDeploymentConnector struct {
	submissions      int
	advances         int
	reads            int
	request          service.TrainingDeploymentRequest
	state            string
	signals          []service.TrainingMonitorSignal
	deploymentID     string
	rollbackRequests int
	rollbackRequest  service.TrainingRollbackRequest
	rollbackState    string
	rollbackChanged  bool
	changed          bool
}

func (f *testTrainingDeploymentConnector) Submit(_ context.Context, request service.TrainingDeploymentRequest) (service.TrainingDeploymentObservation, error) {
	f.submissions++
	f.request = request
	return service.TrainingDeploymentObservation{}, errors.New("fixture lost response after accepting the operation")
}

func (f *testTrainingDeploymentConnector) Advance(_ context.Context, request service.TrainingDeploymentRequest, previous service.TrainingDeploymentObservation) (service.TrainingDeploymentObservation, error) {
	if previous.DeploymentID != f.request.DeploymentID || request.PreviousDeploymentID != f.request.DeploymentID ||
		previous.State != "ready" || previous.Coverage != f.request.Coverage || request.Batch != f.request.Batch+1 ||
		request.Plan.ContentDigest != f.request.Plan.ContentDigest || request.Coverage != f.request.Plan.Spec.Batches[request.Batch] {
		return service.TrainingDeploymentObservation{}, errors.New("fixture refused to advance a different rollout")
	}
	f.advances++
	f.request, f.state = request, "accepted"
	return service.TrainingDeploymentObservation{}, errors.New("fixture lost response after expanding traffic")
}

func fixtureExternalDeployment(batch int) string {
	if batch == 0 {
		return "fixture-external-deployment"
	}
	return fmt.Sprintf("fixture-external-batch-%d", batch)
}

func (f *testTrainingDeploymentConnector) Observe(_ context.Context, request service.TrainingDeploymentRequest, externalID string) (service.TrainingDeploymentObservation, error) {
	f.reads++
	if request.DeploymentID != f.request.DeploymentID || request.Plan.ContentDigest != f.request.Plan.ContentDigest {
		return service.TrainingDeploymentObservation{}, errors.New("fixture lookup used a different operation")
	}
	if externalID != "" && externalID != fixtureExternalDeployment(request.Batch) {
		return service.TrainingDeploymentObservation{}, errors.New("fixture lookup used a different external ID")
	}
	plan := request.Plan
	o := service.TrainingDeploymentObservation{
		DeploymentID: request.DeploymentID, ExternalID: fixtureExternalDeployment(request.Batch),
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

func testTrainingDeployment(t *testing.T, scope, other ontologyMaterialTestScope, process string, release service.TrainingReleaseRevision, review service.TrainingReleaseReview, monitor bool) *testTrainingDeploymentConnector {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM training_deployment WHERE workspace_id=$1", scope.ws)
	dbfx.Cleanup(t, "DELETE FROM training_release_pause WHERE workspace_id=$1", scope.ws)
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
	connector.deploymentID = deployment.ID
	if monitor {
		testTrainingMonitoring(t, scope, other, process, deployment.ID, connector)
	} else {
		testTrainingRollout(t, scope, other, process, deployment.ID, input, connector)
	}
	return connector
}

func testTrainingRollout(t *testing.T, scope, other ontologyMaterialTestScope, process, first string, input service.TrainingDeploymentInput, connector *testTrainingDeploymentConnector) {
	t.Helper()
	list := func() service.TrainingDeployments {
		t.Helper()
		var out service.TrainingDeployments
		testutil.Call(t, testHandler.ListTrainingDeployments, scope.request("GET", "/", scope.owner, nil, "processId", process)).Want(200).JSON(&out)
		return out
	}
	if got := list(); got.AdvanceFrom != first || got.CanSubmit {
		t.Fatalf("ready initial batch did not expose the exact next step: %+v", got)
	}
	advance := func(previous, actor string, want int) service.TrainingDeployment {
		t.Helper()
		var out service.TrainingDeployment
		call := testutil.Call(t, testHandler.AdvanceTrainingDeployment, scope.request("POST", "/", actor, input,
			"processId", process, "deploymentId", previous)).Want(want)
		if want == 202 {
			call.JSON(&out)
		}
		return out
	}
	advance(first, scope.member, 403)
	testutil.Call(t, testHandler.AdvanceTrainingDeployment, other.request("POST", "/", other.owner, input,
		"processId", process, "deploymentId", first)).Want(404)
	good := input.ContentDigest
	input.ContentDigest = connector.request.Plan.Spec.ProgramDigest
	advance(first, scope.owner, 409)
	input.ContentDigest = good
	connector.state = "unhealthy"
	if blocked := advance(first, scope.owner, 202); blocked.State != "blocked" || blocked.BlockedReason != "previous_batch_unverified" || connector.advances != 0 {
		t.Fatalf("an unhealthy previous batch reached the provider: %+v", blocked)
	}
	input.ClientToken = uuid.NewString()
	connector.state = "ready"
	second := advance(first, scope.owner, 202)
	if second.Batch != 1 || second.Coverage != 40 || second.State != "unknown" || second.PreviousDeploymentID != first {
		t.Fatalf("lost next batch did not preserve the exact operation: %+v", second)
	}
	if replay := advance(first, scope.owner, 202); replay.ID != second.ID || connector.advances != 1 {
		t.Fatalf("replaying the same request advanced twice: %+v", replay)
	}
	input.ClientToken = uuid.NewString()
	advance(first, scope.owner, 409)
	if got := list(); got.AdvanceFrom != "" {
		t.Fatalf("offered a later batch while the result was unconfirmed: %+v", got)
	}
	connector.state = "ready"
	var recovered service.TrainingDeployment
	testutil.Call(t, testHandler.ObserveTrainingDeployment, scope.request("POST", "/", scope.owner, nil,
		"processId", process, "deploymentId", second.ID)).Want(200).JSON(&recovered)
	if recovered.State != "ready" || recovered.ExternalID != fixtureExternalDeployment(1) || list().AdvanceFrom != second.ID {
		t.Fatalf("lookup did not recover the next step at 40%%: %+v", recovered)
	}
	pauseInput := service.TrainingReleasePauseInput{ClientToken: uuid.NewString(), Reason: "Investigate operator report", Confirmed: true}
	pause := func(actor string, want int) service.TrainingReleasePause {
		t.Helper()
		var out service.TrainingReleasePause
		call := testutil.Call(t, testHandler.PauseTrainingRelease, scope.request("POST", "/", actor, pauseInput,
			"processId", process, "deploymentId", second.ID)).Want(want)
		if want == 201 {
			call.JSON(&out)
		}
		return out
	}
	pause(scope.member, 403)
	paused := pause(scope.owner, 201)
	if replay := pause(scope.owner, 201); paused.ID != replay.ID {
		t.Fatal("replay changed the pause identity")
	}
	advance(second.ID, scope.owner, 409)
	if got := list(); got.AdvanceFrom != "" || got.BlockedReason != "target_paused" || len(got.Pauses) != 1 ||
		got.Items[0].State != "ready" || connector.advances != 1 {
		t.Fatalf("pause did not block further releases while retaining the running service: %+v", got)
	}
}
