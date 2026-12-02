package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type testReleaseTargets struct{ workspace string }

func (f testReleaseTargets) Resolve(_ context.Context, ws pgtype.UUID, spec service.TrainingReleaseSpec) (service.TrainingReleaseTarget, bool) {
	if ws.String() != f.workspace || (spec.Target != "defect-service" && spec.Target != "unrelated-service") || spec.ProgramDigest != strings.Repeat("a", 64) ||
		!strings.HasPrefix(spec.ConfigurationDigest, strings.Repeat("b", 63)) || spec.ValidationPolicy != "healthy-for-5m" ||
		spec.RollbackDeployment != "previous-verified-deployment" {
		return service.TrainingReleaseTarget{}, false
	}
	return service.TrainingReleaseTarget{Environment: "fixture-production", Service: spec.Target,
		ConnectorVersion: "test-deployment/v1", PolicyDigest: strings.Repeat("d", 64),
		CredentialsReady: true, MonitoringReady: true, RollbackReady: true,
		ValidationCriteria: "Healthy for five minutes at approved coverage", RollbackModelManifest: strings.Repeat("1", 64),
		RollbackProgramDigest: strings.Repeat("2", 64), RollbackConfigurationDigest: strings.Repeat("3", 64)}, true
}

func testTrainingRelease(t *testing.T, scope, other ontologyMaterialTestScope, process string, run service.TrainingRun, acceptedReview string, monitor bool) {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM training_release_revision WHERE workspace_id=$1", scope.ws)
	params := []string{"processId", process}
	get := func() service.TrainingRelease {
		t.Helper()
		var out service.TrainingRelease
		testutil.Call(t, testHandler.GetTrainingRelease, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).JSON(&out)
		return out
	}
	testutil.Call(t, testHandler.GetTrainingRelease, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	if initial := get(); initial.State != "waiting" || initial.BlockedReason != "plan_required" {
		t.Fatalf("G4 changed release authority: %+v", initial)
	}
	input := service.TrainingReleaseInput{
		RunID: run.ID.String(), AcceptanceReviewID: acceptedReview, ClientToken: uuid.NewString(), Reason: "Prepare a staged release",
		Spec: service.TrainingReleaseSpec{
			Target: "defect-service", ProgramDigest: strings.Repeat("a", 64), ConfigurationDigest: strings.Repeat("b", 64),
			Batches: []int{10, 40, 100}, ValidationPolicy: "healthy-for-5m", RollbackDeployment: "previous-verified-deployment",
			Impact: "Serve the detector on 10% of requests initially", RollbackPlan: "Restore the previous verified deployment",
		},
	}
	if monitor {
		input.Spec.Batches = []int{100}
	}
	save := func(actor string, status int) service.TrainingReleaseRevision {
		t.Helper()
		call := testutil.Call(t, testHandler.SaveTrainingRelease, scope.request("POST", "/", actor, input, params...)).Want(status)
		var out service.TrainingReleaseRevision
		if status == 201 {
			call.JSON(&out)
		}
		return out
	}
	testutil.Call(t, testHandler.SaveTrainingRelease, other.request("POST", "/", other.owner, input, params...)).Want(404)
	save(scope.member, 403)
	unconfigured := save(scope.owner, 201)
	if got := get(); got.BlockedReason != "target_unavailable" || got.CanRequest {
		t.Fatalf("unconfigured release was actionable: %+v", got)
	}
	priorTargets := testHandler.TrainingReleaseTargets
	testHandler.TrainingReleaseTargets = testReleaseTargets{scope.ws}
	t.Cleanup(func() { testHandler.TrainingReleaseTargets = priorTargets })
	input.ExpectedRevision, input.ClientToken = unconfigured.Revision, uuid.NewString()
	plan := save(scope.owner, 201)
	if replay := save(scope.owner, 201); replay.ID != plan.ID {
		t.Fatal("plan retry returned a different revision")
	}
	if got := get(); got.State != "waiting" || got.BlockedReason != "reviewer_required" || got.CanRequest {
		t.Fatalf("G4 reviewer implicitly authorized G5: %+v", got)
	}
	assignPublicationReviewer(t, scope, "G5", 0, scope.member)
	request := service.TrainingProcessReviewInput{ExpectedRevision: plan.Revision, ContentDigest: plan.ContentDigest, ClientToken: uuid.NewString()}
	open := func() service.TrainingReleaseReview {
		t.Helper()
		var out service.TrainingReleaseReview
		testutil.Call(t, testHandler.RequestTrainingReleaseReview, scope.request("POST", "/", scope.owner, request, params...)).Want(201).JSON(&out)
		return out
	}
	review := open()
	if retry := open(); retry.ID != review.ID {
		t.Fatal("review request replay created a different G5")
	}
	decision := service.StageReviewDecision{Action: "approve", ContentDigest: plan.ContentDigest, ExpectedEvent: 1,
		ClientToken: uuid.NewString(), Reason: "Reviewed the verified target and rollback", Confirmed: true}
	decide := func(actor string, status int) {
		t.Helper()
		testutil.Call(t, testHandler.DecideTrainingReleaseReview, scope.request("POST", "/", actor, decision,
			"processId", process, "reviewId", review.ID)).Want(status)
	}
	decide(scope.owner, 403)
	agent := scope.request("POST", "/", scope.member, decision, "processId", process, "reviewId", review.ID)
	agent.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.DecideTrainingReleaseReview, agent).Want(403)
	decide(scope.member, 200)
	decide(scope.member, 200)
	if got := get(); got.State != "approved" || got.Current.ModelVersionID != run.OutputVersionID.String() ||
		got.Current.Target.Environment != "fixture-production" || got.Current.ID == got.Current.ModelVersionID {
		t.Fatalf("effective G5 has the wrong deployment or model identity: %+v", got)
	}

	connector := testTrainingDeployment(t, scope, other, process, plan, review, monitor)
	if monitor {
		for _, target := range []string{"defect-service", "unrelated-service"} {
			input.ExpectedRevision, input.ClientToken = plan.Revision, uuid.NewString()
			input.Spec.ConfigurationDigest = strings.Repeat("b", 63) + "c"
			input.Spec.Target = target
			plan = save(scope.owner, 201)
			request = service.TrainingProcessReviewInput{ExpectedRevision: plan.Revision, ContentDigest: plan.ContentDigest, ClientToken: uuid.NewString()}
			review = open()
			decision.ContentDigest, decision.ClientToken = plan.ContentDigest, uuid.NewString()
			decide(scope.member, 200)
			want := 409
			if target == "unrelated-service" {
				want = 202
			}
			testutil.Call(t, testHandler.SubmitTrainingDeployment, scope.request("POST", "/", scope.owner,
				service.TrainingDeploymentInput{ReleaseID: plan.ID, ContentDigest: plan.ContentDigest, ReviewID: review.ID,
					ClientToken: uuid.NewString(), Reason: "Submit independently approved change", Confirmed: true}, params...)).Want(want)
			if target == "defect-service" {
				testTrainingRollback(t, scope, other, process, connector.deploymentID, connector)
				testTrainingFeedback(t, scope, other, process, connector.deploymentID)
			}
		}
		if connector.submissions != 2 || connector.request.Plan.Target.Service != "unrelated-service" {
			t.Fatal("automatic pause did not isolate the affected target")
		}
		return
	}

	revisions := make(chan int, 2)
	for _, suffix := range []string{"c", "d"} {
		next := input
		next.ExpectedRevision, next.ClientToken = plan.Revision, uuid.NewString()
		next.Spec.ConfigurationDigest = strings.Repeat("b", 63) + suffix
		req := scope.request("POST", "/", scope.owner, next, params...)
		go func() {
			rec := httptest.NewRecorder()
			testHandler.SaveTrainingRelease(rec, req)
			revisions <- rec.Code
		}()
	}
	first, second := <-revisions, <-revisions
	if !((first == 201 && second == 409) || (first == 409 && second == 201)) {
		t.Fatalf("concurrent plan updates returned %d and %d", first, second)
	}
	replacement := get().Current
	decide(scope.member, 409)
	if got := get(); got.State != "waiting" || got.BlockedReason != "g5_required" || got.Reviews[0].State != "invalidated" {
		t.Fatalf("updated config kept old authority: %+v", got)
	}
	request = service.TrainingProcessReviewInput{ExpectedRevision: replacement.Revision, ContentDigest: replacement.ContentDigest, ClientToken: uuid.NewString()}
	review = open()
	decision.ContentDigest, decision.ClientToken = replacement.ContentDigest, uuid.NewString()
	decide(scope.member, 200)
	decision.Action, decision.ExpectedEvent, decision.ClientToken = "revoke", 2, uuid.NewString()
	decide(scope.member, 200)
	if got := get(); got.State != "revoked" || !got.CanRequest {
		t.Fatalf("revoked G5 survived: %+v", got)
	}
	request.ClientToken = uuid.NewString()
	review = open()
	decision.Action, decision.ExpectedEvent, decision.ClientToken = "approve", 1, uuid.NewString()
	decide(scope.member, 200)
	dbfx.Exec(t, "UPDATE stage_review SET expires_at=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2", scope.ws, review.ID)
	if got := get(); got.State != "expired" || !got.CanRequest {
		t.Fatalf("expired G5 survived: %+v", got)
	}
}
