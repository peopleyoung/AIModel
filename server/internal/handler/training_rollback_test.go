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

func (f *testTrainingDeploymentConnector) InspectTrainingRollback(_ context.Context, request service.TrainingDeploymentRequest, externalID string) (service.TrainingRollbackInspection, error) {
	p := request.Plan
	out := service.TrainingRollbackInspection{
		WorkspaceID: p.WorkspaceID, Environment: p.Target.Environment, Service: p.Target.Service, Coverage: request.Coverage,
		Feasible: true, Evidence: "fixture-inspection",
		Current: service.TrainingServingIdentity{ExternalID: externalID, ModelVersionID: p.ModelVersionID, ModelManifest: p.ModelManifest,
			ProgramDigest: p.Spec.ProgramDigest, ConfigurationDigest: p.Spec.ConfigurationDigest},
		Target: service.TrainingServingIdentity{ExternalID: p.Spec.RollbackDeployment, ModelVersionID: "a20fcaf1-f180-406f-a2f4-09f307e115d6",
			ModelManifest: p.Target.RollbackModelManifest, ProgramDigest: p.Target.RollbackProgramDigest, ConfigurationDigest: p.Target.RollbackConfigurationDigest},
	}
	if f.rollbackChanged {
		out.Current.ConfigurationDigest = p.Target.RollbackConfigurationDigest
	}
	return out, nil
}

func (f *testTrainingDeploymentConnector) SubmitTrainingRollback(_ context.Context, req service.TrainingRollbackRequest) (service.TrainingRollbackObservation, error) {
	f.rollbackRequests++
	f.rollbackRequest = req
	return service.TrainingRollbackObservation{}, errors.New("fixture lost response after submitting rollback")
}

func (f *testTrainingDeploymentConnector) ObserveTrainingRollback(_ context.Context, req service.TrainingRollbackRequest) (service.TrainingRollbackObservation, error) {
	if req != f.rollbackRequest {
		return service.TrainingRollbackObservation{}, errors.New("fixture received a different rollback")
	}
	b := req.Basis
	inspection := b.Inspection
	serving, evidence := inspection.Current, ""
	if f.rollbackState == "ready" {
		serving, evidence = inspection.Target, "verified-restoration"
		if f.rollbackChanged {
			serving.ConfigurationDigest = inspection.Current.ConfigurationDigest
		}
	}
	return service.TrainingRollbackObservation{OperationID: req.OperationID, WorkspaceID: inspection.WorkspaceID, Environment: inspection.Environment,
		Service: inspection.Service, State: f.rollbackState, Serving: serving, HealthEvidence: evidence, ObservedAt: time.Now().UTC(),
		ConnectorVersion: b.ConnectorVersion, PolicyDigest: b.PolicyDigest, ValidationPolicy: b.ValidationPolicy}, nil
}

func testTrainingRollback(t *testing.T, scope, other ontologyMaterialTestScope, process, deployment string, connector *testTrainingDeploymentConnector) {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM training_rollback WHERE workspace_id=$1", scope.ws)
	params := []string{"processId", process, "deploymentId", deployment}
	propose := func(actor string, want int) service.TrainingRollback {
		t.Helper()
		var out service.TrainingRollback
		call := testutil.Call(t, testHandler.TrainingDeploymentRollbacks, scope.request("POST", "/", actor, nil, params...)).Want(want)
		if want == 201 {
			call.JSON(&out)
		}
		return out
	}
	list := func() service.TrainingRollbacks {
		t.Helper()
		var out service.TrainingRollbacks
		testutil.Call(t, testHandler.TrainingDeploymentRollbacks, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).JSON(&out)
		return out
	}
	operate := func(id, action, actor string, body any, want int) map[string]any {
		t.Helper()
		response := testutil.Call(t, testHandler.TrainingRollbackOperation, scope.request("POST", "/", actor, body,
			append(params, "rollbackId", id, "rollbackAction", action)...)).Want(want)
		if want < 300 {
			return response.Map()
		}
		return nil
	}
	testutil.Call(t, testHandler.TrainingDeploymentRollbacks, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	propose(scope.member, 403)
	expired := propose(scope.owner, 201)
	if expired.State != "proposed" || expired.Basis.Inspection.Target.ExternalID != "previous-verified-deployment" || connector.rollbackRequests != 0 {
		t.Fatalf("proposal failed to show the exact rollback without changing the service: %+v", expired)
	}
	dbfx.Exec(t, "UPDATE training_rollback SET document=jsonb_set(document,'{expires_at}',to_jsonb(now()-interval '1 second')) WHERE workspace_id=$1 AND id=$2", scope.ws, expired.ID)
	decision := service.TrainingRollbackDecision{TrainingReleasePauseInput: service.TrainingReleasePauseInput{
		ClientToken: uuid.NewString(), Confirmed: false, Reason: "Use the verified prior configuration"},
		ContentDigest: expired.ContentDigest}
	operate(expired.ID, "confirm", scope.owner, decision, 400)
	decision.Confirmed = true
	operate(expired.ID, "confirm", scope.owner, decision, 409)
	proposal := propose(scope.owner, 201)
	decision.ContentDigest = proposal.ContentDigest
	operate(proposal.ID, "confirm", scope.member, decision, 403)
	connector.rollbackChanged = true
	if got := operate(proposal.ID, "confirm", scope.owner, decision, 202); got["state"] != "blocked" || connector.rollbackRequests != 0 {
		t.Fatalf("changed configuration reached rollback provider: %v", got)
	}
	connector.rollbackChanged = false
	proposal = propose(scope.owner, 201)
	decision.ContentDigest, decision.ClientToken = proposal.ContentDigest, uuid.NewString()
	got := operate(proposal.ID, "confirm", scope.owner, decision, 202)
	if got["state"] != "unknown" || got["operation_id"] != decision.ClientToken || connector.rollbackRequests != 1 {
		t.Fatalf("lost response did not preserve the rollback operation: %v", got)
	}
	operate(proposal.ID, "confirm", scope.owner, decision, 202)
	if connector.rollbackRequests != 1 {
		t.Fatal("replayed confirmation issued another rollback")
	}
	resume := decision
	resume.ClientToken, resume.Reason = uuid.NewString(), "Verified the recovery and reviewed the incident"
	operate(proposal.ID, "resume", scope.owner, resume, 409)
	connector.rollbackState = "partial"
	if got := operate(proposal.ID, "observation", scope.owner, nil, 200); got["state"] != "partial" {
		t.Fatalf("partial restoration was lost: %v", got)
	}
	connector.rollbackState, connector.rollbackChanged = "ready", true
	if got := operate(proposal.ID, "observation", scope.owner, nil, 200); got["state"] != "unknown" || list().CanResume {
		t.Fatalf("mismatched restoration was treated as ready: %v", got)
	}
	connector.rollbackChanged = false
	if got := operate(proposal.ID, "observation", scope.owner, nil, 200); got["state"] != "verified" {
		t.Fatalf("restoration was not verified: %v", got)
	}
	if got := list(); !got.CanResume || got.Pause == nil || got.Pause.ResumedAt != nil {
		t.Fatalf("verification implicitly resumed releases: %+v", got)
	}
	operate(proposal.ID, "resume", scope.member, resume, 403)
	connector.rollbackChanged = true
	operate(proposal.ID, "resume", scope.owner, resume, 409)
	connector.rollbackChanged = false
	first := operate(proposal.ID, "resume", scope.owner, resume, 200)
	replay := operate(proposal.ID, "resume", scope.owner, resume, 200)
	if first["resumed_by"] != scope.owner || first["resumed_at"] == nil || first["resume_operation_id"] != resume.ClientToken ||
		replay["resumed_at"] != first["resumed_at"] || list().CanResume {
		t.Fatalf("resume was not independently audited: %v vs %v", first, replay)
	}
	var deployments service.TrainingDeployments
	testutil.Call(t, testHandler.ListTrainingDeployments, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).JSON(&deployments)
	if !deployments.CanSubmit || len(deployments.Pauses) != 0 {
		t.Fatalf("explicit resume did not reopen approved releases: %+v", deployments)
	}
}
