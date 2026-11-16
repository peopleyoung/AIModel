package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestNativeBusinessToolsUseOnlyTaskIdentityAndFixedOperations(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer mat_run" || r.Header.Get("X-Workspace-ID") != "workspace" {
			t.Error("business tool used another identity")
		}
		if r.URL.Path != "/api/issues/MUL-123" || r.Method != http.MethodPut {
			t.Errorf("unexpected business operation: %s %s", r.Method, r.URL)
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["status"] != "in_review" || body["expected_revision"] != float64(4) {
			t.Errorf("business write changed fields: %+v", body)
		}
		_, _ = w.Write([]byte(`{"status":"in_review"}`))
	}))
	defer srv.Close()
	client := NewClient(srv.URL)
	client.SetToken("owner-token-must-never-be-used")
	host := &nativeToolHost{control: client, task: Task{AuthToken: "mat_run", WorkspaceID: "workspace"}}
	call := llm.ToolCall{Name: "multica_update_issue_status", Arguments: json.RawMessage(`{"issue_id":"MUL-123","status":"in_review","expected_revision":4}`)}
	if _, err := host.Execute(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{
		`{"issue_id":"../secrets","status":"done","expected_revision":4}`,
		`{"issue_id":"MUL-123","status":"done"}`,
		`{"issue_id":"MUL-123","status":"done","expected_revision":null}`,
		`{"issue_id":"MUL-123","status":"done","expected_revision":4,"workspace_id":"other"}`,
		`{"issue_id":"MUL-123","status":42,"expected_revision":4}`,
	} {
		call.Arguments = json.RawMessage(args)
		if _, err := host.Execute(context.Background(), call); err == nil {
			t.Fatalf("invalid input accepted: %s", args)
		}
	}
	if requests != 1 {
		t.Fatalf("invalid operations reached API: %d", requests)
	}
}

func TestNativeBusinessWriteFailureNeverRetriesAndPreservesUnknownOutcome(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("private server details must not reach model"))
			}))
			defer srv.Close()
			host := &nativeToolHost{control: NewClient(srv.URL), task: Task{AuthToken: "mat_run", WorkspaceID: "workspace"}}
			_, err := host.Execute(context.Background(), llm.ToolCall{Name: "multica_create_comment", Arguments: json.RawMessage(`{"issue_id":"MUL-1","content":"reply"}`)})
			if err == nil || requests != 1 || strings.Contains(err.Error(), "private server") || errors.Is(err, tools.ErrOutcomeUnknown) != (status >= 500) {
				t.Fatalf("unsafe write failure: requests=%d error=%v", requests, err)
			}
		})
	}
}

func TestNativeCommentDefaultsToCurrentTriggerWithoutReusingOldThread(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			ParentID string `json:"parent_id"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.ParentID != "current-trigger" {
			t.Error("comment targeted the wrong thread")
		}
		_, _ = w.Write([]byte(`{"id":"created"}`))
	}))
	defer srv.Close()
	host := &nativeToolHost{control: NewClient(srv.URL), task: Task{AuthToken: "mat_run", WorkspaceID: "workspace", IssueID: "issue", IssueIdentifier: "MUL-1", TriggerCommentID: "current-trigger"}}
	for _, args := range []string{`{"issue_id":"issue","content":"reply"}`, `{"issue_id":"MUL-1","content":"reply"}`} {
		if _, err := host.Execute(context.Background(), llm.ToolCall{Name: "multica_create_comment", Arguments: json.RawMessage(args)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := host.Execute(context.Background(), llm.ToolCall{Name: "multica_create_comment", Arguments: json.RawMessage(`{"issue_id":"issue","content":"reply","parent_id":"previous-trigger"}`)}); err == nil || !strings.Contains(err.Error(), "current-trigger") {
		t.Fatal("stale parent did not receive actionable correction")
	}
	if calls != 2 {
		t.Fatal("stale parent reached API")
	}
}

func TestNativeIssueAttachmentsArePageableWithoutLosingRevisionOrIDs(t *testing.T) {
	attachments := make([]map[string]any, 85)
	for i := range attachments {
		attachments[i] = map[string]any{"id": fmt.Sprintf("attachment-%d", i), "filename": fmt.Sprintf("%d.jpg", i), "content_type": "image/jpeg", "size_bytes": 123, "storage_key": "private"}
	}
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/issues/YANG-13" || r.Header.Get("Authorization") != "Bearer mat_run" {
			t.Error("attachment paging changed authorization")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue", "revision": 7, "description": "current objective", "attachments": attachments})
	}))
	defer srv.Close()
	host := &nativeToolHost{control: NewClient(srv.URL), task: Task{AuthToken: "mat_run", WorkspaceID: "workspace"}}
	seen := map[string]bool{}
	offset := 0
	for {
		raw, err := host.Execute(context.Background(), llm.ToolCall{Name: "multica_get_issue", Arguments: json.RawMessage(fmt.Sprintf(`{"issue_id":"YANG-13","attachment_offset":%d}`, offset))})
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Revision    int    `json:"revision"`
			Description string `json:"description"`
			Count       int    `json:"attachment_count"`
			Attachments []struct {
				ID string `json:"id"`
			} `json:"attachments"`
			Next *int `json:"next_attachment_offset"`
		}
		if json.Unmarshal([]byte(raw), &page) != nil || page.Revision != 7 || page.Description != "current objective" || page.Count != 85 || len(page.Attachments) > 20 || strings.Contains(raw, "private") {
			t.Fatalf("invalid bounded page: %s", raw)
		}
		for _, attachment := range page.Attachments {
			if seen[attachment.ID] {
				t.Fatal("duplicate attachment")
			}
			seen[attachment.ID] = true
		}
		if page.Next == nil {
			break
		}
		offset = *page.Next
	}
	if len(seen) != 85 || requests != 5 {
		t.Fatalf("unreachable attachments: %d via %d pages", len(seen), requests)
	}
	for _, args := range []string{`{"issue_id":"YANG-13","attachment_offset":-1}`, `{"issue_id":"YANG-13","attachment_limit":0}`, `{"issue_id":"YANG-13","attachment_limit":31}`} {
		if _, err := host.Execute(context.Background(), llm.ToolCall{Name: "multica_get_issue", Arguments: json.RawMessage(args)}); err == nil {
			t.Fatalf("invalid page accepted: %s", args)
		}
	}
	if requests != 5 {
		t.Fatal("invalid paging reached API")
	}
}
