package handler

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/ontologyexec"
)

func TestTrainingProcessSubmissionThroughClaim(t *testing.T) {
	for _, scenario := range []string{"recover", "deployment_monitor", "executor_evaluation", "revoked", "revoked_active", "ontology_revoked_active", "bad_manifest", "cancel_race", "fenced"} {
		t.Run(scenario, func(t *testing.T) {
			connectors := []string{ontologyexec.TrainingSubmission}
			if scenario == "recover" {
				connectors = append(connectors, ontologyexec.DeploymentStatus)
			}
			scope, process := trainingDatasetReadyProcess(t, connectors...)
			id := process["id"].(string)
			params := []string{"processId", id}
			record := managedTrainingDataset(t, scope, reviewedDatasetManifest(), false)
			dataset := trainingDatasetInput(record)
			if scenario == "executor_evaluation" {
				heldOut := reviewedDatasetManifest()
				heldOut.Samples = []service.DatasetSample{{Path: "evaluation.bin", Split: "test", State: "negative", Annotations: []service.DatasetAnnotation{}}}
				evaluation := managedTrainingDatasetForTask(t, scope, heldOut, false, "detection", "evaluation.bin")
				ref := trainingDatasetInput(evaluation).Dataset
				dataset.Evaluation = &ref
			}
			assignPublicationReviewer(t, scope, "G2", 0, scope.owner)
			frozen := testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, dataset, params...)).Want(201).Map()
			decideDataset(t, scope, process, requestDatasetReview(t, scope, process, frozen), scope.owner, "approve", 1, 200)

			runner := &fakeTrainingExecutor{lostEnsure: scenario == "recover" || scenario == "deployment_monitor", complete: scenario == "recover" || scenario == "deployment_monitor" || scenario == "executor_evaluation", evaluation: scenario == "executor_evaluation"}
			descriptor := runner.Descriptor()
			svc := &service.AssetTrainingService{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter,
				Transfers: testHandler.AssetTransfers, Executors: map[string]trainingexec.Executor{descriptor.ID: runner},
				Root: t.TempDir(), PlanningConfigKeys: map[string][]string{descriptor.ID: {"epochs", "seed"}},
				PlanningLimits: map[string]trainingexec.Resources{descriptor.ID: {CPUs: 4, MemoryMiB: 4096}}}
			old := testHandler.AssetTraining
			testHandler.AssetTraining = svc
			t.Cleanup(func() { testHandler.AssetTraining = old })
			for _, table := range []string{"asset_evaluation", "training_evaluation_evidence", "training_plan_revision", "ontology_behavior_operation", "asset_training_run", "asset_training_approval"} {
				dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", scope.ws)
			}
			assignPublicationReviewer(t, scope, "G3", 0, scope.owner)
			plan := service.TrainingPlanInput{ExpectedRevision: 0, ClientToken: uuid.NewString(), Reason: "Set a finite training plan",
				Spec: service.TrainingSpec{RunnerID: descriptor.ID, Dataset: dataset.Dataset, CodeSHA256: descriptor.CodeSHA256,
					EnvironmentSHA256: descriptor.EnvironmentSHA256, Config: []byte(`{"seed":7,"epochs":2}`), OutputName: "Defect detector", TimeoutSeconds: 600},
				Resources: trainingexec.Resources{CPUs: 2, MemoryMiB: 2048}, StopConditions: "Stop after two epochs."}
			if runner.evaluation {
				plan.Spec.Evaluation = dataset.Evaluation
				plan.Spec.EvaluationSplit = "test"
				plan.Spec.EvaluationProtocol = process["objective"].(map[string]any)["evaluation_protocol"].(string)
				plan.Spec.EvaluationCodeSHA256 = descriptor.CodeSHA256
			}
			var saved service.TrainingPlan
			testutil.Call(t, testHandler.SaveTrainingPlan, scope.request("POST", "/", scope.owner, plan, params...)).Want(201).JSON(&saved)
			digest := saved.Current.ContentDigest
			review := testutil.Call(t, testHandler.RequestTrainingPlanReview, scope.request("POST", "/", scope.owner,
				map[string]any{"expected_revision": 1, "content_digest": digest, "client_token": uuid.NewString()}, params...)).Want(201).Map()
			reviewID := review["id"].(string)
			testutil.Call(t, testHandler.DecideTrainingPlanReview, scope.request("POST", "/", scope.owner,
				map[string]any{"action": "approve", "content_digest": digest, "expected_event": 1, "client_token": uuid.NewString(),
					"reason": "Reviewed fixed inputs and finite resources", "confirmed": true}, "processId", id, "reviewId", reviewID)).Want(200)

			agent := process["roles"].([]any)[0].(map[string]any)["agent_id"].(string)
			var runtime string
			dbfx.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", agent).Scan(&runtime)
			issue := dbfx.Issue(t, "Submit approved training", map[string]any{"workspace_id": scope.ws})
			task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": process["squad_id"],
				"accountable_user_id": scope.owner, "originator_user_id": scope.owner})
			testutil.Call(t, testHandler.LinkTrainingProcessTask, scope.request("POST", "/", scope.owner,
				map[string]any{"task_id": task, "expected_revision": 1, "client_token": uuid.NewString()}, params...)).Want(201)
			claim := newDaemonTokenRequest("POST", "/", nil, scope.ws, runtimeDaemonID(t, runtime))
			claim.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
			var claimed struct{ Task *AgentTaskResponse }
			testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(claim, "runtimeId", runtime)).Want(200).JSON(&claimed)
			if claimed.Task == nil || claimed.Task.Ontology == nil || len(claimed.Task.Ontology.Execution.Mappings) != len(connectors) {
				t.Fatal("claim did not pin the training submission connector")
			}
			taskRequest := func(s ontologyMaterialTestScope, method string, body any, ids ...string) *http.Request {
				r := s.request(method, "/", s.owner, body, ids...)
				testutil.WithHeaders(r, "Authorization", "Bearer "+claimed.Task.AuthToken, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
				return r
			}
			auth := testutil.Call(t, testHandler.GetTrainingInputAuthorization, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).Map()
			args := service.OntologyBehaviorRequest{OperationID: uuid.NewString(), ConnectorVersion: ontologyexec.TrainingSubmission,
				BehaviorID: claimed.Task.Ontology.Execution.Mappings[0].BehaviorID,
				WriteIntent: &service.OntologyWriteIntent{Action: "submit_approved_training", SubjectID: id, ExpectedState: "approved",
					ExpectedRevision: 1, TargetState: "queued", ReviewID: reviewID}}
			scopeDigest := auth["scope_digest"].(string)
			args.Parameters = []byte(`{"plan_digest":"` + digest + `","scope_digest":"` + scopeDigest + `"}`)
			testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", args)).Want(409)
			before := testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, taskRequest(scope, "GET", nil)).Want(200).Map()
			if before["training_submission"] != nil {
				t.Fatal("role view proposed training without input authorization")
			}

			authorize := map[string]any{"scope_digest": scopeDigest, "client_token": uuid.NewString(), "action": "authorize",
				"reason": "Reviewed each fixed input file for this process", "confirmed": true}
			testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, authorize, params...)).Want(200)
			ready := testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, taskRequest(scope, "GET", nil)).Want(200).Map()
			basis, ok := ready["training_submission"].(map[string]any)
			if !ok || basis["write_intent"].(map[string]any)["review_id"] != reviewID || basis["parameters"].(map[string]any)["scope_digest"] != scopeDigest {
				t.Fatalf("role view did not return the exact authorized intent: %v", ready["training_submission"])
			}
			other := newOntologyMaterialTestScope(t)
			testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(other, "POST", args)).Want(403)
			testutil.Call(t, testHandler.ListProcessTrainingRuns, other.request("GET", "/", other.owner, nil, params...)).Want(404)
			var operation service.OntologyBehaviorOperation
			testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", args)).Want(200).JSON(&operation)
			run := operation.Training
			if operation.Status != "succeeded" || run == nil || run.State != "queued" || run.ProcessContext == nil ||
				run.ProcessContext.InitiatingAgentID != agent || run.ProcessContext.InitiatingTaskID != task ||
				run.ProcessContext.G3ApproverID != scope.owner || run.ProcessContext.InputApproverID != scope.owner {
				t.Fatalf("invalid training intent result: %+v", operation)
			}
			var replay service.OntologyBehaviorOperation
			testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", args)).Want(200).JSON(&replay)
			if replay.Training == nil || replay.Training.ID != run.ID {
				t.Fatal("exact replay lost the run identity")
			}
			args.OperationID = uuid.NewString()
			var duplicate service.OntologyBehaviorOperation
			testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", args)).Want(200).JSON(&duplicate)
			if duplicate.Training == nil || duplicate.Training.ID != run.ID {
				t.Fatal("duplicate intent created a new run")
			}
			var runs struct{ Items []service.TrainingRun }
			testutil.Call(t, testHandler.ListProcessTrainingRuns, scope.request("GET", "/", scope.member, nil, params...)).Want(200).JSON(&runs)
			if len(runs.Items) != 1 || runs.Items[0].ID != run.ID {
				t.Fatalf("process run list did not contain the unique submitted run: %+v", runs.Items)
			}
			step := func(want string) service.TrainingRun {
				t.Helper()
				dbfx.Exec(t, "UPDATE asset_training_run SET poll_at=now() WHERE id=$1", run.ID.String())
				if _, err := svc.TickRunner(context.Background(), descriptor.ID); err != nil {
					t.Fatal(err)
				}
				var observed service.TrainingRun
				testutil.Call(t, testHandler.GetAssetTraining, scope.request("GET", "/", scope.owner, nil, "runId", run.ID.String())).Want(200).JSON(&observed)
				if observed.State != want {
					t.Fatalf("run state %q, want %q (error %q)", observed.State, want, observed.ErrorCode)
				}
				return observed
			}
			step("preparing")
			switch scenario {
			case "revoked":
				authorize["action"], authorize["client_token"] = "revoke", uuid.NewString()
				testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, authorize, params...)).Want(200)
				step("cancelling")
			case "revoked_active", "ontology_revoked_active":
				step("running")
				if scenario == "revoked_active" {
					authorize["action"], authorize["client_token"] = "revoke", uuid.NewString()
					testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, authorize, params...)).Want(200)
				} else {
					extraction := process["extraction_id"].(string)
					var history struct {
						Items []service.OntologyPublicationReview `json:"items"`
					}
					testutil.Call(t, testHandler.ListOntologyPublicationReviews, scope.request("GET", "/", scope.owner, nil, "extractionId", extraction)).Want(200).JSON(&history)
					decidePublication(t, scope, service.OntologyCandidate{ExtractionID: extraction}, history.Items[0], "revoke", 200)
				}
				if pending := step("cancelling"); pending.CancelReason != "authorization_lost" || pending.ExecutorState != "running" {
					t.Fatalf("revocation did not retain the verified active job: %+v", pending)
				}
				runner.pendingCancel = true
				if pending := step("cancelling"); pending.ExecutorState != "running" {
					t.Fatalf("active executor was shown as stopped: %+v", pending)
				}
				runner.pendingCancel = false
				if terminal := step("failed"); terminal.ExecutorState != "cancelled" || terminal.OutputVersionID.Valid {
					t.Fatalf("confirmed cancellation did not preserve the result: %+v", terminal)
				}
			case "bad_manifest":
				dbfx.Exec(t, "UPDATE asset_version SET manifest_digest=$2 WHERE id=$1", record.Version.ID.String(), descriptor.CodeSHA256)
				step("cancelling")
			case "cancel_race":
				step("running")
				testutil.Call(t, testHandler.CancelAssetTraining, scope.request("POST", "/", scope.member, nil, "runId", run.ID.String())).Want(409)
				testutil.Call(t, testHandler.CancelAssetTraining, scope.request("POST", "/", scope.owner, nil, "runId", run.ID.String())).Want(204)
				runner.cancelReports, runner.statusUnavailable = "succeeded", true
				waiting := step("cancelling")
				if waiting.ErrorCode != "executor_result_unknown" || waiting.OutputVersionID.Valid || waiting.ExecutorState != "running" {
					t.Fatalf("unverified cancellation reported a result: %+v", waiting)
				}
				runParams := []string{"runId", run.ID.String()}
				testutil.Call(t, testHandler.ReconcileProcessTrainingRun, scope.request("POST", "/", scope.member, nil, runParams...)).Want(409)
				testutil.Call(t, testHandler.ReconcileProcessTrainingRun, other.request("POST", "/", other.owner, nil, runParams...)).Want(404)
				testutil.Call(t, testHandler.ReconcileProcessTrainingRun, scope.request("POST", "/", scope.owner, nil, runParams...)).Want(204)
				runner.statusUnavailable, runner.complete = false, true
				terminal := step("failed")
				if terminal.ErrorCode != "cancellation_too_late" || terminal.OutputVersionID.Valid || terminal.ExecutorState != "succeeded" || terminal.ExecutorObservedAt == nil {
					t.Fatalf("completed external job was reported as cancelled or yielded a candidate: %+v", terminal)
				}
				testutil.Call(t, testHandler.ReconcileProcessTrainingRun, scope.request("POST", "/", scope.owner, nil, runParams...)).Want(409)
			case "fenced":
				step("running")
				runner.afterCall = func(req trainingexec.Request, response trainingexec.Response) trainingexec.Response {
					runner.afterCall = nil
					dbfx.Exec(t, "UPDATE asset_training_run SET lease_until=now()-interval '1 second' WHERE id=$1", req.RunID)
					step("running")
					response.JobID = "late-worker-returned-wrong-job"
					return response
				}
				observed := step("running")
				if observed.ExternalJobID != "test-job-"+run.ID.String() {
					t.Fatalf("stale worker changed the observed job identity: %+v", observed)
				}
			case "executor_evaluation":
				step("running")
				step("collecting")
				observed := step("succeeded")
				acceptance := testutil.Call(t, testHandler.GetTrainingRunAcceptance,
					scope.request("GET", "/", scope.owner, nil, "processId", id, "runId", run.ID.String())).Want(200).Map()
				reports := acceptance["evaluations"].([]any)
				if acceptance["state"] != "ready" || acceptance["accepted"] != nil || len(reports) != 1 {
					t.Fatalf("executor report was not preserved separately from acceptance: %v", acceptance)
				}
				report := reports[0].(map[string]any)
				if report["source"] != "executor_reported" || report["run_id"] != observed.ID.String() ||
					report["model_version_id"] != observed.OutputVersionID.String() || report["reference"] != observed.ExternalJobID {
					t.Fatalf("incorrect executor provenance: %v", report)
				}
			case "recover", "deployment_monitor":
				step("preparing") // ensure is accepted by the adapter, then the response is lost.
				restarted := *svc
				svc = &restarted
				step("collecting")
				runner.afterCall = func(_ trainingexec.Request, response trainingexec.Response) trainingexec.Response {
					runner.afterCall = nil
					response.Outputs = []trainingexec.Output{{Path: "different.bin", Role: "weights"}}
					return response
				}
				if waiting := step("collecting"); waiting.ErrorCode != "terminal_result_changed" || waiting.OutputVersionID.Valid {
					t.Fatalf("collection accepted a changed terminal declaration: %+v", waiting)
				}
				observed := step("succeeded")
				if len(runner.requests) < 2 || runner.requests[0].Operation != "ensure" || observed.ExternalJobID != "test-job-"+run.ID.String() ||
					observed.ExecutorState != "succeeded" || observed.ExecutorObservedAt == nil {
					t.Fatalf("did not recover the verified job: %+v", observed)
				}
				for _, request := range runner.requests[1:] {
					if request.Operation != "status" || request.RunID != run.ID.String() {
						t.Fatalf("recovery changed the original job identity: %+v", request)
					}
				}
				ensure := runner.requests[0]
				if ensure.Resources == nil || *ensure.Resources != plan.Resources || ensure.StopConditions != plan.StopConditions ||
					len(ensure.Inputs) != 1 || ensure.Inputs[0].ManifestDigest != dataset.Dataset.ManifestDigest {
					t.Fatalf("executor did not receive fixed inputs and budget: %+v", ensure)
				}
				materialized, err := os.ReadFile(filepath.Join(ensure.Inputs[0].Directory, "train.bin"))
				if err != nil || string(materialized) != "synthetic training image" {
					t.Fatalf("unexpected materialized input: %q, %v", materialized, err)
				}
				v, err := svc.Queries.GetAssetVersion(context.Background(), db.GetAssetVersionParams{
					WorkspaceID: parseUUID(scope.ws), AssetID: observed.OutputAssetID, ID: observed.OutputVersionID})
				if err != nil || v.PublicationStatus != "draft" || v.VerificationStatus != "verified" || v.ReviewStatus != "unknown" {
					t.Fatalf("candidate was not registered as a verified draft awaiting review: %+v, %v", v, err)
				}
				testTrainingRunAcceptance(t, scope, other, id, observed, plan, scenario == "deployment_monitor")
				if scenario == "deployment_monitor" {
					return
				}
				statusArgs := service.OntologyBehaviorRequest{OperationID: uuid.NewString(), ConnectorVersion: ontologyexec.DeploymentStatus,
					BehaviorID: claimed.Task.Ontology.Execution.Mappings[1].BehaviorID, Parameters: []byte(`{}`)}
				receipt := testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", statusArgs)).Want(200).Map()
				items, _ := receipt["deployments"].([]any)
				if receipt["status"] != "succeeded" || len(items) != 3 {
					t.Fatalf("expected persisted deployment statuses: %v", receipt)
				}
				status := items[0].(map[string]any)
				if status["state"] != "ready" || status["external_id"] != fixtureExternalDeployment(1) || status["model_version_id"] != observed.OutputVersionID.String() {
					t.Fatalf("unexpected deployment tool observation: %v", status)
				}
				statusArgs.OperationID = uuid.NewString()
				statusArgs.Parameters = []byte(`{"process_id":"unrelated"}`)
				testutil.Call(t, testHandler.ExecuteOntologyBehavior, taskRequest(scope, "POST", statusArgs)).Want(400)
				testutil.Call(t, testHandler.GetOntologyBehaviorOperation, taskRequest(scope, "GET", nil, "operationId", operation.OperationID)).Want(200).JSON(&replay)
				if replay.Training == nil || replay.Training.OutputVersionID != observed.OutputVersionID {
					t.Fatal("operation lookup did not return the current candidate")
				}
				dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
				next := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": process["squad_id"],
					"accountable_user_id": scope.owner, "originator_user_id": scope.owner})
				claim = newDaemonTokenRequest("POST", "/", nil, scope.ws, runtimeDaemonID(t, runtime))
				claim.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
				testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(claim, "runtimeId", runtime)).Want(200).JSON(&claimed)
				if claimed.Task == nil || claimed.Task.ID != next {
					t.Fatal("continuation task could not acquire its process claim")
				}
				task = next
				var view service.TrainingExecutionView
				testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, taskRequest(scope, "GET", nil)).Want(200).JSON(&view)
				if len(view.RecentRuns) != 1 || view.RecentRuns[0].ID != run.ID || view.RecentRuns[0].OutputVersionID != observed.OutputVersionID {
					t.Fatalf("continuation task could not locate the existing candidate: %+v", view.RecentRuns)
				}
			}
			if (scenario == "revoked" || scenario == "bad_manifest") && len(runner.requests) != 0 {
				t.Fatal("executor was called with invalid authority or input")
			}
		})
	}
}
