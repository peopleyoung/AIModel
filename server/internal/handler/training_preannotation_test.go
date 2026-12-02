package handler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

type trainingCVATFixture struct{ snapshot pa.CVATSnapshot }

func (f *trainingCVATFixture) Snapshot(context.Context, string) (pa.CVATSnapshot, error) {
	return f.snapshot, nil
}
func (f *trainingCVATFixture) ImportStatus(context.Context, string) (string, error) {
	return "unknown", nil
}

func TestTrainingPreannotationSyncRequiresExactLatestReviewedContent(t *testing.T) {
	scope, process := trainingDatasetReadyProcess(t)
	processID := process["id"].(string)
	issue := dbfx.Issue(t, "Annotation source", testutil.Cols{"workspace_id": scope.ws})
	agent := dbfx.Agent(t, "Preannotation agent", dbfx.Runtime(t, "Preannotation runtime", testutil.Cols{"workspace_id": scope.ws, "owner_id": scope.owner, "provider": "native"}), testutil.Cols{"workspace_id": scope.ws, "owner_id": scope.owner})
	dbfx.InsertNoID(t, "training_process_issue", testutil.Cols{"workspace_id": scope.ws, "issue_id": issue, "process_id": processID, "linked_by": scope.owner}, "issue_id=$1", issue)

	baseline := pa.CVATSnapshot{
		Frames: []pa.CVATFrame{{Name: "train.bin", Width: 100, Height: 100}, {Name: "test.bin", Width: 100, Height: 100}},
		Labels: []pa.CVATLabel{{ID: 7, Name: "defect"}}, Version: 1, Updated: "2026-12-02T12:00:00Z",
	}
	baselineJSON, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	workflow := dbfx.Insert(t, "preannotation_workflow", testutil.Cols{
		"workspace_id": scope.ws, "issue_id": issue, "source_issue_id": issue, "agent_id": agent, "accountable_user_id": scope.owner,
		"connection_name": "test-cvat", "cvat_task_id": "44", "source_manifest_sha256": strings.Repeat("a", 64),
		"label_spec": `["defect"]`, "model_config_sha256": strings.Repeat("b", 64), "expected_items": 2, "cvat_baseline": string(baselineJSON),
		"model_config": `{}`, "instructions": "Fixture", "status": "awaiting_manual_delivery",
	})
	for i, sample := range []struct{ path, contents string }{{"train.bin", "synthetic training image"}, {"test.bin", "synthetic held-out image"}} {
		dbfx.InsertNoID(t, "preannotation_item", testutil.Cols{
			"workflow_id": workflow, "attachment_id": uuid.NewString(), "filename": sample.path, "sha256": assetTestSpec(sample.contents).SHA256,
			"frame_index": i, "width": 100, "height": 100, "status": "no_detection", "coverage": `[{"x":0,"y":0,"width":100,"height":100}]`,
		}, "workflow_id=$1 AND frame_index=$2", workflow, i)
	}
	cvat := &trainingCVATFixture{snapshot: baseline}
	cvat.snapshot.Shapes = []pa.CVATShape{{Frame: 0, LabelID: 7, Type: "rectangle", Points: []float64{10, 20, 30, 40}}}
	old := testHandler.Preannotation
	testHandler.Preannotation = &service.PreannotationService{
		Tasks:          testHandler.TaskService,
		Connection:     func(string, string) (service.PreannotationCVAT, error) { return cvat, nil },
		ValidateSource: func(context.Context, db.PreannotationWorkflow, pa.Item) error { return nil },
		TrainingTargetAllowed: func(ws, connection, target string) bool {
			return ws == scope.ws && connection == "test-cvat" && target == "44"
		},
	}
	t.Cleanup(func() { testHandler.Preannotation = old })
	params := []string{"processId", processID, "workflowId", workflow}
	var proof service.PreannotationReview
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, scope.request("POST", "/", scope.owner, nil, params...)).Want(200).JSON(&proof)
	if proof.WorkflowID != workflow || proof.SampleCount != 2 || proof.UnmarkedCount != 1 {
		t.Fatalf("unexpected sync proof: %+v", proof)
	}
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, scope.request("POST", "/", scope.member, nil, params...)).Want(403)
	agentRequest := scope.request("POST", "/", scope.owner, nil, params...)
	agentRequest.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, agentRequest).Want(403)

	record := managedTrainingDataset(t, scope, reviewedDatasetManifest(), false)
	input := trainingDatasetInput(record)
	input.Delivery.Preannotation = &proof
	input.Delivery.Revision = proof.SourceRevision

	cvat.snapshot.Version++
	testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, input, "processId", processID)).Want(409)
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, scope.request("POST", "/", scope.owner, nil, params...)).Want(200).JSON(&proof)
	input.Delivery.Revision = proof.SourceRevision
	cvat.snapshot.Shapes[0].Points[2] = 32
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, scope.request("POST", "/", scope.owner, nil, params...)).Want(200).JSON(&proof)
	testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, input, "processId", processID)).Want(409)

	cvat.snapshot.Shapes[0].Points[2] = 30
	testutil.Call(t, testHandler.SyncTrainingPreannotationReview, scope.request("POST", "/", scope.owner, nil, params...)).Want(200).JSON(&proof)
	out := testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, input, "processId", processID)).Want(201).Map()
	if out["state"] != "ready" {
		t.Fatalf("synced content bypassed or failed G2 validation: %v", out["state"])
	}
	replayed := testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, input, "processId", processID)).Want(201).Map()
	if replayed["current"].(map[string]any)["revision"] != float64(1) {
		t.Fatal("retry produced another dataset revision")
	}
}
