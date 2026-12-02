package handler

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func (f *testTrainingDeploymentConnector) ReadTrainingSignals(_ context.Context, deployment service.TrainingDeploymentObservation) ([]service.TrainingMonitorSignal, error) {
	out := make([]service.TrainingMonitorSignal, len(f.signals))
	for i, signal := range f.signals {
		signal.DeploymentID, signal.ExternalID = deployment.DeploymentID, deployment.ExternalID
		signal.ModelVersionID, signal.WorkspaceID = deployment.ModelVersionID, deployment.WorkspaceID
		signal.TargetEnvironment = deployment.TargetEnvironment
		if signal.TargetService == "" {
			signal.TargetService = deployment.TargetService
		}
		out[i] = signal
	}
	return out, nil
}

func testTrainingMonitoring(t *testing.T, scope, other ontologyMaterialTestScope, process, deployment string, connector *testTrainingDeploymentConnector) {
	t.Helper()
	for _, table := range []string{"training_monitor_signal", "training_monitor_policy"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", scope.ws)
	}
	params := []string{"processId", process, "deploymentId", deployment}
	call := func(method, actor string, body any, want int) service.TrainingMonitoring {
		t.Helper()
		var out service.TrainingMonitoring
		req := scope.request(method, "/", actor, body, params...)
		response := testutil.Call(t, testHandler.TrainingDeploymentMonitoring, req).Want(want)
		if want == 200 {
			response.JSON(&out)
		}
		return out
	}
	list := func() service.TrainingDeployments {
		t.Helper()
		var out service.TrainingDeployments
		testutil.Call(t, testHandler.ListTrainingDeployments, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).JSON(&out)
		return out
	}
	if out := call("GET", scope.owner, nil, 200); out.State != "policy_required" || out.CanPoll {
		t.Fatalf("missing monitoring policy was actionable: %+v", out)
	}
	policy := service.TrainingMonitorInput{Rules: map[string]service.TrainingMonitorThreshold{
		"health": {Alert: 60, Recover: 90}, "drift": {Alert: 70, Recover: 40},
	}}
	call("PUT", scope.member, policy, 403)
	testutil.Call(t, testHandler.TrainingDeploymentMonitoring, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	if out := call("PUT", scope.owner, policy, 200); !out.CanPoll || out.Revision != 1 {
		t.Fatalf("monitoring policy was not enabled: %+v", out)
	}
	call("PUT", scope.owner, policy, 409)
	call("POST", scope.member, nil, 403)
	base := time.Now().UTC().Add(time.Second)
	fresh := service.TrainingMonitorSignal{ID: "drift-alert", Kind: "drift", Value: 85, Evidence: "drift-window-1", ObservedAt: base}
	late := service.TrainingMonitorSignal{ID: "drift-earlier", Kind: "drift", Value: 5, Evidence: "drift-window-0", ObservedAt: base.Add(-100 * time.Millisecond)}
	recovery := service.TrainingMonitorSignal{ID: "drift-recovery", Kind: "drift", Value: 10, Evidence: "drift-window-2", ObservedAt: base.Add(time.Second)}
	changed := fresh
	changed.TargetService = "unrelated-service"
	connector.signals = []service.TrainingMonitorSignal{changed}
	call("POST", scope.owner, nil, 400)
	if got := list(); len(got.Pauses) != 0 {
		t.Fatalf("a mismatched signal froze a target: %+v", got.Pauses)
	}
	connector.signals = []service.TrainingMonitorSignal{late, fresh}
	out := call("POST", scope.owner, nil, 200)
	if len(out.Events) != 2 || out.Events[0].Disposition != "alert" || out.Events[1].Disposition != "historical" ||
		out.Events[0].Kind != "drift" || out.Events[0].PauseID == "" {
		t.Fatalf("alert was not recorded with historical evidence: %+v", out)
	}
	if got := list(); len(got.Pauses) != 1 || got.Pauses[0].Source != "monitoring" ||
		got.Pauses[0].ID != out.Events[0].PauseID || got.Items[0].State != "ready" {
		t.Fatalf("monitoring changed the serving deployment or failed to pause releases: %+v", got)
	}
	connector.signals = []service.TrainingMonitorSignal{recovery, fresh, late}
	if out := call("POST", scope.owner, nil, 200); len(out.Events) != 3 || out.Events[0].Disposition != "recovery_observed" {
		t.Fatalf("monitoring replay or recovery lost history: %+v", out)
	}
	if got := list(); len(got.Pauses) != 1 || got.Items[0].State != "ready" || connector.submissions != 1 || connector.advances != 0 {
		t.Fatalf("recovery automatically resumed or changed production: %+v", got)
	}
}
