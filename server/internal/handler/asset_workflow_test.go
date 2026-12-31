package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newAssetWorkflowTestScope(t *testing.T) assetTestScope {
	t.Helper()
	s := newAssetTestScope(t)
	for _, table := range []string{
		"asset_import_proposal",
		"asset_object_receipt",
		"annotation_task",
		"dataset_processing_job",
		"training_job",
		"agent_task_queue",
		"issue_child_event",
		"issue_status",
		"issue",
		"squad_member",
		"squad",
		"agent",
		"agent_runtime",
	} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	return s
}

func (s assetTestScope) publishAsset(t *testing.T, rec service.AssetRecord) service.AssetVersionResponse {
	t.Helper()
	var out service.AssetVersionResponse
	testutil.Call(t, testHandler.PublishAssetVersion, s.request(
		"POST", "/publish", s.owner,
		map[string]any{"revision": rec.Version.Revision},
		"assetId", uuidToString(rec.Asset.ID),
		"versionId", uuidToString(rec.Version.ID),
	)).Want(200).JSON(&out)
	return out
}

func (s assetTestScope) createModel(t *testing.T, name string, version service.AssetVersionInput) service.AssetRecord {
	t.Helper()
	var out service.AssetRecord
	testutil.Call(t, testHandler.CreateAsset, s.request("POST", "/assets", s.member, service.AssetCreateInput{
		Kind: "model", Name: name, OwnerID: s.member, Version: version,
	})).Want(201).JSON(&out)
	return out
}

func (s assetTestScope) insertWorkspaceIssue(t *testing.T, title, status string, number int32, extra testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"workspace_id": s.ws,
		"title":        title,
		"status":       status,
		"priority":     "medium",
		"creator_type": "member",
		"creator_id":   s.member,
		"number":       number,
		"position":     float64(number),
	}
	for k, v := range extra {
		cols[k] = v
	}
	return dbfx.Insert(t, "issue", cols)
}

func TestAssetWorkflowManagedLocationLifecycleIsolation(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	rec := s.create(t, "Draft With Many Managed Locations", service.AssetVersionInput{
		Label:         "v1",
		SourceSummary: "initial draft",
		Locations: []service.AssetLocationInput{
			{Kind: "external", Node: "gpu-0", Path: "/data/raw"},
		},
	})
	assetID := uuidToString(rec.Asset.ID)
	verID := uuidToString(rec.Version.ID)

	// Insert 25 server-managed locations (>20 user cap), including one pointing to a hard-deleted issue UUID.
	danglingIssueID := uuid.NewString()
	echoedLocations := make([]service.AssetLocationInput, 0, 27)
	for i := 0; i < 25; i++ {
		refID := danglingIssueID
		desc := fmt.Sprintf("input:train_%02d", i)
		if i%2 == 1 {
			desc = fmt.Sprintf("output:training_%02d", i)
		}
		if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
			ID:          parseUUID(uuid.NewString()),
			WorkspaceID: parseUUID(s.ws),
			AssetID:     rec.Asset.ID,
			VersionID:   rec.Version.ID,
			ReferenceID: parseUUID(refID),
			Description: desc,
		}); err != nil {
			t.Fatalf("insert managed issue location %d: %v", i, err)
		}
		echoedLocations = append(echoedLocations, service.AssetLocationInput{
			Kind:        "issue",
			ReferenceID: refID,
			Description: desc,
		})
	}
	// Also test idempotent duplicate insert via ON CONFLICT DO NOTHING.
	if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID:          parseUUID(uuid.NewString()),
		WorkspaceID: parseUUID(s.ws),
		AssetID:     rec.Asset.ID,
		VersionID:   rec.Version.ID,
		ReferenceID: parseUUID(danglingIssueID),
		Description: "input:train_00",
	}); err != nil {
		t.Fatalf("idempotent duplicate insert failed: %v", err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND version_id=$2 AND kind='issue'", s.ws, verID); n != 25 {
		t.Fatalf("managed location count = %d, want 25", n)
	}

	// Add 2 user-managed external locations alongside the 25 echoed managed locations (total 27 > 20).
	echoedLocations = append(echoedLocations,
		service.AssetLocationInput{Kind: "external", Node: "gpu-1", Path: "/data/a"},
		service.AssetLocationInput{Kind: "external", Node: "gpu-2", Path: "/data/b"},
	)

	// Edit draft: must succeed (200), preserve all 25 managed locations, and replace only user locations.
	var edited service.AssetVersionResponse
	testutil.Call(t, testHandler.SaveAssetVersion, s.request(
		"PUT", "/version", s.member,
		service.AssetVersionInput{
			Label:         "v1",
			Revision:      rec.Version.Revision,
			SourceSummary: "updated draft",
			Locations:     echoedLocations,
		},
		"assetId", assetID, "versionId", verID,
	)).Want(200).JSON(&edited)

	if n := dbfx.Count(t, "SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND version_id=$2 AND kind='issue'", s.ws, verID); n != 25 {
		t.Fatalf("after draft edit managed location count = %d, want 25", n)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND version_id=$2 AND kind='external'", s.ws, verID); n != 2 {
		t.Fatalf("after draft edit user external location count = %d, want 2", n)
	}

	// Creating a new version with echoed managed locations must also succeed and NOT copy managed rows into v2.
	var v2 service.AssetVersionResponse
	testutil.Call(t, testHandler.SaveAssetVersion, s.request(
		"POST", "/versions", s.member,
		service.AssetVersionInput{
			Label:         "v2",
			SourceSummary: "new version",
			Locations:     echoedLocations,
		},
		"assetId", assetID,
	)).Want(201).JSON(&v2)

	if n := dbfx.Count(t, "SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND version_id=$2 AND kind='issue'", s.ws, uuidToString(v2.ID)); n != 0 {
		t.Fatalf("new version v2 must not inherit managed issue locations, got %d", n)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND version_id=$2 AND kind='external'", s.ws, uuidToString(v2.ID)); n != 2 {
		t.Fatalf("new version v2 external location count = %d, want 2", n)
	}
}

func TestAssetWorkflowListFiltersAndPrimaryIssueSemantics(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='YANG' WHERE id=$1", s.ws)

	// Seed a custom started status to verify weight 75 (above todo=60, below in_progress=80).
	dbfx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": s.ws,
		"key":          "gpu_running",
		"name":         "GPU Running",
		"category":     "started",
		"color":        "#22c55e",
		"is_system":    false,
		"position":     100.0,
	})

	// Asset A: linked to BOTH in_progress issue (assignee=member) and done issue (assignee=owner), plus a hard-deleted dangling issue.
	aRec := s.create(t, "PCB Defect Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "a"})
	s.publishAsset(t, aRec)
	// Asset B: linked ONLY to a done issue and a custom gpu_running issue -> primary is gpu_running (weight 75 > 30).
	bRec := s.create(t, "Wafer Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "b"})
	s.publishAsset(t, bRec)
	// Asset C: unlinked asset.
	cRec := s.create(t, "Standalone Unlinked Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "c"})
	s.publishAsset(t, cRec)

	issueInProgress := s.insertWorkspaceIssue(t, "Train PCB Detector", "in_progress", 31, testutil.Cols{
		"assignee_type": "member",
		"assignee_id":   s.member,
	})
	issueDoneA := s.insertWorkspaceIssue(t, "Initial PCB Import", "done", 32, testutil.Cols{
		"assignee_type": "member",
		"assignee_id":   s.owner,
	})
	issueCustomB := s.insertWorkspaceIssue(t, "Run GPU Custom Pipeline", "gpu_running", 33, testutil.Cols{
		"assignee_type": "member",
		"assignee_id":   s.owner,
	})
	issueDoneB := s.insertWorkspaceIssue(t, "Archive Old Wafer", "done", 34, testutil.Cols{})

	// Link A via asset_location (in_progress + done + dangling hard-deleted issue).
	for _, pair := range []struct {
		ref, desc string
	}{
		{issueInProgress, "input:train"},
		{issueDoneA, "output:import"},
		{uuid.NewString(), "input:deleted_issue"},
	} {
		if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
			ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
			AssetID: aRec.Asset.ID, VersionID: aRec.Version.ID,
			ReferenceID: parseUUID(pair.ref), Description: pair.desc,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Link B via annotation_task (gpu_running) and asset_import_proposal (done).
	dbfx.Insert(t, "annotation_task", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    s.ws,
		"asset_id":        uuidToString(bRec.Asset.ID),
		"version_id":      uuidToString(bRec.Version.ID),
		"spec_id":         uuid.NewString(),
		"title":           "Annotate Wafer",
		"status":          "in_progress",
		"annotator_id":    s.member,
		"reviewer_id":     s.owner,
		"spec_snapshot":   `{}`,
		"created_by":      s.member,
		"created_by_type": "member",
		"issue_id":        issueCustomB,
	})
	dbfx.Insert(t, "asset_import_proposal", testutil.Cols{
		"id":                      uuid.NewString(),
		"workspace_id":            s.ws,
		"issue_id":                issueDoneB,
		"attachment_id":           uuid.NewString(),
		"suggested_name":          "Wafer Dataset",
		"suggested_version_label": "v1",
		"status":                  "confirmed",
		"result_asset_id":         uuidToString(bRec.Asset.ID),
		"result_version_id":       uuidToString(bRec.Version.ID),
		"created_by":              s.member,
		"created_by_type":         "member",
	})

	// 1. Default list: verify linked_issue_summary assembled without N+1 and hard-deleted issue excluded.
	var list service.AssetListResponse
	resp := testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?limit=60", s.member, nil)).Want(200)
	resp.JSON(&list)
	if len(list.Items) != 3 {
		t.Fatalf("expected 3 published assets, got %d", len(list.Items))
	}
	byID := map[string]service.AssetRecord{}
	for _, it := range list.Items {
		byID[uuidToString(it.Asset.ID)] = it
	}
	aSum := byID[uuidToString(aRec.Asset.ID)].LinkedIssueSummary
	if aSum == nil || aSum.TotalLinkedIssues != 2 || aSum.ActiveIssueCount != 1 || aSum.PrimaryIssue == nil || aSum.PrimaryIssue.Identifier != "YANG-31" {
		t.Fatalf("unexpected Asset A summary: %+v", aSum)
	}
	bSum := byID[uuidToString(bRec.Asset.ID)].LinkedIssueSummary
	if bSum == nil || bSum.TotalLinkedIssues != 2 || bSum.ActiveIssueCount != 1 || bSum.PrimaryIssue == nil || bSum.PrimaryIssue.Status != "gpu_running" || bSum.PrimaryIssue.StatusCategory != "started" {
		t.Fatalf("unexpected Asset B summary: %+v", bSum)
	}
	cSum := byID[uuidToString(cRec.Asset.ID)].LinkedIssueSummary
	if cSum == nil || cSum.TotalLinkedIssues != 0 || cSum.ActiveIssueCount != 0 || cSum.PrimaryIssue != nil {
		t.Fatalf("unexpected Asset C summary: %+v", cSum)
	}

	// 2. Desktop backward compatibility: applied_filters MUST contain only string values (no booleans/nulls).
	rawMap := resp.Map()
	af, ok := rawMap["applied_filters"].(map[string]any)
	if !ok {
		t.Fatalf("applied_filters not an object: %#v", rawMap["applied_filters"])
	}
	for k, v := range af {
		if _, isStr := v.(string); !isStr {
			t.Fatalf("applied_filters[%q] = %T (%v), want string for old Desktop compatibility", k, v, v)
		}
	}

	// 3. Primary issue filter MUST NOT leak Asset A or B when filtering issue_status=done (their primary issues are in_progress / gpu_running!).
	var doneList service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_status=done", s.member, nil)).Want(200).JSON(&doneList)
	if len(doneList.Items) != 0 {
		t.Fatalf("issue_status=done must not return assets whose primary_issue is active, got %d", len(doneList.Items))
	}

	// 4. Filter by custom primary issue status & category.
	var startedList service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_status_category=started", s.member, nil)).Want(200).JSON(&startedList)
	if len(startedList.Items) != 2 {
		t.Fatalf("issue_status_category=started count = %d, want 2", len(startedList.Items))
	}

	var customList service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_status=gpu_running", s.member, nil)).Want(200).JSON(&customList)
	if len(customList.Items) != 1 || customList.Items[0].Asset.ID != bRec.Asset.ID {
		t.Fatalf("issue_status=gpu_running returned unexpected items: %+v", customList.Items)
	}

	// 5. Assignee filter operates on primary_issue (owner is assignee of B's primary issue, NOT A's primary issue!).
	var ownerAssigned service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?assignee_id="+s.owner, s.member, nil)).Want(200).JSON(&ownerAssigned)
	if len(ownerAssigned.Items) != 1 || ownerAssigned.Items[0].Asset.ID != bRec.Asset.ID {
		t.Fatalf("assignee_id=owner must match only Asset B (primary assignee), got %d items", len(ownerAssigned.Items))
	}

	// 6. Unlinked filters: has_linked_issue=false, issue_status=none, issue_status_category=none.
	for _, query := range []string{"has_linked_issue=false", "issue_status=none", "issue_status_category=none"} {
		var unlinked service.AssetListResponse
		r := testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?"+query, s.member, nil)).Want(200)
		r.JSON(&unlinked)
		if len(unlinked.Items) != 1 || unlinked.Items[0].Asset.ID != cRec.Asset.ID {
			t.Fatalf("%s returned %d items, want only Asset C", query, len(unlinked.Items))
		}
		for k, v := range r.Map()["applied_filters"].(map[string]any) {
			if _, isStr := v.(string); !isStr {
				t.Fatalf("query %s produced non-string applied_filters[%q]: %T", query, k, v)
			}
		}
	}

	// 7. has_linked_issue=true.
	var linked service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?has_linked_issue=true", s.member, nil)).Want(200).JSON(&linked)
	if len(linked.Items) != 2 {
		t.Fatalf("has_linked_issue=true count = %d, want 2", len(linked.Items))
	}

	// 8. issue_id filter by UUID and by human-readable PREFIX-NUM (case-insensitive) + missing PREFIX-9999.
	for _, param := range []string{issueDoneA, "yang-32", "YANG-32"} {
		var byIssue service.AssetListResponse
		testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_id="+param, s.member, nil)).Want(200).JSON(&byIssue)
		if len(byIssue.Items) != 1 || byIssue.Items[0].Asset.ID != aRec.Asset.ID {
			t.Fatalf("issue_id=%s returned %d items, want Asset A", param, len(byIssue.Items))
		}
	}
	var missingIssue service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_id=YANG-9999", s.member, nil)).Want(200).JSON(&missingIssue)
	if len(missingIssue.Items) != 0 {
		t.Fatalf("non-existent issue_id=YANG-9999 returned %d items, want 0", len(missingIssue.Items))
	}

	// 9. search matches linked issue identifier (YANG-31) and issue title ("Train PCB Detector").
	for _, term := range []string{"YANG-31", "Train%20PCB"} {
		var searched service.AssetListResponse
		testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?search="+term, s.member, nil)).Want(200).JSON(&searched)
		if len(searched.Items) != 1 || searched.Items[0].Asset.ID != aRec.Asset.ID {
			t.Fatalf("search=%s returned %d items, want Asset A", term, len(searched.Items))
		}
	}
}

func TestAssetWorkflowLayer4SecurityIsolation(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='SEC' WHERE id=$1", s.ws)

	rec := s.create(t, "Secret Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "s"})
	s.publishAsset(t, rec)
	issueID := s.insertWorkspaceIssue(t, "Confidential Roadmap Token", "in_progress", 7, testutil.Cols{})
	if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: rec.Asset.ID, VersionID: rec.Version.ID,
		ReferenceID: parseUUID(issueID), Description: "input:train",
	}); err != nil {
		t.Fatal(err)
	}

	taskTokenReq := func(method, path string, body any, ids ...string) *http.Request {
		req := s.request(method, path, s.owner, body, ids...)
		req.Header.Set("X-Actor-Source", "task_token")
		return req
	}

	// 1. All 5 workflow query params are forbidden (403) for task_token callers.
	for _, query := range []string{
		"issue_id=" + issueID,
		"issue_status=in_progress",
		"issue_status_category=started",
		"assignee_id=" + s.owner,
		"has_linked_issue=true",
	} {
		testutil.Call(t, testHandler.ListAssets, taskTokenReq("GET", "/assets?"+query, nil)).Want(403)
	}

	// 2. Standard GET /assets succeeds for task_token, strictly omitting linked_issue_summary.
	res := testutil.Call(t, testHandler.ListAssets, taskTokenReq("GET", "/assets", nil)).Want(200)
	if strings.Contains(res.Text(), "linked_issue_summary") {
		t.Fatalf("task_token response leaked linked_issue_summary: %s", res.Text())
	}

	// 3. search for task_token must NOT match linked issue title or identifier.
	var searchRes service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, taskTokenReq("GET", "/assets?search=Confidential", nil)).Want(200).JSON(&searchRes)
	if len(searchRes.Items) != 0 {
		t.Fatalf("task_token search leaked linked issue title, got %d items", len(searchRes.Items))
	}
	testutil.Call(t, testHandler.ListAssets, taskTokenReq("GET", "/assets?search=SEC-7", nil)).Want(200).JSON(&searchRes)
	if len(searchRes.Items) != 0 {
		t.Fatalf("task_token search leaked linked issue identifier, got %d items", len(searchRes.Items))
	}

	// 4. GET /assets/{assetId}/workflow & POST /assets/{assetId}/collaboration-issues reject task_token with 403.
	assetID := uuidToString(rec.Asset.ID)
	testutil.Call(t, testHandler.GetAssetWorkflow, taskTokenReq("GET", "/workflow", nil, "assetId", assetID)).Want(403)
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, taskTokenReq("POST", "/collaboration-issues", map[string]any{
		"title": "Blocked by guard",
	}, "assetId", assetID)).Want(403)
}

func TestAssetCollaborationIssueCreateAtomicityAndEnqueue(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='COL' WHERE id=$1", s.ws)

	// Set up an online ready runtime, an agent, and a squad led by that agent.
	rtID := dbfx.Runtime(t, "gpu-rt", testutil.Cols{
		"workspace_id": s.ws,
		"owner_id":     s.owner,
	})
	agentID := dbfx.Agent(t, "TrainerBot", rtID, testutil.Cols{
		"workspace_id": s.ws,
		"owner_id":     s.owner,
		"visibility":   "workspace",
	})
	squadID := dbfx.Squad(t, "VisionSquad", agentID, testutil.Cols{
		"workspace_id": s.ws,
		"creator_id":   s.owner,
	})
	dbfx.SquadMember(t, squadID, "agent", agentID)

	rec := s.create(t, "Collaboration Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "collab"})
	s.publishAsset(t, rec)
	assetID := uuidToString(rec.Asset.ID)
	verID := uuidToString(rec.Version.ID)

	// Subscribe to EventAssetChanged to verify issue_id is included on collaboration issue create.
	var evMu sync.Mutex
	var assetChangedEvents []events.Event
	testHandler.Bus.Subscribe(protocol.EventAssetChanged, func(ev events.Event) {
		if ev.WorkspaceID != s.ws {
			return
		}
		evMu.Lock()
		assetChangedEvents = append(assetChangedEvents, ev)
		evMu.Unlock()
	})

	// 1. status="todo" + ready single agent -> 201 + atomic location + audit + non-null enqueued_task_id.
	var todoResp createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"version_id":    verID,
			"flow_template": "train",
			"title":         "Train YOLOv8 on Collab Dataset",
			"description":   "Target mAP@50 >= 0.90",
			"status":        "todo",
			"priority":      "high",
			"assignee_type": "agent",
			"assignee_id":   agentID,
		},
		"assetId", assetID,
	)).Want(201).JSON(&todoResp)

	if todoResp.Location.Kind != "issue" || todoResp.Location.Availability != "available" || todoResp.Location.Description != "input:train" {
		t.Fatalf("unexpected location: %+v", todoResp.Location)
	}
	if todoResp.EnqueuedTaskID == nil || *todoResp.EnqueuedTaskID == "" {
		t.Fatalf("expected non-null enqueued_task_id for todo + ready agent")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND issue_id=$2", *todoResp.EnqueuedTaskID, todoResp.Issue.ID); n != 1 {
		t.Fatalf("enqueued task %s not found in agent_task_queue", *todoResp.EnqueuedTaskID)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_audit WHERE workspace_id=$1 AND asset_id=$2 AND action='collaboration_issue_created'", s.ws, assetID); n != 1 {
		t.Fatalf("expected 1 collaboration_issue_created audit row, got %d", n)
	}
	evMu.Lock()
	foundEventWithIssueID := false
	for _, ev := range assetChangedEvents {
		if payload, ok := ev.Payload.(map[string]any); ok && payload["issue_id"] == todoResp.Issue.ID {
			foundEventWithIssueID = true
		}
	}
	evMu.Unlock()
	if !foundEventWithIssueID {
		t.Fatalf("expected EventAssetChanged carrying issue_id=%s", todoResp.Issue.ID)
	}

	// 2. status="backlog" + ready agent -> 201, enqueued_task_id MUST be nil (parked, 0 tasks enqueued).
	var backlogResp createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template": "process",
			"title":         "Parked Data Cleaning Task",
			"status":        "backlog",
			"assignee_type": "agent",
			"assignee_id":   agentID,
		},
		"assetId", assetID,
	)).Want(201).JSON(&backlogResp)
	if backlogResp.EnqueuedTaskID != nil {
		t.Fatalf("expected nil enqueued_task_id for backlog, got %q", *backlogResp.EnqueuedTaskID)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", backlogResp.Issue.ID); n != 0 {
		t.Fatalf("backlog collaboration issue must not enqueue tasks, got %d", n)
	}

	// 3. status="todo" + ready squad -> 201, enqueued_task_id returns actual squad leader task UUID!
	var squadResp createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template": "annotate",
			"title":         "Squad Annotation Coordination",
			"status":        "todo",
			"assignee_type": "squad",
			"assignee_id":   squadID,
		},
		"assetId", assetID,
	)).Want(201).JSON(&squadResp)
	if squadResp.EnqueuedTaskID == nil || *squadResp.EnqueuedTaskID == "" {
		t.Fatalf("expected non-null enqueued_task_id for todo + ready squad")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND issue_id=$2 AND agent_id=$3", *squadResp.EnqueuedTaskID, squadResp.Issue.ID, agentID); n != 1 {
		t.Fatalf("squad leader enqueued task %s not found in agent_task_queue", *squadResp.EnqueuedTaskID)
	}

	// 4. parent_issue_id + stage=2 -> persisted and triggers issue_child_event(kind='attached').
	parentID := s.insertWorkspaceIssue(t, "Master Training Epic", "in_progress", 99, testutil.Cols{})
	var stagedResp createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template":   "eval",
			"title":           "Stage 2 Evaluation Child",
			"status":          "backlog",
			"parent_issue_id": parentID,
			"stage":           2,
		},
		"assetId", assetID,
	)).Want(201).JSON(&stagedResp)
	if stagedResp.Issue.ParentIssueID == nil || *stagedResp.Issue.ParentIssueID != parentID {
		t.Fatalf("parent_issue_id mismatch: %v", stagedResp.Issue.ParentIssueID)
	}
	if stagedResp.Issue.Stage == nil || *stagedResp.Issue.Stage != 2 {
		t.Fatalf("stage mismatch: %v", stagedResp.Issue.Stage)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_child_event WHERE workspace_id=$1 AND parent_id=$2 AND child_id=$3 AND kind='attached'", s.ws, parentID, stagedResp.Issue.ID); n != 1 {
		t.Fatalf("expected issue_child_event(kind='attached') row, got %d", n)
	}

	// 5. Reject terminal statuses: done, cancelled, and custom done category -> 400.
	dbfx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": s.ws,
		"key":          "shipped_done",
		"name":         "Shipped",
		"category":     "done",
		"color":        "#3b82f6",
		"is_system":    false,
		"position":     200.0,
	})
	for _, st := range []string{"done", "cancelled", "shipped_done"} {
		testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
			"POST", "/collaboration-issues", s.owner,
			map[string]any{"title": "Invalid terminal " + st, "status": st},
			"assetId", assetID,
		)).Want(400)
	}

	// 6. Cross-workspace parent_issue_id -> 400.
	otherWS := dbfx.Workspace(t, "Other WS", "other-"+uuid.NewString())
	dbfx.Cleanup(t, "DELETE FROM issue WHERE workspace_id=$1", otherWS)
	foreignParent := dbfx.Insert(t, "issue", testutil.Cols{
		"workspace_id": otherWS,
		"title":        "Foreign Parent",
		"status":       "todo",
		"priority":     "none",
		"creator_type": "member",
		"creator_id":   s.owner,
		"number":       1,
		"position":     1.0,
	})
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{"title": "Cross WS Child", "status": "todo", "parent_issue_id": foreignParent},
		"assetId", assetID,
	)).Want(400)

	// 7. Archived asset -> 409 Conflict.
	testutil.Call(t, testHandler.ArchiveAsset, s.request("POST", "/archive", s.owner, nil, "assetId", assetID)).Want(200)
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{"title": "Archived Asset Issue", "status": "todo"},
		"assetId", assetID,
	)).Want(409)
}

func TestAssetWorkflowLineageCycleSafeTruncationAndEvaluations(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='LIN' WHERE id=$1", s.ws)

	// Build a 5-node chain: n0 -> n1 -> n2 -> n3 -> n4 (model) plus a cycle n2 -> n0!
	nodes := make([]service.AssetRecord, 5)
	for i := 0; i < 4; i++ {
		nodes[i] = s.create(t, fmt.Sprintf("Dataset Step %d", i), service.AssetVersionInput{Label: "v1", SourceSummary: "step"})
		s.publishAsset(t, nodes[i])
	}
	nodes[4] = s.createModel(t, "Final Model", service.AssetVersionInput{Label: "v1", SourceSummary: "trained"})
	s.publishAsset(t, nodes[4])

	for i := 0; i < 4; i++ {
		if err := testHandler.Queries.CreateAssetRelation(context.Background(), db.CreateAssetRelationParams{
			ID:              parseUUID(uuid.NewString()),
			WorkspaceID:     parseUUID(s.ws),
			AssetID:         nodes[i+1].Asset.ID,
			VersionID:       nodes[i+1].Version.ID,
			SourceVersionID: nodes[i].Version.ID,
			Kind:            "derived_from",
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Inject a direct cycle: n0 derived_from n2 (so n0 -> n1 -> n2 -> n0 is cyclic).
	if err := testHandler.Queries.CreateAssetRelation(context.Background(), db.CreateAssetRelationParams{
		ID:              parseUUID(uuid.NewString()),
		WorkspaceID:     parseUUID(s.ws),
		AssetID:         nodes[0].Asset.ID,
		VersionID:       nodes[0].Version.ID,
		SourceVersionID: nodes[2].Version.ID,
		Kind:            "derived_from",
	}); err != nil {
		t.Fatal(err)
	}

	// Attach a training job producing nodes[4] from nodes[3] under an issue, plus an evaluation on nodes[4].
	trainIssueID := s.insertWorkspaceIssue(t, "Train Final Model", "done", 40, testutil.Cols{})
	dbfx.Insert(t, "training_job", testutil.Cols{
		"id":                      uuid.NewString(),
		"workspace_id":            s.ws,
		"operation_id":            "op-lin-1",
		"status":                  "succeeded",
		"title":                   "YOLO Final Run",
		"recipe":                  `{}`,
		"recipe_digest":           strings.Repeat("a", 64),
		"dataset_asset_id":        uuidToString(nodes[3].Asset.ID),
		"dataset_version_id":      uuidToString(nodes[3].Version.ID),
		"dataset_manifest_digest": strings.Repeat("b", 64),
		"output_asset_id":         uuidToString(nodes[4].Asset.ID),
		"output_version_id":       uuidToString(nodes[4].Version.ID),
		"created_by":              s.member,
		"created_by_type":         "member",
		"issue_id":                trainIssueID,
		"result":                  `{}`,
	})
	evalRunID := uuid.NewString()
	dbfx.Insert(t, "asset_evaluation", testutil.Cols{
		"id":                 uuid.NewString(),
		"workspace_id":       s.ws,
		"training_run_id":    evalRunID,
		"model_version_id":   uuidToString(nodes[4].Version.ID),
		"dataset_version_id": uuidToString(nodes[3].Version.ID),
		"dataset_manifest":   strings.Repeat("b", 64),
		"split":              "val",
		"protocol":           "coco_det",
		"code_sha256":        strings.Repeat("c", 64),
		"environment_sha256": strings.Repeat("d", 64),
		"device":             "cuda:0",
		"metrics":            `{"mAP50":0.942}`,
		"context_digest":     strings.Repeat("e", 64),
		"source":             "training",
	})

	// Attach an input-side data processing job to nodes[3] via input:data_processing location.
	dpIssueID := s.insertWorkspaceIssue(t, "Clean Dataset Step 3", "in_progress", 41, testutil.Cols{})
	if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: nodes[3].Asset.ID, VersionID: nodes[3].Version.ID,
		ReferenceID: parseUUID(dpIssueID), Description: "input:data_processing",
	}); err != nil {
		t.Fatal(err)
	}
	dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    s.ws,
		"issue_id":        dpIssueID,
		"job_type":        "clean",
		"status":          "queued",
		"title":           "Clean Step 3",
		"source_refs":     fmt.Sprintf(`{"asset_id":"%s","version_id":"%s"}`, uuidToString(nodes[3].Asset.ID), uuidToString(nodes[3].Version.ID)),
		"params":          `{}`,
		"preview_summary": `{}`,
		"report":          `{}`,
		"created_by":      s.member,
		"created_by_type": "member",
	})

	// Query workflow for nodes[4] (model) with lineage_depth=2 -> must stop cleanly despite cycle & report truncated_upstream=true!
	var modelWF service.AssetWorkflowResponse
	testutil.Call(t, testHandler.GetAssetWorkflow, s.request(
		"GET", "/workflow?lineage_depth=2", s.member, nil,
		"assetId", uuidToString(nodes[4].Asset.ID),
	)).Want(200).JSON(&modelWF)

	if !modelWF.Lineage.TruncatedUpstream {
		t.Fatalf("expected truncated_upstream=true for 4-hop ancestor chain with depth=2")
	}
	if modelWF.Lineage.TruncatedDownstream {
		t.Fatalf("expected truncated_downstream=false for terminal model node")
	}
	if len(modelWF.Lineage.Nodes) != 3 { // n2 (depth -2), n3 (depth -1), n4 (depth 0)
		t.Fatalf("expected 3 nodes at depth 2, got %d: %+v", len(modelWF.Lineage.Nodes), modelWF.Lineage.Nodes)
	}
	if modelWF.LatestEvaluation == nil || len(modelWF.Evaluations) != 1 {
		t.Fatalf("expected latest_evaluation + 1 evaluation on model, got latest=%+v len=%d", modelWF.LatestEvaluation, len(modelWF.Evaluations))
	}
	// Edge n3 -> n4 should carry training issue LIN-40.
	foundEdgeIssue := false
	for _, e := range modelWF.Lineage.Edges {
		if e.TargetVersionID == uuidToString(nodes[4].Version.ID) && e.IssueIdentifier == "LIN-40" && e.ActionKind == "training" {
			foundEdgeIssue = true
		}
	}
	if !foundEdgeIssue {
		t.Fatalf("expected training edge with LIN-40, got edges: %+v", modelWF.Lineage.Edges)
	}

	// Query workflow for nodes[3]: must include input-side data_processing job via input:data_processing location!
	var step3WF service.AssetWorkflowResponse
	testutil.Call(t, testHandler.GetAssetWorkflow, s.request(
		"GET", "/workflow?lineage_depth=3", s.member, nil,
		"assetId", uuidToString(nodes[3].Asset.ID),
	)).Want(200).JSON(&step3WF)

	foundDPActivity := false
	for _, act := range step3WF.Activities {
		if act.Kind == service.WorkflowActivityKindDataProcessing && act.IssueIdentifier == "LIN-41" {
			foundDPActivity = true
		}
	}
	if !foundDPActivity {
		t.Fatalf("expected input-side data processing activity LIN-41 on source dataset workflow, got: %+v", step3WF.Activities)
	}

	// Verify 12-node hard cap with wide downstream fan-out (15 children from nodes[0]).
	for i := 0; i < 15; i++ {
		child := s.create(t, fmt.Sprintf("Fanout Child %02d", i), service.AssetVersionInput{Label: "v1", SourceSummary: "fanout"})
		s.publishAsset(t, child)
		if err := testHandler.Queries.CreateAssetRelation(context.Background(), db.CreateAssetRelationParams{
			ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
			AssetID: child.Asset.ID, VersionID: child.Version.ID,
			SourceVersionID: nodes[0].Version.ID, Kind: "derived_from",
		}); err != nil {
			t.Fatal(err)
		}
	}
	var fanoutWF service.AssetWorkflowResponse
	testutil.Call(t, testHandler.GetAssetWorkflow, s.request(
		"GET", "/workflow?lineage_depth=2", s.member, nil,
		"assetId", uuidToString(nodes[0].Asset.ID),
	)).Want(200).JSON(&fanoutWF)
	if len(fanoutWF.Lineage.Nodes) > 12 {
		t.Fatalf("lineage node cap exceeded: got %d, max 12", len(fanoutWF.Lineage.Nodes))
	}
	if !fanoutWF.Lineage.TruncatedDownstream {
		t.Fatalf("expected truncated_downstream=true when >12 downstream nodes exist")
	}
}

func TestIssueAssetsMatrixAndCrossWorkspaceIsolation(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='ISS' WHERE id=$1", s.ws)

	issueID := s.insertWorkspaceIssue(t, "End-to-End CV Pipeline", "in_progress", 55, testutil.Cols{})

	// Create assets for every branch of §3.3 matrix.
	dsCollabIn := s.create(t, "Collab Input DS", service.AssetVersionInput{Label: "v1", SourceSummary: "in"})
	dsAnn := s.create(t, "Annotation DS", service.AssetVersionInput{Label: "v1", SourceSummary: "ann"})
	var dsAnnOut service.AssetVersionResponse
	testutil.Call(t, testHandler.SaveAssetVersion, s.request("POST", "/versions", s.member, service.AssetVersionInput{Label: "v2", SourceSummary: "ann out"}, "assetId", uuidToString(dsAnn.Asset.ID))).Want(201).JSON(&dsAnnOut)

	dsMergeA := s.create(t, "Merge Source A", service.AssetVersionInput{Label: "v1", SourceSummary: "mA"})
	dsMergeB := s.create(t, "Merge Source B", service.AssetVersionInput{Label: "v1", SourceSummary: "mB"})
	dsMergeOut := s.create(t, "Merged Output DS", service.AssetVersionInput{Label: "v1", SourceSummary: "mOut"})
	dsImportOut := s.create(t, "Imported Output DS", service.AssetVersionInput{Label: "v1", SourceSummary: "imp"})

	modelParam := s.createModel(t, "Preannotate Model L1 Params", service.AssetVersionInput{Label: "v1", SourceSummary: "m1"})
	modelReport := s.createModel(t, "Preannotate Model L2 Report", service.AssetVersionInput{Label: "v1", SourceSummary: "m2"})
	modelPreview := s.createModel(t, "Preannotate Model L3 Preview", service.AssetVersionInput{Label: "v1", SourceSummary: "m3"})
	dsPreAnnTarget := s.create(t, "Preannotate Target Task DS", service.AssetVersionInput{Label: "v1", SourceSummary: "tDS"})

	modelBase := s.createModel(t, "Base Pretrained Model", service.AssetVersionInput{Label: "v1", SourceSummary: "base"})
	modelTrainedOut := s.createModel(t, "Trained Output Model", service.AssetVersionInput{Label: "v1", SourceSummary: "trained"})

	// 1. asset_location input + output
	_ = testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: dsCollabIn.Asset.ID, VersionID: dsCollabIn.Version.ID,
		ReferenceID: parseUUID(issueID), Description: "input:train",
	})
	_ = testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: modelTrainedOut.Asset.ID, VersionID: modelTrainedOut.Version.ID,
		ReferenceID: parseUUID(issueID), Description: "output:training",
	})

	// 2. asset_import_proposal output
	dbfx.Insert(t, "asset_import_proposal", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "attachment_id": uuid.NewString(),
		"suggested_name": "Imported Output DS", "suggested_version_label": "v1", "status": "confirmed",
		"result_asset_id": uuidToString(dsImportOut.Asset.ID), "result_version_id": uuidToString(dsImportOut.Version.ID),
		"created_by": s.member, "created_by_type": "member",
	})

	// 3. annotation_task input + output
	dbfx.Insert(t, "annotation_task", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID,
		"asset_id": uuidToString(dsAnn.Asset.ID), "version_id": uuidToString(dsAnn.Version.ID),
		"output_version_id": uuidToString(dsAnnOut.ID),
		"spec_id": uuid.NewString(), "title": "Annotate", "status": "published",
		"annotator_id": s.member, "reviewer_id": s.owner, "spec_snapshot": `{}`,
		"created_by": s.member, "created_by_type": "member",
	})
	targetAnnTaskID := dbfx.Insert(t, "annotation_task", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws,
		"asset_id": uuidToString(dsPreAnnTarget.Asset.ID), "version_id": uuidToString(dsPreAnnTarget.Version.ID),
		"spec_id": uuid.NewString(), "title": "Preannotate Target", "status": "in_progress",
		"annotator_id": s.member, "reviewer_id": s.owner, "spec_snapshot": `{}`,
		"created_by": s.member, "created_by_type": "member",
	})

	// 4. dataset_processing_job: merge (inputs + output) + 3-level model_preannotate fallback!
	mergeSrc, _ := json.Marshal(map[string]any{
		"sources": []map[string]string{
			{"asset_id": uuidToString(dsMergeA.Asset.ID), "version_id": uuidToString(dsMergeA.Version.ID)},
			{"asset_id": uuidToString(dsMergeB.Asset.ID), "version_id": uuidToString(dsMergeB.Version.ID)},
		},
	})
	dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "job_type": "merge", "status": "succeeded",
		"title": "Merge A+B", "source_refs": string(mergeSrc), "params": `{}`, "preview_summary": `{}`, "report": `{}`,
		"result_asset_id": uuidToString(dsMergeOut.Asset.ID), "result_version_id": uuidToString(dsMergeOut.Version.ID),
		"created_by": s.member, "created_by_type": "member",
	})
	// Level 1: params.{model_asset_id, model_version_id} + target_annotation_task_id
	dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "job_type": "model_preannotate", "status": "succeeded",
		"title": "Preannotate L1", "source_refs": `{}`,
		"params": fmt.Sprintf(`{"model_asset_id":"%s","model_version_id":"%s"}`, uuidToString(modelParam.Asset.ID), uuidToString(modelParam.Version.ID)),
		"preview_summary": `{}`, "report": `{}`, "target_annotation_task_id": targetAnnTaskID,
		"created_by": s.member, "created_by_type": "member",
	})
	// Level 2: report.selected_model.candidate.{asset_id, version_id}
	dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "job_type": "model_preannotate", "status": "succeeded",
		"title": "Preannotate L2", "source_refs": `{}`, "params": `{}`, "preview_summary": `{}`,
		"report": fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":"%s","version_id":"%s"}}}`, uuidToString(modelReport.Asset.ID), uuidToString(modelReport.Version.ID)),
		"created_by": s.member, "created_by_type": "member",
	})
	// Level 3: preview_summary.{model_asset_id, model_version_id}
	dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "job_type": "model_preannotate", "status": "proposed",
		"title": "Preannotate L3", "source_refs": `{}`, "params": `{}`, "report": `{}`,
		"preview_summary": fmt.Sprintf(`{"model_asset_id":"%s","model_version_id":"%s"}`, uuidToString(modelPreview.Asset.ID), uuidToString(modelPreview.Version.ID)),
		"created_by": s.member, "created_by_type": "member",
	})

	// 5. training_job (dataset + base_model -> inputs; output_asset -> outputs, deduplicated with asset_location!)
	dbfx.Insert(t, "training_job", testutil.Cols{
		"id": uuid.NewString(),
		"workspace_id": s.ws, "issue_id": issueID, "operation_id": "op-iss-55", "status": "succeeded",
		"title": "Train 55", "recipe": `{}`, "recipe_digest": strings.Repeat("a", 64),
		"dataset_asset_id": uuidToString(dsCollabIn.Asset.ID), "dataset_version_id": uuidToString(dsCollabIn.Version.ID),
		"dataset_manifest_digest": strings.Repeat("b", 64),
		"base_model_asset_id": uuidToString(modelBase.Asset.ID), "base_model_version_id": uuidToString(modelBase.Version.ID),
		"output_asset_id": uuidToString(modelTrainedOut.Asset.ID), "output_version_id": uuidToString(modelTrainedOut.Version.ID),
		"created_by": s.member, "created_by_type": "member", "result": `{}`,
	})

	// Query by human-readable identifier ISS-55!
	req := testutil.JSONRequest("GET", "/api/issues/ISS-55/assets", nil)
	testutil.WithHeaders(req, "X-User-ID", s.member, "X-Workspace-ID", s.ws)
	req = testutil.WithURLParams(req, "id", "ISS-55")

	var out service.IssueLinkedAssetsResponse
	testutil.Call(t, testHandler.GetIssueAssets, req).Want(200).JSON(&out)

	if out.IssueIdentifier != "ISS-55" || out.IssueID != issueID {
		t.Fatalf("unexpected issue identity: %+v", out)
	}
	inputMap := map[string]service.IssueLinkedAssetItem{}
	for _, it := range out.Inputs {
		inputMap[it.AssetID+":"+it.VersionID] = it
	}
	outputMap := map[string]service.IssueLinkedAssetItem{}
	for _, it := range out.Outputs {
		outputMap[it.AssetID+":"+it.VersionID] = it
	}

	// Verify all 9 expected inputs exist and dsCollabIn merges sources [asset_location, training_job].
	wantInputs := []struct{ asset, ver string }{
		{uuidToString(dsCollabIn.Asset.ID), uuidToString(dsCollabIn.Version.ID)},
		{uuidToString(dsAnn.Asset.ID), uuidToString(dsAnn.Version.ID)},
		{uuidToString(dsMergeA.Asset.ID), uuidToString(dsMergeA.Version.ID)},
		{uuidToString(dsMergeB.Asset.ID), uuidToString(dsMergeB.Version.ID)},
		{uuidToString(modelParam.Asset.ID), uuidToString(modelParam.Version.ID)},
		{uuidToString(modelReport.Asset.ID), uuidToString(modelReport.Version.ID)},
		{uuidToString(modelPreview.Asset.ID), uuidToString(modelPreview.Version.ID)},
		{uuidToString(dsPreAnnTarget.Asset.ID), uuidToString(dsPreAnnTarget.Version.ID)},
		{uuidToString(modelBase.Asset.ID), uuidToString(modelBase.Version.ID)},
	}
	for _, w := range wantInputs {
		if _, ok := inputMap[w.asset+":"+w.ver]; !ok {
			t.Errorf("missing expected input (%s, %s) in inputs: %+v", w.asset, w.ver, out.Inputs)
		}
	}
	if len(inputMap[uuidToString(dsCollabIn.Asset.ID)+":"+uuidToString(dsCollabIn.Version.ID)].Sources) != 2 {
		t.Errorf("expected dsCollabIn to merge 2 sources, got %+v", inputMap[uuidToString(dsCollabIn.Asset.ID)+":"+uuidToString(dsCollabIn.Version.ID)].Sources)
	}

	// Verify all 4 expected outputs exist and modelTrainedOut merges [asset_location, training_job].
	wantOutputs := []struct{ asset, ver string }{
		{uuidToString(modelTrainedOut.Asset.ID), uuidToString(modelTrainedOut.Version.ID)},
		{uuidToString(dsImportOut.Asset.ID), uuidToString(dsImportOut.Version.ID)},
		{uuidToString(dsAnn.Asset.ID), uuidToString(dsAnnOut.ID)},
		{uuidToString(dsMergeOut.Asset.ID), uuidToString(dsMergeOut.Version.ID)},
	}
	for _, w := range wantOutputs {
		if _, ok := outputMap[w.asset+":"+w.ver]; !ok {
			t.Errorf("missing expected output (%s, %s) in outputs: %+v", w.asset, w.ver, out.Outputs)
		}
	}
	if len(outputMap[uuidToString(modelTrainedOut.Asset.ID)+":"+uuidToString(modelTrainedOut.Version.ID)].Sources) != 2 {
		t.Errorf("expected modelTrainedOut to merge 2 sources, got %+v", outputMap[uuidToString(modelTrainedOut.Asset.ID)+":"+uuidToString(modelTrainedOut.Version.ID)].Sources)
	}

	// Cross-workspace isolation: member of another workspace cannot read workspace A's issue assets.
	otherWS := dbfx.Workspace(t, "Foreign WS", "foreign-"+uuid.NewString())
	foreignUser := dbfx.User(t, "Foreign User", uuid.NewString()+"@example.test")
	dbfx.Member(t, otherWS, foreignUser, "owner")
	crossReq := testutil.JSONRequest("GET", "/api/issues/"+issueID+"/assets", nil)
	testutil.WithHeaders(crossReq, "X-User-ID", foreignUser, "X-Workspace-ID", otherWS)
	crossReq = testutil.WithURLParams(crossReq, "id", issueID)
	testutil.Call(t, testHandler.GetIssueAssets, crossReq).Want(404)
}

func TestAssetWorkflowIndexPlanVerification(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	ws := parseUUID(s.ws)
	// Seed synthetic asset_relation rows + ANALYZE inside the rolled-back tx so PG
	// planner distinguishes leading-column selectivity between 733 (version_id) and 734 (source_version_id).
	if _, err := tx.Exec(ctx, `
		INSERT INTO asset_relation (id, workspace_id, asset_id, version_id, source_version_id, kind)
		SELECT gen_random_uuid(), $1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'derived_from'
		FROM generate_series(1, 200)
	`, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "ANALYZE asset_relation"); err != nil {
		t.Fatal(err)
	}
	// Force planner to prefer indexes even on small test tables so we verify every new index is usable.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}

	dummyID := parseUUID(uuid.NewString())

	checks := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name:      "730_asset_location_issue_asset",
			query:     "EXPLAIN SELECT * FROM asset_location WHERE workspace_id=$1 AND asset_id=$2 AND kind='issue' AND reference_id IS NOT NULL ORDER BY created_at DESC LIMIT 20",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_location_issue_asset",
		},
		{
			name:      "731_asset_location_issue_ref",
			query:     "EXPLAIN SELECT * FROM asset_location WHERE workspace_id=$1 AND kind='issue' AND reference_id=$2",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_location_issue_ref",
		},
		{
			name:      "733_asset_relation_version_source",
			query:     "EXPLAIN SELECT source_version_id, kind FROM asset_relation WHERE workspace_id=$1 AND version_id=$2",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_relation_version_source",
		},
		{
			name:      "734_asset_relation_source_version",
			query:     "EXPLAIN SELECT version_id, kind FROM asset_relation WHERE workspace_id=$1 AND source_version_id=$2",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_relation_source_version",
		},
		{
			name:      "735_asset_evaluation_model_version",
			query:     "EXPLAIN SELECT * FROM asset_evaluation WHERE workspace_id=$1 AND model_version_id=$2 ORDER BY created_at DESC, id DESC LIMIT 10",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_evaluation_model_version",
		},
		{
			name:      "736_asset_import_proposal_issue",
			query:     "EXPLAIN SELECT * FROM asset_import_proposal WHERE workspace_id=$1 AND issue_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_import_proposal_issue",
		},
		{
			name:      "737_asset_import_proposal_result_asset",
			query:     "EXPLAIN SELECT * FROM asset_import_proposal WHERE workspace_id=$1 AND result_asset_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_asset_import_proposal_result_asset",
		},
		{
			name:      "738_annotation_task_asset",
			query:     "EXPLAIN SELECT * FROM annotation_task WHERE workspace_id=$1 AND asset_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_annotation_task_asset",
		},
		{
			name:      "739_dataset_processing_job_issue",
			query:     "EXPLAIN SELECT * FROM dataset_processing_job WHERE workspace_id=$1 AND issue_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_dataset_processing_job_issue",
		},
		{
			name:      "740_dataset_processing_job_result_asset",
			query:     "EXPLAIN SELECT * FROM dataset_processing_job WHERE workspace_id=$1 AND result_asset_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_dataset_processing_job_result_asset",
		},
		{
			name:      "741_dataset_processing_job_target_asset",
			query:     "EXPLAIN SELECT * FROM dataset_processing_job WHERE workspace_id=$1 AND target_asset_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_dataset_processing_job_target_asset",
		},
		{
			name:      "742_training_job_issue",
			query:     "EXPLAIN SELECT * FROM training_job WHERE workspace_id=$1 AND issue_id=$2 ORDER BY updated_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_training_job_issue",
		},
		{
			name:      "743_training_job_dataset_asset",
			query:     "EXPLAIN SELECT * FROM training_job WHERE workspace_id=$1 AND dataset_asset_id=$2 ORDER BY created_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_training_job_dataset_asset",
		},
		{
			name:      "744_training_job_base_model_asset",
			query:     "EXPLAIN SELECT * FROM training_job WHERE workspace_id=$1 AND base_model_asset_id=$2 ORDER BY created_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_training_job_base_model_asset",
		},
		{
			name:      "745_training_job_output_asset",
			query:     "EXPLAIN SELECT * FROM training_job WHERE workspace_id=$1 AND output_asset_id=$2 ORDER BY created_at DESC",
			args:      []any{ws, dummyID},
			wantIndex: "idx_training_job_output_asset",
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := tx.Query(ctx, tc.query, tc.args...)
			if err != nil {
				t.Fatalf("explain failed: %v", err)
			}
			var plan strings.Builder
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				plan.WriteString(line)
				plan.WriteByte('\n')
			}
			rows.Close()
			if !strings.Contains(plan.String(), tc.wantIndex) {
				t.Fatalf("expected index %q in plan, got:\n%s", tc.wantIndex, plan.String())
			}
		})
	}
}

func TestAssetWorkflowListCombinedDeletedIssueFilter(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='DEL' WHERE id=$1", s.ws)

	rec := s.create(t, "Dataset With Deleted Ref", service.AssetVersionInput{Label: "v1", SourceSummary: "del"})
	s.publishAsset(t, rec)

	liveIssueID := s.insertWorkspaceIssue(t, "Active Training Issue", "in_progress", 10, testutil.Cols{
		"assignee_type": "member",
		"assignee_id":   s.member,
	})
	deletedIssueID := uuid.NewString()

	for _, pair := range []struct{ ref, desc string }{
		{liveIssueID, "input:train"},
		{deletedIssueID, "input:deleted_history"},
	} {
		if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
			ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
			AssetID: rec.Asset.ID, VersionID: rec.Version.ID,
			ReferenceID: parseUUID(pair.ref), Description: pair.desc,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Both existence mode and primary_issue combined filter modes must strictly exclude hard-deleted issue references.
	for _, query := range []string{
		"issue_id=" + deletedIssueID,
		"issue_id=" + deletedIssueID + "&issue_status=in_progress",
		"issue_id=" + deletedIssueID + "&issue_status_category=started",
		"issue_id=" + deletedIssueID + "&assignee_id=" + s.member,
	} {
		var out service.AssetListResponse
		testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?"+query, s.member, nil)).Want(200).JSON(&out)
		if len(out.Items) != 0 {
			t.Fatalf("GET /assets?%s leaked asset via hard-deleted issue_id: got %d items", query, len(out.Items))
		}
	}

	// Sanity: combining live issue_id with primary_issue filters still returns the asset.
	var liveOut service.AssetListResponse
	testutil.Call(t, testHandler.ListAssets, s.request("GET", "/assets?issue_id="+liveIssueID+"&issue_status=in_progress", s.member, nil)).Want(200).JSON(&liveOut)
	if len(liveOut.Items) != 1 || liveOut.Items[0].Asset.ID != rec.Asset.ID {
		t.Fatalf("expected live combined filter to return asset, got %d items", len(liveOut.Items))
	}
}

func TestAssetWorkflowCrossAssetDataJobIsolationAndLineageEdgeSourcePriority(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	dbfx.Exec(t, "UPDATE workspace SET issue_prefix='ISO' WHERE id=$1", s.ws)

	dsX := s.create(t, "Dataset X", service.AssetVersionInput{Label: "v1", SourceSummary: "x"})
	s.publishAsset(t, dsX)
	dsX2 := s.create(t, "Dataset X2 Output", service.AssetVersionInput{Label: "v1", SourceSummary: "x2"})
	s.publishAsset(t, dsX2)
	dsY := s.create(t, "Dataset Y", service.AssetVersionInput{Label: "v1", SourceSummary: "y"})
	s.publishAsset(t, dsY)
	dsW := s.create(t, "Dataset W Output", service.AssetVersionInput{Label: "v1", SourceSummary: "w"})
	s.publishAsset(t, dsW)

	sharedIssueID := s.insertWorkspaceIssue(t, "Shared Batch Cleaning Issue", "in_progress", 60, testutil.Cols{})

	// Both X and Y have input:data_processing bound to sharedIssueID.
	for _, a := range []service.AssetRecord{dsX, dsY} {
		if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
			ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
			AssetID: a.Asset.ID, VersionID: a.Version.ID,
			ReferenceID: parseUUID(sharedIssueID), Description: "input:data_processing",
		}); err != nil {
			t.Fatal(err)
		}
	}

	jobAID := dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id":                uuid.NewString(),
		"workspace_id":      s.ws,
		"issue_id":          sharedIssueID,
		"job_type":          "clean",
		"status":            "succeeded",
		"title":             "Clean Dataset X",
		"source_refs":       fmt.Sprintf(`{"asset_id":"%s","version_id":"%s"}`, uuidToString(dsX.Asset.ID), uuidToString(dsX.Version.ID)),
		"params":            `{}`,
		"preview_summary":   `{}`,
		"report":            `{}`,
		"result_asset_id":   uuidToString(dsX2.Asset.ID),
		"result_version_id": uuidToString(dsX2.Version.ID),
		"created_by":        s.member,
		"created_by_type":   "member",
	})
	jobBID := dbfx.Insert(t, "dataset_processing_job", testutil.Cols{
		"id":                uuid.NewString(),
		"workspace_id":      s.ws,
		"issue_id":          sharedIssueID,
		"job_type":          "clean",
		"status":            "succeeded",
		"title":             "Clean Dataset Y (Unrelated)",
		"source_refs":       fmt.Sprintf(`{"asset_id":"%s","version_id":"%s"}`, uuidToString(dsY.Asset.ID), uuidToString(dsY.Version.ID)),
		"params":            `{}`,
		"preview_summary":   `{}`,
		"report":            `{}`,
		"result_asset_id":   uuidToString(dsW.Asset.ID),
		"result_version_id": uuidToString(dsW.Version.ID),
		"created_by":        s.member,
		"created_by_type":   "member",
	})

	// Also verify Fix 6: attach lineage X -> X2 with a deleted-issue output:custom asset_location AND a live data_processing job.
	if err := testHandler.Queries.CreateAssetRelation(context.Background(), db.CreateAssetRelationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: dsX2.Asset.ID, VersionID: dsX2.Version.ID,
		SourceVersionID: dsX.Version.ID, Kind: "derived_from",
	}); err != nil {
		t.Fatal(err)
	}
	if err := testHandler.Queries.InsertAssetIssueLocation(context.Background(), db.InsertAssetIssueLocationParams{
		ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(s.ws),
		AssetID: dsX2.Asset.ID, VersionID: dsX2.Version.ID,
		ReferenceID: parseUUID(uuid.NewString()), Description: "output:deleted_shadow",
	}); err != nil {
		t.Fatal(err)
	}

	var wf service.AssetWorkflowResponse
	testutil.Call(t, testHandler.GetAssetWorkflow, s.request(
		"GET", "/workflow?lineage_depth=2", s.member, nil,
		"assetId", uuidToString(dsX.Asset.ID),
	)).Want(200).JSON(&wf)

	// Activities for X MUST contain Job A and MUST NOT contain Job B.
	foundJobA := false
	for _, act := range wf.Activities {
		if act.ID == "data_processing_job:"+jobAID {
			foundJobA = true
		}
		if act.ID == "data_processing_job:"+jobBID {
			t.Fatalf("cross-asset contamination: Dataset X activities included unrelated Job B (%s)", jobBID)
		}
	}
	if !foundJobA {
		t.Fatalf("expected Dataset X activities to include Job A (%s), got %+v", jobAID, wf.Activities)
	}

	// linked_issues[sharedIssueID].output_assets MUST include X2 and MUST NOT include W.
	foundShared := false
	for _, li := range wf.LinkedIssues {
		if li.ID != sharedIssueID {
			continue
		}
		foundShared = true
		foundX2 := false
		for _, oa := range li.OutputAssets {
			if oa.AssetID == uuidToString(dsX2.Asset.ID) {
				foundX2 = true
			}
			if oa.AssetID == uuidToString(dsW.Asset.ID) {
				t.Fatalf("cross-asset contamination: Dataset X linked_issue output_assets included unrelated Dataset W (%s)", oa.AssetID)
			}
		}
		if !foundX2 {
			t.Fatalf("expected Dataset X2 in linked_issue output_assets, got %+v", li.OutputAssets)
		}
	}
	if !foundShared {
		t.Fatalf("expected shared issue %s in Dataset X linked_issues", sharedIssueID)
	}

	// Lineage edge X -> X2 must resolve to live sharedIssueID (ISO-60), NOT be shadowed by deleted asset_location.
	foundLiveEdge := false
	for _, e := range wf.Lineage.Edges {
		if e.TargetVersionID == uuidToString(dsX2.Version.ID) && e.IssueID != nil && *e.IssueID == sharedIssueID && e.IssueIdentifier == "ISO-60" && e.ActionKind == "data_processing" {
			foundLiveEdge = true
		}
	}
	if !foundLiveEdge {
		t.Fatalf("expected lineage edge X->X2 to resolve live ISO-60 data_processing source, got %+v", wf.Lineage.Edges)
	}
}

func TestCreateDataJobRecordInputLocationWriteBack(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	ctx := context.Background()

	// Wire a temporary DataProcessingService on testHandler so createDataJobRecord runs end-to-end.
	dpSvc := service.NewDataProcessingService(testHandler.Queries, testPool, nil, nil, nil, testHandler.Bus)
	priorDP := testHandler.DataProcessing
	testHandler.DataProcessing = dpSvc
	t.Cleanup(func() { testHandler.DataProcessing = priorDP })

	issueID := s.insertWorkspaceIssue(t, "Pipeline Writeback Issue", "in_progress", 70, testutil.Cols{})
	ds1 := s.create(t, "WB DS 1", service.AssetVersionInput{Label: "v1", SourceSummary: "1"})
	s.publishAsset(t, ds1)
	ds2 := s.create(t, "WB DS 2", service.AssetVersionInput{Label: "v1", SourceSummary: "2"})
	s.publishAsset(t, ds2)
	for _, ds := range []service.AssetRecord{ds1, ds2} {
		dbfx.Insert(t, "asset_file", testutil.Cols{
			"id":            uuid.NewString(),
			"workspace_id":  s.ws,
			"asset_id":      uuidToString(ds.Asset.ID),
			"version_id":    uuidToString(ds.Version.ID),
			"relative_path": "images/sample.jpg",
			"role":          "image",
			"size_bytes":    512,
			"sha256":        strings.Repeat("1", 64),
		})
	}

	// Published + verified model with weights file for model_preannotate selection.
	modelRec := s.createModel(t, "WB Detector Model", service.AssetVersionInput{
		Label:         "v1",
		SourceSummary: "detector",
	})
	s.publishAsset(t, modelRec)
	dbfx.Exec(t, `UPDATE asset_version SET verification_status='verified', metadata='{"framework":"ultralytics","task_type":"detection","classes":["defect"]}'::jsonb WHERE id=$1`, uuidToString(modelRec.Version.ID))
	fileID := dbfx.Insert(t, "asset_file", testutil.Cols{
		"id":            uuid.NewString(),
		"workspace_id":  s.ws,
		"asset_id":      uuidToString(modelRec.Asset.ID),
		"version_id":    uuidToString(modelRec.Version.ID),
		"relative_path": "weights/best.pt",
		"role":          "weights",
		"size_bytes":    1024,
		"sha256":        strings.Repeat("f", 64),
	})
	dbfx.Insert(t, "asset_object_receipt", testutil.Cols{
		"id":           uuid.NewString(),
		"workspace_id": s.ws,
		"asset_id":     uuidToString(modelRec.Asset.ID),
		"version_id":   uuidToString(modelRec.Version.ID),
		"file_id":      fileID,
		"store_id":     "default",
		"object_key":   "models/best.pt",
		"size_bytes":   1024,
		"sha256":       strings.Repeat("f", 64),
	})

	annTaskID := dbfx.Insert(t, "annotation_task", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    s.ws,
		"asset_id":        uuidToString(ds1.Asset.ID),
		"version_id":      uuidToString(ds1.Version.ID),
		"spec_id":         uuid.NewString(),
		"title":           "Target Preannotate Task",
		"status":          "in_progress",
		"annotator_id":    s.member,
		"reviewer_id":     s.owner,
		"spec_snapshot":   `{"geometry_types":["bbox"],"labels":[{"id":"defect","name":"defect"}]}`,
		"created_by":      s.member,
		"created_by_type": "member",
	})

	wsUUID := parseUUID(s.ws)
	actorUUID := parseUUID(s.member)
	issueUUID := parseUUID(issueID)
	req := s.request("POST", "/data-jobs", s.member, nil)

	// 1. merge (ds1 + ds2)
	mergeSrc, _ := json.Marshal(map[string]any{
		"sources": []map[string]string{
			{"asset_id": uuidToString(ds1.Asset.ID), "version_id": uuidToString(ds1.Version.ID)},
			{"asset_id": uuidToString(ds2.Asset.ID), "version_id": uuidToString(ds2.Version.ID)},
		},
	})
	if _, status, msg := testHandler.createDataJobRecord(req, wsUUID, actorUUID, "member", createDataJobInput{
		JobType:    service.DataJobTypeMerge,
		SourceRefs: mergeSrc,
		Params:     json.RawMessage(`{}`),
		IssueID:    issueID,
	}, pgtype.UUID{}, pgtype.UUID{}, issueUUID); status != http.StatusCreated {
		t.Fatalf("create merge job failed (%d): %s", status, msg)
	}

	// 2. augment (ds1)
	singleSrc1, _ := json.Marshal(map[string]string{
		"asset_id": uuidToString(ds1.Asset.ID), "version_id": uuidToString(ds1.Version.ID),
	})
	if _, status, msg := testHandler.createDataJobRecord(req, wsUUID, actorUUID, "member", createDataJobInput{
		JobType:    service.DataJobTypeAugment,
		SourceRefs: singleSrc1,
		Params:     json.RawMessage(`{}`),
		IssueID:    issueID,
	}, pgtype.UUID{}, pgtype.UUID{}, issueUUID); status != http.StatusCreated {
		t.Fatalf("create augment job failed (%d): %s", status, msg)
	}

	// 3. clean (ds2)
	singleSrc2, _ := json.Marshal(map[string]string{
		"asset_id": uuidToString(ds2.Asset.ID), "version_id": uuidToString(ds2.Version.ID),
	})
	if _, status, msg := testHandler.createDataJobRecord(req, wsUUID, actorUUID, "member", createDataJobInput{
		JobType:    service.DataJobTypeClean,
		SourceRefs: singleSrc2,
		Params:     json.RawMessage(`{}`),
		IssueID:    issueID,
	}, pgtype.UUID{}, pgtype.UUID{}, issueUUID); status != http.StatusCreated {
		t.Fatalf("create clean job failed (%d): %s", status, msg)
	}

	// 4. model_preannotate with params specifying ONLY model_asset_id (no model_version_id!):
	// Fix 1 ensures version_id is filled from preview_summary so input:data_processing is written for BOTH modelRec AND ds1!
	preAnnParams, _ := json.Marshal(map[string]any{
		"selection_mode": "explicit",
		"model_asset_id": uuidToString(modelRec.Asset.ID),
	})
	if _, status, msg := testHandler.createDataJobRecord(req, wsUUID, actorUUID, "member", createDataJobInput{
		JobType:                service.DataJobTypeModelPreannotate,
		SourceRefs:             json.RawMessage(`{}`),
		Params:                 preAnnParams,
		TargetAnnotationTaskID: annTaskID,
		IssueID:                issueID,
	}, pgtype.UUID{}, pgtype.UUID{}, issueUUID); status != http.StatusCreated {
		t.Fatalf("create model_preannotate job failed (%d): %s", status, msg)
	}

	// Verify idempotent input:data_processing rows exist for ds1, ds2, AND modelRec!
	for _, want := range []struct {
		name      string
		assetID   pgtype.UUID
		versionID pgtype.UUID
	}{
		{"ds1", ds1.Asset.ID, ds1.Version.ID},
		{"ds2", ds2.Asset.ID, ds2.Version.ID},
		{"modelRec", modelRec.Asset.ID, modelRec.Version.ID},
	} {
		n := dbfx.Count(t,
			"SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND kind='issue' AND reference_id=$4 AND description='input:data_processing' AND availability='available'",
			s.ws, uuidToString(want.assetID), uuidToString(want.versionID), issueID,
		)
		if n != 1 {
			t.Fatalf("expected 1 input:data_processing location for %s, got %d", want.name, n)
		}
	}
	_ = ctx
}

func TestAssetCollaborationIssueQuotaAndDuplicates(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	rec := s.create(t, "Quota & Duplicate Dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "qd"})
	s.publishAsset(t, rec)
	assetID := uuidToString(rec.Asset.ID)

	// 1. Create first collaboration issue.
	var first createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template": "train",
			"title":         "Train Duplicate Check Model",
			"description":   "Run baseline training",
			"status":        "backlog",
		},
		"assetId", assetID,
	)).Want(201).JSON(&first)

	// 2. Duplicate with allow_duplicate=false -> 409 active_duplicate_issue.
	dupResp := testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template":   "train",
			"title":           "Train Duplicate Check Model",
			"description":     "Run baseline training",
			"status":          "backlog",
			"allow_duplicate": false,
		},
		"assetId", assetID,
	)).Want(409)
	if dupResp.Map()["code"] != "active_duplicate_issue" {
		t.Fatalf("expected code=active_duplicate_issue, got %v", dupResp.Map())
	}

	// 3. Same payload with allow_duplicate=true -> 201 Created.
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template":   "train",
			"title":           "Train Duplicate Check Model",
			"description":     "Run baseline training",
			"status":          "backlog",
			"allow_duplicate": true,
		},
		"assetId", assetID,
	)).Want(201)

	// 4. Workspace issue quota enforced -> 402 Payment Required with code=issue_limit_reached.
	issueCount := int(dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", s.ws))
	stub := entitlementtest.New()
	stub.Set(uuid.MustParse(s.ws), entitlement.GateIssueCount, entitlement.Decision{
		Gate:           entitlement.Gate{Action: entitlement.ActionEnforce, Limit: &issueCount},
		PolicyRevision: 77,
	})
	priorEnt := testHandler.IssueService.Entitlements
	testHandler.IssueService.Entitlements = stub
	t.Cleanup(func() { testHandler.IssueService.Entitlements = priorEnt })

	limitResp := testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{
			"flow_template":   "eval",
			"title":           "Blocked By Workspace Quota",
			"status":          "todo",
			"allow_duplicate": true,
		},
		"assetId", assetID,
	)).Want(402)
	body := limitResp.Map()
	if body["code"] != "issue_limit_reached" || int(body["limit"].(float64)) != issueCount || int(body["policy_revision"].(float64)) != 77 {
		t.Fatalf("unexpected 402 issue_limit_reached body: %+v", body)
	}
}

func TestAssetWorkflowEventBusPayloads(t *testing.T) {
	s := newAssetWorkflowTestScope(t)
	ctx := context.Background()

	// Part A: EventTrainingJobUpdated status_changed (true vs false) & optional issue_id.
	bus := events.New()
	var mu sync.Mutex
	var trainEvents []map[string]any
	bus.Subscribe(protocol.EventTrainingJobUpdated, func(ev events.Event) {
		if ev.WorkspaceID != s.ws {
			return
		}
		raw, err := json.Marshal(ev.Payload)
		if err != nil {
			return
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			mu.Lock()
			trainEvents = append(trainEvents, m)
			mu.Unlock()
		}
	})
	trainSvc := &service.TrainingService{
		Queries:   testHandler.Queries,
		TxStarter: testPool,
		Bus:       bus,
	}

	ds := s.create(t, "Event DS", service.AssetVersionInput{Label: "v1", SourceSummary: "ev"})
	s.publishAsset(t, ds)
	issueID := s.insertWorkspaceIssue(t, "Training Event Issue", "in_progress", 80, testutil.Cols{})

	insertTrainJob := func(status string, withIssue bool) string {
		cols := testutil.Cols{
			"id":                      uuid.NewString(),
			"workspace_id":            s.ws,
			"operation_id":            "op-ev-" + uuid.NewString(),
			"status":                  status,
			"title":                   "Event Job",
			"recipe":                  `{}`,
			"recipe_digest":           strings.Repeat("a", 64),
			"dataset_asset_id":        uuidToString(ds.Asset.ID),
			"dataset_version_id":      uuidToString(ds.Version.ID),
			"dataset_manifest_digest": strings.Repeat("b", 64),
			"created_by":              s.owner,
			"created_by_type":         "member",
			"result":                  `{}`,
			"version":                 1,
		}
		if withIssue {
			cols["issue_id"] = issueID
		}
		return dbfx.Insert(t, "training_job", cols)
	}

	wsUUID := parseUUID(s.ws)
	actorUUID := parseUUID(s.owner)

	// 1. DismissJob with issue_id: proposed -> cancelled => status_changed=true + issue_id present.
	j1 := insertTrainJob("proposed", true)
	if _, err := trainSvc.DismissJob(ctx, wsUUID, parseUUID(j1), 1); err != nil {
		t.Fatalf("DismissJob(j1): %v", err)
	}
	// 2. DismissJob without issue_id: proposed -> cancelled => status_changed=true + issue_id absent.
	j2 := insertTrainJob("proposed", false)
	if _, err := trainSvc.DismissJob(ctx, wsUUID, parseUUID(j2), 1); err != nil {
		t.Fatalf("DismissJob(j2): %v", err)
	}
	// 3. ProposeCancel on running job: status unchanged (running -> running) => status_changed=false + issue_id present.
	j3 := insertTrainJob("running", true)
	if _, err := trainSvc.ProposeCancel(ctx, wsUUID, parseUUID(j3), actorUUID, "stop early", "op-cancel-prop-1"); err != nil {
		t.Fatalf("ProposeCancel(j3): %v", err)
	}
	// 4. CancelJob on running job: running -> cancelling => status_changed=true.
	j3Row, err := trainSvc.CancelJob(ctx, wsUUID, parseUUID(j3), actorUUID, true, 2, "human cancel")
	if err != nil {
		t.Fatalf("CancelJob(j3 first): %v", err)
	}
	// 5. Idempotent second CancelJob on cancelling job: cancelling -> cancelling => status_changed=false.
	if _, err := trainSvc.CancelJob(ctx, wsUUID, parseUUID(j3), actorUUID, true, j3Row.Version, "repeat cancel"); err != nil {
		t.Fatalf("CancelJob(j3 repeat): %v", err)
	}

	mu.Lock()
	gotTrain := append([]map[string]any(nil), trainEvents...)
	mu.Unlock()
	if len(gotTrain) != 5 {
		t.Fatalf("expected 5 EventTrainingJobUpdated events, got %d: %+v", len(gotTrain), gotTrain)
	}
	expectEvent := func(idx int, wantChanged bool, wantIssue string) {
		t.Helper()
		ev := gotTrain[idx]
		if ev["status_changed"] != wantChanged {
			t.Fatalf("event[%d] status_changed = %v, want %v (payload=%+v)", idx, ev["status_changed"], wantChanged, ev)
		}
		gotIssue, hasIssue := ev["issue_id"]
		if wantIssue == "" {
			if hasIssue {
				t.Fatalf("event[%d] must omit issue_id when unlinked, got %v", idx, gotIssue)
			}
		} else if !hasIssue || gotIssue != wantIssue {
			t.Fatalf("event[%d] issue_id = %v (present=%v), want %q", idx, gotIssue, hasIssue, wantIssue)
		}
	}
	expectEvent(0, true, issueID)
	expectEvent(1, true, "")
	expectEvent(2, false, issueID)
	expectEvent(3, true, issueID)
	expectEvent(4, false, issueID)

	// Part B: EventAssetChanged carries issue_id ONLY when issue-linked.
	var assetEvMu sync.Mutex
	var assetEvents []map[string]any
	testHandler.Bus.Subscribe(protocol.EventAssetChanged, func(ev events.Event) {
		if ev.WorkspaceID != s.ws {
			return
		}
		if m, ok := ev.Payload.(map[string]any); ok {
			assetEvMu.Lock()
			assetEvents = append(assetEvents, m)
			assetEvMu.Unlock()
		}
	})

	// Non-issue publish -> no issue_id.
	dsPlain := s.create(t, "Plain Publish DS", service.AssetVersionInput{Label: "v1", SourceSummary: "plain"})
	s.publishAsset(t, dsPlain)
	// Issue-linked collaboration issue -> includes issue_id.
	var collab createAssetCollaborationIssueResponse
	testutil.Call(t, testHandler.CreateAssetCollaborationIssue, s.request(
		"POST", "/collaboration-issues", s.owner,
		map[string]any{"flow_template": "custom", "title": "Asset Event Issue", "status": "backlog"},
		"assetId", uuidToString(dsPlain.Asset.ID),
	)).Want(201).JSON(&collab)

	assetEvMu.Lock()
	gotAsset := append([]map[string]any(nil), assetEvents...)
	assetEvMu.Unlock()
	foundPlainNoIssue := false
	foundCollabWithIssue := false
	for _, ev := range gotAsset {
		if ev["asset_id"] != uuidToString(dsPlain.Asset.ID) {
			continue
		}
		if _, has := ev["issue_id"]; !has {
			foundPlainNoIssue = true
		} else if ev["issue_id"] == collab.Issue.ID {
			foundCollabWithIssue = true
		}
	}
	if !foundPlainNoIssue {
		t.Fatalf("expected non-issue EventAssetChanged without issue_id, got %+v", gotAsset)
	}
	if !foundCollabWithIssue {
		t.Fatalf("expected collaboration EventAssetChanged with issue_id=%s, got %+v", collab.Issue.ID, gotAsset)
	}
}

