package handler

import (
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestWorkbenchSummary(t *testing.T) {
	handler := middleware.RequireURLMemberOrForbidden(testHandler.Queries, "id")(http.HandlerFunc(testHandler.WorkbenchSummary))
	request := func() *http.Request {
		return withURLParam(newRequest("GET", "/workbench/summary", nil), "id", testWorkspaceID)
	}
	t.Run("access", func(t *testing.T) {
		req := request()
		req.Header.Del("X-User-ID")
		testutil.Call(t, handler.ServeHTTP, req).Want(401)
		req.Header.Set("X-User-ID", uuid.NewString())
		testutil.Call(t, handler.ServeHTTP, req).Want(403)
		req = request()
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Workspace-ID", uuid.NewString())
		testutil.Call(t, handler.ServeHTTP, req).Want(403)
	})
	dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": testWorkspaceID, "key": "shipped", "category": "done", "name": "Shipped", "color": "#123456"})
	dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": testWorkspaceID, "key": "abandoned", "category": "closed", "name": "Abandoned", "color": "#123456"})
	for _, status := range []string{"todo", "done", "cancelled", "shipped", "abandoned"} {
		dbfx.Issue(t, status, testutil.Cols{"status": status, "assignee_type": "member", "assignee_id": testUserID})
	}
	dbfx.Issue(t, "agent", testutil.Cols{"assignee_type": "agent", "assignee_id": testUserID})
	for i := 0; i < 124; i++ {
		status := "in_progress"
		if i == 123 {
			status = "approved"
		}
		dbfx.Insert(t, "annotation_task", testutil.Cols{"workspace_id": testWorkspaceID, "id": uuid.NewString(), "asset_id": uuid.NewString(), "version_id": uuid.NewString(), "spec_id": uuid.NewString(), "title": "Demo", "spec_snapshot": "{}", "annotator_id": testUserID, "reviewer_id": testUserID, "created_by": testUserID, "status": status})
	}
	for _, status := range []string{"running", "queued", "cancelling", "proposed", "failed"} {
		digest := strings.Repeat("a", 64)
		dbfx.Insert(t, "training_job", testutil.Cols{"workspace_id": testWorkspaceID, "id": uuid.NewString(), "dataset_asset_id": uuid.NewString(), "dataset_version_id": uuid.NewString(), "recipe": "{}", "recipe_digest": digest, "dataset_manifest_digest": digest, "created_by": testUserID, "created_by_type": "member", "status": status})
	}
	for i := 0; i < 3; i++ {
		dbfx.Insert(t, "inbox_item", testutil.Cols{"workspace_id": testWorkspaceID, "recipient_id": testUserID, "recipient_type": "member", "title": "Demo", "type": "mention", "read": i == 1, "archived": i == 2})
	}
	var got map[string]int
	testutil.Call(t, handler.ServeHTTP, request()).Want(200).JSON(&got)
	want := map[string]int{"my_open_issues": 1, "open_issues": 2, "annotation_active_tasks": 123, "training_active_jobs": 3, "training_proposed_jobs": 1, "unread_inbox": 1}
	if !maps.Equal(want, got) {
		t.Fatalf("summary = %v, want %v", got, want)
	}
	t.Logf("summary: %v", got)
	t.Run("member and scoped task", func(t *testing.T) {
		user := dbfx.User(t, "Member", "workbench@example.test")
		dbfx.Member(t, testWorkspaceID, user, "member")
		req := request()
		req.Header.Set("X-User-ID", user)
		want := maps.Clone(want)
		want["my_open_issues"], want["unread_inbox"] = 0, 0
		for _, actor := range []string{"member", "task_token"} {
			req.Header.Set("X-Actor-Source", actor)
			req.Header.Set("X-Workspace-ID", testWorkspaceID)
			var result map[string]int
			testutil.Call(t, handler.ServeHTTP, req).Want(200).JSON(&result)
			if !maps.Equal(want, result) {
				t.Fatalf("%s summary = %v, want %v", actor, result, want)
			}
		}
	})
}
