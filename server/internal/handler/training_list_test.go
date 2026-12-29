package handler

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTrainingListFiltersAndWorkspaceSummary(t *testing.T) {
	scope := newAssetTestScope(t)
	previous := testHandler.Training
	testHandler.Training = &service.TrainingService{Queries: testHandler.Queries, TxStarter: testPool}
	t.Cleanup(func() { testHandler.Training = previous })
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='LAB' WHERE id=$1", scope.ws)
	issue := dbfx.Issue(t, "Related issue", testutil.Cols{"workspace_id": scope.ws, "creator_id": scope.member, "number": 42})
	worker := dbfx.Insert(t, "training_worker", testutil.Cols{
		"id": uuid.NewString(), "workspace_id": scope.ws, "node_name": "West Node", "token_hash": digestBytes([]byte(uuid.NewString())),
	})
	dataset := scope.create(t, "Field photos", service.AssetVersionInput{Label: "release-12", SourceSummary: "test data", Files: []service.AssetFileInput{{RelativePath: "data.json"}}})
	for _, status := range []string{"proposed", "queued", "claimed", "preparing", "running", "uploading", "cancelling", "succeeded", "failed", "cancelled"} {
		cols := testutil.Cols{
			"id": uuid.NewString(), "workspace_id": scope.ws, "operation_id": uuid.NewString(),
			"status": status, "title": "Experiment", "recipe": `{"resources":{"gpu_count":1},"model_spec":"yolo11n"}`,
			"recipe_digest": strings.Repeat("a", 64), "dataset_asset_id": dataset.Asset.ID, "dataset_version_id": dataset.Version.ID,
			"dataset_manifest_digest": strings.Repeat("b", 64), "created_by": scope.member, "created_by_type": "member",
		}
		if status == "running" {
			cols["worker_id"], cols["issue_id"], cols["created_by_type"] = worker, issue, "agent"
			cols["recipe"] = `{"resources":{"device_type":"cpu","gpu_count":0},"model_spec":"yolo11m"}`
		}
		id := dbfx.Insert(t, "training_job", cols)
		if status == "running" {
			dbfx.Insert(t, "training_cancel_proposal", testutil.Cols{"id": uuid.NewString(), "workspace_id": scope.ws, "job_id": id, "reason": "Pending", "proposed_by": scope.member})
		}
	}
	type page struct {
		Items   []service.TrainingJobView `json:"items"`
		Next    string                    `json:"next_cursor"`
		Summary map[string]int            `json:"summary"`
	}
	list := func(query string, size int) page {
		t.Helper()
		var result page
		testutil.Call(t, testHandler.TrainingListJobs, scope.request("GET", "/training/jobs?"+query, scope.member, nil)).Want(200).JSON(&result)
		if len(result.Items) != size || !maps.Equal(result.Summary, map[string]int{"proposed": 1, "active": 6, "succeeded": 1, "failed": 1}) {
			t.Fatalf("%s: items = %d, summary = %v", query, len(result.Items), result.Summary)
		}
		return result
	}
	for _, q := range []string{"experiment", "FIELD+photos", "Release-12", "yolo11m", "lab-42", "west+node"} {
		list("status=active&device_type=cpu&created_by_type=agent&q="+q, 1)
	}
	list("device_type=gpu&created_by_type=member", 9)
	list("q=%25", 0)
	first := list("status=active&limit=3", 3)
	second := list("status=active&limit=3&cursor="+first.Next, 3)
	if first.Next == "" || second.Next != "" || first.Items[0].ID == second.Items[0].ID {
		t.Fatal("cursor did not advance to the last page")
	}
	for _, query := range []string{"device_type=other", "created_by_type=other"} {
		testutil.Call(t, testHandler.TrainingListJobs, scope.request("GET", "/training/jobs?"+query, scope.member, nil)).Want(400)
	}
}
