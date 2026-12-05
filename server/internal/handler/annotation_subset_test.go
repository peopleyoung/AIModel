package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/annotationsubset"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

func TestAnnotationSubsetScenarioSix(t *testing.T) {
	testAnnotationSubsetScenarioSix(t, nil)
}

func testAnnotationSubsetScenarioSix(t *testing.T, publish func(*testing.T, string) string) {
	project := dbfx.Project(t, "Scenario six")
	var published string
	if publish != nil {
		published = publish(t, project)
	}
	otherProject := dbfx.Project(t, "Unrelated project")
	machine := uuid.NewString()
	token := "mdt_" + uuid.NewString()
	runtime := dbfx.Runtime(t, "Annotation runtime", testutil.Cols{"daemon_id": machine})
	agent := dbfx.Agent(t, "Annotation agent", runtime)
	reviewer := dbfx.User(t, "Reviewer", uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, reviewer, "admin")
	chat := createHandlerTestChatSession(t, agent)
	dbfx.Exec(t, "UPDATE chat_session SET project_id=$1 WHERE id=$2", project, chat)
	newChat := func(user, projectID string) string {
		return dbfx.Insert(t, "chat_session", testutil.Cols{
			"workspace_id": testWorkspaceID, "agent_id": agent, "creator_id": user, "project_id": projectID,
			"explicitly_created_at": testutil.Raw("now()"),
		})
	}
	reviewChat := newChat(reviewer, project)
	foreignChat := newChat(testUserID, otherProject)
	dbfx.Insert(t, "daemon_token", testutil.Cols{
		"workspace_id": testWorkspaceID, "daemon_id": machine,
		"token_hash": auth.HashToken(token), "expires_at": time.Now().Add(time.Hour),
	})
	files := make([]service.AssetFileInput, 8)
	for i := range files {
		files[i] = service.AssetFileInput{RelativePath: fmt.Sprintf("IMG-%02d.png", i+1), ContentType: "image/png"}
	}
	scope := assetTestScope{ws: testWorkspaceID, owner: testUserID}
	ar := service.AssetCreateInput{
		Kind: "dataset", Name: "D-01", OwnerID: testUserID, ProjectID: project,
		Version: service.AssetVersionInput{Label: "v1", SourceSummary: "Scenario six image fixtures", Files: files},
	}
	var asset service.AssetRecord
	testutil.Call(t, testHandler.CreateAsset, scope.request("POST", "/assets", testUserID, ar)).Want(201).JSON(&asset)
	assetID, version := uuidToString(asset.Asset.ID), uuidToString(asset.Version.ID)
	for _, table := range []string{"asset", "asset_version", "asset_file", "asset_audit", "annotation_dataset"} {
		column := "asset_id"
		if table == "asset" {
			column = "id"
		}
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE "+column+"=$1", assetID)
	}
	assetParams := []string{"assetId", assetID, "versionId", version}
	testutil.Call(t, testHandler.PublishAssetVersion, scope.request("POST", "/publish", testUserID,
		map[string]any{"revision": asset.Version.Revision}, assetParams...)).Want(200)
	var imageFiles service.AssetPage[struct {
		ID           string `json:"id"`
		RelativePath string `json:"relative_path"`
	}]
	testutil.Call(t, testHandler.ListAssetFiles, scope.request("GET", "/files", testUserID, nil, assetParams...)).Want(200).JSON(&imageFiles)
	images := make(map[string]any)
	for _, file := range imageFiles.Items {
		id := strings.TrimSuffix(file.RelativePath, ".png")
		entry := map[string]any{"file_id": file.ID, "valid": id != "IMG-08", "state": annotationsubset.Unannotated}
		switch id {
		case "IMG-05":
			entry["state"] = annotationsubset.Annotated
			entry["formal"] = []annotationsubset.Mark{{Label: "object", Note: "Existing mark"}}
		case "IMG-06":
			entry["state"] = annotationsubset.AwaitingReview
		case "IMG-07":
			entry["state"] = annotationsubset.Returned
		}
		images[id] = entry
	}
	spec := annotationsubset.Specification{Version: "spec-1", Labels: []string{"object"}}
	testutil.Call(t, testHandler.RegisterAnnotationDataset, scope.request("PUT", "/annotation-dataset", testUserID,
		map[string]any{"specification": spec, "images": images}, assetParams...)).Want(201)

	mapping := map[string]string{
		"listDatasets": "annotation_datasets", "previewSubset": "annotation_preview",
		"createSubset": "annotation_create", "submitSubset": "annotation_submit",
		"writeBack": "annotation_writeback", "readTask": "annotation_task",
	}
	if publish != nil {
		mapping = map[string]string{
			"ListDatasets": "annotation_datasets", "PreviewSubset": "annotation_preview",
			"CreateSubset": "annotation_create", "SubmitSubset": "annotation_submit",
			"WriteBack": "annotation_writeback", "ReadTask": "annotation_task",
		}
	} else {
		behaviors := []ontologyBehavior{{Name: "preannotate"}}
		for behavior := range mapping {
			behaviors = append(behaviors, ontologyBehavior{Name: behavior})
		}
		catalog, err := json.Marshal(map[string]any{"behaviors": behaviors})
		if err != nil {
			t.Fatal(err)
		}
		published = dbfx.Insert(t, "nuwa_extraction", testutil.Cols{
			"id": uuid.NewString(), "workspace_id": testWorkspaceID, "chat_session_id": chat, "project_id": project,
			"creator_id": testUserID, "domain": "Annotation", "engine_version": nuwa.Version,
			"embedding_config": []byte{1}, "materials": "[]", "published_catalog": string(catalog),
			"stage": "published", "published_at": time.Now().UTC(), "published_by": testUserID,
		})
	}
	stamp := time.Now().UTC().Truncate(time.Microsecond)
	newRun := func(session string) string {
		return dbfx.Task(t, agent, testutil.Cols{
			"runtime_id": runtime, "chat_session_id": session, "status": "running",
			"attempt": 1, "dispatched_at": stamp,
		})
	}
	runID := newRun(chat)
	claim := harness.Claim{Attempt: 1, DispatchedAt: stamp.Format(time.RFC3339Nano)}
	config := ontologyAgentConfig{Binding: ontologyBinding{VersionID: published, ProjectID: project, Tools: mapping}}
	saveBinding := func() {
		t.Helper()
		r := withChatTestWorkspaceCtx(t, withURLParam(newRequest("PUT", "/ontology", config), "id", agent))
		testutil.Call(t, testHandler.SaveAgentOntology, r).Want(200)
	}
	dbfx.Cleanup(t, "DELETE FROM nuwa_agent_config WHERE agent_id=$1", agent)
	saveBinding()
	daemonRequest := func(run string, body any) *http.Request {
		r := withURLParam(testutil.JSONRequest("POST", "/harness/ontology", body), "taskId", run)
		r.Header.Set("Authorization", "Bearer "+token)
		return r.WithContext(middleware.WithDaemonContext(r.Context(), testWorkspaceID, machine))
	}
	var tools []nuwa.Tool
	if _, err := testHandler.loadHarnessRun(daemonRequest(runID, claim), runID, claim); err != nil {
		t.Fatalf("scenario run authorization failed: %v", err)
	}
	testutil.Call(t, testHandler.HarnessOntologyTools, daemonRequest(runID, claim)).Want(200).JSON(&tools)
	if len(tools) != len(mapping)+1 || !slices.ContainsFunc(tools, func(tool nuwa.Tool) bool { return tool.Name == "annotation_preview" }) {
		t.Fatalf("unexpected run tool inventory: %+v", tools)
	}
	if publish != nil {
		reply := testutil.Call(t, testHandler.HarnessReadOntology, daemonRequest(runID, map[string]any{
			"claim": claim, "arguments": map[string]string{"file": "m3-rule-model.yaml"},
		})).Want(200).Map()
		if reply["version_id"] != published || !strings.Contains(fmt.Sprint(reply["content"]), "RuleApprovedWriteback") {
			t.Fatalf("scenario run did not read the rules from its published ontology: %v", reply)
		}
	}
	testutil.Call(t, testHandler.HarnessOntologyTools, daemonRequest(newRun(foreignChat), claim)).Want(200).JSON(&tools)
	if len(tools) != 0 {
		t.Fatalf("published ontology escaped its project: %+v", tools)
	}
	invoke := func(run, tool string, cmd annotationsubset.Command) *testutil.Response {
		cmd.VersionID = version
		body := map[string]any{"claim": claim, "tool": tool, "arguments": cmd}
		return testutil.Call(t, testHandler.HarnessAnnotation, daemonRequest(run, body))
	}
	human := func(user, session string, cmd annotationsubset.Command) *testutil.Response {
		cmd.VersionID = version
		member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
			UserID: parseUUID(user), WorkspaceID: parseUUID(testWorkspaceID),
		})
		if err != nil {
			t.Fatal(err)
		}
		req := withURLParam(newRequestAsUser(user, "POST", "/annotations", cmd), "sessionId", session)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, member))
		return testutil.Call(t, testHandler.ChatAnnotation, req)
	}
	dataset := func() (int, map[string]annotationsubset.Image) {
		t.Helper()
		var result struct {
			Annotated int                               `json:"annotated"`
			Images    map[string]annotationsubset.Image `json:"images"`
		}
		human(testUserID, chat, annotationsubset.Command{Action: "dataset"}).Want(200).JSON(&result)
		return result.Annotated, result.Images
	}
	if count, before := dataset(); count != 1 || len(before) != 8 {
		t.Fatalf("unexpected source dataset: %d annotated, %d images", count, len(before))
	}
	_, before := dataset()
	var invalid struct{ Invalid map[string]string }
	invoke(runID, "annotation_preview", annotationsubset.Command{ImageIDs: []string{"IMG-01", "IMG-06", "IMG-08"}}).
		Want(200).JSON(&invalid)
	if !reflect.DeepEqual(invalid.Invalid, map[string]string{"IMG-06": annotationsubset.AwaitingReview, "IMG-08": "invalid"}) {
		t.Fatalf("unexpected eligibility results: %+v", invalid.Invalid)
	}
	preview := func() annotationsubset.Preview {
		t.Helper()
		var response struct {
			Preview       annotationsubset.Preview
			Specification annotationsubset.Specification
		}
		invoke(runID, "annotation_preview", annotationsubset.Command{ImageIDs: []string{"IMG-01", "IMG-02"}}).Want(200).JSON(&response)
		if !reflect.DeepEqual(response.Specification, spec) {
			t.Fatalf("preview failed to inherit the specification: %+v", response.Specification)
		}
		human(reviewer, reviewChat, annotationsubset.Command{Action: "confirm", PreviewID: response.Preview.ID}).Want(403)
		human(testUserID, chat, annotationsubset.Command{Action: "confirm", PreviewID: response.Preview.ID}).Want(200)
		return response.Preview
	}
	previews := []annotationsubset.Preview{preview(), preview()}
	results := make(chan *testutil.Response, 2)
	for _, p := range previews {
		go func() {
			results <- invoke(runID, "annotation_create", annotationsubset.Command{
				PreviewID: p.ID, Annotator: testUserID, Reviewer: reviewer, OperationID: uuid.NewString(),
			})
		}()
	}
	var task annotationsubset.Task
	var successes, conflicts int
	for range previews {
		switch resp := <-results; resp.Code {
		case 200:
			successes++
			resp.JSON(&task)
		case 409:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent create response: %d %s", resp.Code, resp.Text())
		}
	}
	if successes != 1 || conflicts != 1 || task.OntologyVersion != published || !reflect.DeepEqual(task.Specification, spec) {
		t.Fatalf("unexpected concurrent create results: %d success, %d conflicts, task=%+v", successes, conflicts, task)
	}
	write := annotationsubset.Command{TaskID: task.ID, OperationID: uuid.NewString()}
	invoke(runID, "annotation_writeback", write).Want(409)
	mark := []annotationsubset.Mark{{Label: "object"}}
	human(testUserID, chat, annotationsubset.Command{Action: "record", TaskID: task.ID, Revision: task.Revision, Marks: map[string][]annotationsubset.Mark{"IMG-01": mark}}).Want(200).JSON(&task)
	if resp := invoke(runID, "annotation_submit", annotationsubset.Command{TaskID: task.ID, Revision: task.Revision}).Want(400); !strings.Contains(resp.Text(), "IMG-02") {
		t.Fatalf("missing image was not reported: %s", resp.Text())
	}
	human(testUserID, chat, annotationsubset.Command{Action: "record", TaskID: task.ID, Revision: task.Revision, Marks: map[string][]annotationsubset.Mark{"IMG-02": mark}}).Want(200).JSON(&task)
	invoke(runID, "annotation_submit", annotationsubset.Command{TaskID: task.ID, Revision: task.Revision}).Want(200).JSON(&task)
	firstReview := task.Revision
	approved := true
	human(testUserID, chat, annotationsubset.Command{Action: "review", TaskID: task.ID, Revision: task.Revision, Approve: &approved}).Want(403)
	returned := false
	human(reviewer, reviewChat, annotationsubset.Command{Action: "review", TaskID: task.ID, Revision: task.Revision, Approve: &returned, Note: "Revise IMG-02"}).Want(200).JSON(&task)
	write.Revision = firstReview
	invoke(runID, "annotation_writeback", write).Want(409)
	mark[0].Note = "Revised"
	human(testUserID, chat, annotationsubset.Command{Action: "record", TaskID: task.ID, Revision: task.Revision, Marks: map[string][]annotationsubset.Mark{"IMG-02": mark}}).Want(200).JSON(&task)
	invoke(runID, "annotation_submit", annotationsubset.Command{TaskID: task.ID, Revision: task.Revision}).Want(200).JSON(&task)
	human(reviewer, reviewChat, annotationsubset.Command{Action: "review", TaskID: task.ID, Revision: task.Revision, Approve: &approved}).Want(200).JSON(&task)
	invoke(runID, "annotation_writeback", write).Want(409)
	write.Revision = task.ReviewRevision
	saveBinding()
	invoke(runID, "annotation_writeback", write).Want(403)
	runID = newRun(chat)
	testutil.Call(t, testHandler.HarnessOntologyTools, daemonRequest(runID, claim)).Want(200)

	updateImageRevision := func(revision string) {
		t.Helper()
		dbfx.Exec(t, "UPDATE annotation_dataset SET records=jsonb_set(records,'{images,IMG-02,revision}', $2::jsonb) WHERE version_id=$1", version, revision)
	}
	updateImageRevision("2")
	invoke(runID, "annotation_writeback", write).Want(409)
	if count, records := dataset(); count != 1 || records["IMG-01"].Revision != before["IMG-01"].Revision || len(records["IMG-01"].Formal) != 0 {
		t.Fatalf("conflict produced a partial write: count=%d IMG-01=%+v", count, records["IMG-01"])
	}
	updateImageRevision("1")
	var receipt, repeated annotationsubset.Receipt
	invoke(runID, "annotation_writeback", write).Want(200).JSON(&receipt)
	invoke(runID, "annotation_writeback", write).Want(200).JSON(&repeated)
	if !reflect.DeepEqual(receipt, repeated) || receipt.TaskID != task.ID || receipt.ReviewRevision != task.ReviewRevision ||
		receipt.Annotated != 3 || !slices.Equal(receipt.ImageIDs, []string{"IMG-01", "IMG-02"}) {
		t.Fatalf("unexpected writeback receipts: %+v vs %+v", receipt, repeated)
	}
	count, after := dataset()
	if count != 3 {
		t.Fatalf("expected 3 formal annotations, got %d", count)
	}
	for id, previous := range before {
		final := after[id]
		if slices.Contains(receipt.ImageIDs, id) {
			if final.State != annotationsubset.Annotated || final.Revision != previous.Revision+1 ||
				final.Occupant != "" || !reflect.DeepEqual(final.Formal, task.Marks[id]) {
				t.Errorf("image %s was not written exactly once: %+v", id, final)
			}
		} else if !reflect.DeepEqual(previous, final) {
			t.Errorf("unselected image %s changed: before=%+v after=%+v", id, previous, final)
		}
	}
}
