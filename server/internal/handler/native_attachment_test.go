package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/modelcontrol"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestNativeCapturedQuickCreateInputUsesImmutableClonedDocuments(t *testing.T) {
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "native capture ingress", testutil.Cols{"provider": "native", "metadata": []byte(`{"capabilities":["source_context_quick_create_v1"]}`)})
	agentID := dbfx.Agent(t, "native capture ingress", runtimeID)
	issueID := dbfx.Issue(t, "Historical objective")
	anchorID := dbfx.Comment(t, issueID, "Historical facts")
	storage := &mockStorage{}
	storage.put("original.txt", []byte("immutable facts"))
	originalID := dbfx.Insert(t, "attachment", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": issueID, "comment_id": anchorID, "uploader_type": "member", "uploader_id": testUserID, "filename": "original.txt", "url": storage.ObjectURL("original.txt"), "content_type": "text/plain", "size_bytes": int64(15)})
	h := *testHandler
	h.Storage = storage
	var preview sourceContextPreviewResponse
	testutil.Call(t, h.PreviewCommentSubIssue, withURLParam(newRequest(http.MethodGet, "/api/comments/"+anchorID+"/sub-issue-preview", nil), "commentId", anchorID)).Want(http.StatusOK).JSON(&preview)
	var queued QuickCreateIssueResponse
	testutil.Call(t, h.CreateCommentSubIssue, withURLParam(newRequest(http.MethodPost, "/api/comments/"+anchorID+"/sub-issues", map[string]any{
		"mode": "agent", "capture_token": preview.CaptureToken,
		"quick_create": map[string]any{"agent_id": agentID, "prompt": "Create a new objective using the historical facts", "priority": "high", "due_date": "2026-12-01"},
	}), "commentId", anchorID)).Want(http.StatusAccepted).JSON(&queued)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), "DELETE FROM attachment WHERE source_context_id IN (SELECT id FROM issue_source_context WHERE origin_task_id=$1)", queued.TaskID)
		_, _ = testPool.Exec(context.Background(), "DELETE FROM issue_source_context WHERE origin_task_id=$1", queued.TaskID)
		_, _ = testPool.Exec(context.Background(), "DELETE FROM agent_task_queue WHERE id=$1", queued.TaskID)
	})
	task, err := h.Queries.GetAgentTask(ctx, parseUUID(queued.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	var quick service.QuickCreateContext
	if json.Unmarshal(task.Context, &quick) != nil || quick.SourceContextID == "" || quick.ParentIssueID != issueID || task.OriginatorUserID != parseUUID(testUserID) {
		t.Fatalf("capture ingress lost native input provenance: %s", task.Context)
	}
	row, err := h.Queries.GetIssueSourceContextByID(ctx, db.GetIssueSourceContextByIDParams{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(quick.SourceContextID)})
	var snapshot service.SourceContextSnapshot
	if err != nil || json.Unmarshal(row.Snapshot, &snapshot) != nil || len(snapshot.CommentThread) != 1 || len(snapshot.CommentThread[0].Attachments) != 1 {
		t.Fatalf("capture ingress lost cloned historical snapshot: %+v error=%v", row, err)
	}
	cloneID := snapshot.CommentThread[0].Attachments[0].ID
	if cloneID == originalID {
		t.Fatal("source capture reused the mutable original attachment")
	}
	storage.put("original.txt", []byte("changed source"))
	r := httptest.NewRequest(http.MethodPost, "/native/attachment", nil)
	if _, data, err := h.nativeAttachment(r, task, cloneID); err != nil || string(data) != "immutable facts" {
		t.Fatalf("native input could not read its immutable captured document: %q error=%v", data, err)
	}
	if _, _, err := h.nativeAttachment(r, task, originalID); err == nil {
		t.Fatal("native input read the mutable source document")
	}
}

func TestNativeQuickCreateAttachmentsFollowSelectedAndCapturedScope(t *testing.T) {
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "native capture", testutil.Cols{"provider": "native"})
	agentID := dbfx.Agent(t, "native capture", runtimeID)
	issueID := dbfx.Issue(t, "captured issue")
	anchorID := dbfx.Comment(t, issueID, "historical facts")
	storage := &mockStorage{files: map[string][]byte{"capture.txt": []byte("captured facts")}}
	attachment := func(cols testutil.Cols) string {
		cols["workspace_id"], cols["uploader_type"], cols["uploader_id"] = testWorkspaceID, "member", testUserID
		cols["filename"], cols["url"], cols["content_type"], cols["size_bytes"] = "capture.txt", "https://cdn.example.com/capture.txt", "text/plain", int64(14)
		return dbfx.Insert(t, "attachment", cols)
	}
	selectedID, unselectedID := attachment(testutil.Cols{}), attachment(testutil.Cols{})
	quick := service.QuickCreateContext{Type: service.QuickCreateContextType, WorkspaceID: testWorkspaceID, RequesterID: testUserID, AttachmentIDs: []string{selectedID}}
	raw, _ := json.Marshal(quick)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID, "context": raw})
	quick.SourceContextID = dbfx.Insert(t, "issue_source_context", testutil.Cols{
		"id":           uuid.NewString(),
		"workspace_id": testWorkspaceID, "origin_task_id": taskID, "source_issue_id": issueID, "anchor_comment_id": anchorID,
		"captured_by_user_id": testUserID, "snapshot_version": int16(1), "snapshot": []byte(`{}`), "capture_digest": "native-fixture", "state": "pending",
	})
	capturedID := attachment(testutil.Cols{"source_context_id": quick.SourceContextID})
	raw, _ = json.Marshal(quick)
	dbfx.Exec(t, "UPDATE agent_task_queue SET context=$2 WHERE id=$1", taskID, raw)
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Queries: testHandler.Queries, TaskService: testHandler.TaskService, Storage: storage}
	r := httptest.NewRequest("GET", "/fixture", nil)
	for _, id := range []string{selectedID, capturedID} {
		if _, data, err := h.nativeAttachment(r, task, id); err != nil || string(data) != "captured facts" {
			t.Fatalf("run could not read its selected/captured document: id=%s error=%v", id, err)
		}
	}
	if _, _, err := h.nativeAttachment(r, task, unselectedID); err == nil {
		t.Fatal("quick-create read an unselected workspace upload")
	}
	// Reading must follow the target issue after capture attachment, never the
	// mutable source issue or an unrelated run in the same workspace.
	targetID := dbfx.Issue(t, "capture target", testutil.Cols{"origin_type": "quick_create", "origin_id": taskID})
	dbfx.Exec(t, "UPDATE attachment SET issue_id=$2 WHERE id=$1", selectedID, targetID)
	dbfx.Exec(t, "UPDATE issue_source_context SET state='attached', issue_id=$2, attached_at=now() WHERE id=$1", quick.SourceContextID, targetID)
	for _, id := range []string{selectedID, capturedID} {
		if _, _, err := h.nativeAttachment(r, task, id); err != nil {
			t.Fatalf("creation made its own attachment unreadable: %v", err)
		}
	}
	task.IssueID = parseUUID(targetID)
	if _, _, err := h.nativeAttachment(r, task, capturedID); err != nil {
		t.Fatalf("target issue could not read captured document: %v", err)
	}
	task.IssueID = parseUUID(issueID)
	if _, _, err := h.nativeAttachment(r, task, capturedID); err == nil {
		t.Fatal("source issue read the target's immutable capture")
	}
	task.IssueID.Valid = false
	dbfx.Exec(t, "UPDATE attachment SET issue_id=$2 WHERE id=$1", selectedID, issueID)
	if _, _, err := h.nativeAttachment(r, task, selectedID); err == nil {
		t.Fatal("quick-create followed a selected upload moved into another issue")
	}
}

func TestNativeAttachmentsStayWithinRunScopeAndRespectCapabilities(t *testing.T) {
	const machine, token = "native-media-machine", "mdt_native_media_fixture"
	dispatched := time.Now().UTC().Truncate(time.Microsecond)
	runtimeID := dbfx.Runtime(t, "native media", testutil.Cols{"provider": "native", "daemon_id": machine})
	agentID := dbfx.Agent(t, "native media", runtimeID)
	issueID := dbfx.Issue(t, "native media")
	otherIssue := dbfx.Issue(t, "unrelated media")
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "running", "attempt": 1, "dispatched_at": dispatched})
	dbfx.Insert(t, "daemon_token", testutil.Cols{"workspace_id": testWorkspaceID, "daemon_id": machine, "token_hash": auth.HashToken(token), "expires_at": time.Now().Add(time.Hour)})
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	storage := &mockStorage{files: map[string][]byte{"readme": []byte("attachment facts"), "picture": picture.Bytes(), "pdf": []byte("%PDF-binary")}}
	att := func(issue, key, ct string) string {
		return dbfx.Insert(t, "attachment", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": issue, "uploader_type": "member", "uploader_id": testUserID, "filename": key, "url": "https://cdn.example.com/" + key, "content_type": ct, "size_bytes": int64(len(storage.files[key]))})
	}
	textID, imageID, pdfID, otherID := att(issueID, "readme", "text/plain"), att(issueID, "picture", "image/png"), att(issueID, "pdf", "application/pdf"), att(otherIssue, "readme", "text/plain")
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 32}
	h := &Handler{Queries: testHandler.Queries, TaskService: testHandler.TaskService, Storage: storage, LLM: llm.New(llm.Config{BaseURL: "http://unused.invalid", DefaultModel: "fixture", Capabilities: caps})}
	r := httptest.NewRequest("POST", "/native/inference", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r = r.WithContext(middleware.WithDaemonContext(context.Background(), testWorkspaceID, machine))
	input := llm.NativeRequest{Attempt: 1, DispatchedAt: dispatched.Format(time.RFC3339Nano), Input: llm.Request{MaxOutputTokens: 1024, Messages: []llm.ModelMessage{{Role: "user", Content: "analyze", Attachments: []llm.AttachmentRef{{ID: textID}}}}}}
	t.Run("authenticated_original_download_and_on_demand_image_read", func(t *testing.T) {
		for _, tc := range []struct {
			id       string
			download bool
			status   int
		}{
			{imageID, true, http.StatusOK}, {imageID, false, http.StatusOK}, {otherID, true, http.StatusNotFound},
		} {
			body := map[string]any{"claim": input, "id": tc.id, "download": tc.download}
			route := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/native/attachment", body), "taskId", taskID)
			route.Header.Set("Authorization", "Bearer "+token)
			route = route.WithContext(middleware.WithDaemonContext(route.Context(), testWorkspaceID, machine))
			response := testutil.Call(t, h.NativeReadAttachment, route).Want(tc.status)
			if tc.status != http.StatusOK {
				continue
			}
			if tc.download && !bytes.Equal(response.Body.Bytes(), picture.Bytes()) {
				t.Fatal("download changed original bytes")
			}
			if !tc.download && !strings.Contains(response.Body.String(), `"type":"image"`) {
				t.Fatal("image read did not select visual input")
			}
		}
	})
	result, err := h.hydrateNativeAttachments(r, taskID, input)
	if err != nil || !strings.Contains(result.Messages[0].Content, "attachment facts") {
		t.Fatalf("text: %v", err)
	}
	if input.Input.Messages[0].Content != "analyze" {
		t.Fatal("attachment hydration mutated durable history")
	}
	for _, id := range []string{otherID, pdfID, imageID} {
		input.Input.Messages[0].Attachments = []llm.AttachmentRef{{ID: id}}
		if _, err := h.hydrateNativeAttachments(r, taskID, input); err == nil {
			t.Fatalf("unsupported/out of scope attachment accepted: %s", id)
		}
	}
	caps.ImageInput = true
	h.LLM = llm.New(llm.Config{BaseURL: "http://unused.invalid", DefaultModel: "fixture", Capabilities: caps})
	input.Input.Messages[0].Attachments = []llm.AttachmentRef{{ID: imageID}}
	result, err = h.hydrateNativeAttachments(r, taskID, input)
	if err != nil || len(result.Messages[0].Images) != 1 || !bytes.Equal(result.Messages[0].Images[0].Data, picture.Bytes()) {
		t.Fatalf("image: %v", err)
	}
	large := image.NewRGBA(image.Rect(0, 0, 1800, 1800))
	if _, err := rand.New(rand.NewSource(1)).Read(large.Pix); err != nil {
		t.Fatal(err)
	}
	var largePicture bytes.Buffer
	if err := jpeg.Encode(&largePicture, large, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if largePicture.Len() <= 1<<20 || largePicture.Len() > 4<<20 {
		t.Fatalf("fixture image size=%d, want between 1 MiB and 4 MiB", largePicture.Len())
	}
	storage.files["large-picture"] = largePicture.Bytes()
	largeImageID := att(issueID, "large-picture", "image/jpeg")
	input.Input.Messages = []llm.ModelMessage{{Role: "user", Content: "Analyze image batch 1 of 1 (1 images).", Attachments: []llm.AttachmentRef{{ID: largeImageID}}}}
	result, err = h.hydrateNativeAttachments(r, taskID, input)
	if err != nil || len(result.Messages[0].Images) != 1 || !bytes.Equal(result.Messages[0].Images[0].Data, largePicture.Bytes()) {
		t.Fatalf("multi-megabyte image was not hydrated: size=%d error=%v", largePicture.Len(), err)
	}
	t.Run("5120_pixel_upload_is_normalized_without_changing_original", func(t *testing.T) {
		var original bytes.Buffer
		if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 5120, 5120)), nil); err != nil {
			t.Fatal(err)
		}
		storage.files["high-resolution"] = original.Bytes()
		id := att(issueID, "high-resolution", "image/jpeg")
		request := input
		request.Input.Messages = []llm.ModelMessage{{Role: "user", Content: "Analyze image batch 1 of 1 (1 images).", Attachments: []llm.AttachmentRef{{ID: id}}}}
		hydrated, err := h.hydrateNativeAttachments(r, taskID, request)
		if err != nil {
			t.Fatalf("5120x5120 upload rejected before model invocation: %v", err)
		}
		if len(hydrated.Messages[0].Images) != 1 {
			t.Fatal("normalized image missing from model input")
		}
		variant := hydrated.Messages[0].Images[0]
		config, _, err := image.DecodeConfig(bytes.NewReader(variant.Data))
		if err != nil || config.Width > 2048 || config.Height > 2048 || len(variant.Data) > 4<<20 {
			t.Fatalf("unbounded model variant: dimensions=%dx%d bytes=%d error=%v", config.Width, config.Height, len(variant.Data), err)
		}
		if !bytes.Equal(storage.files["high-resolution"], original.Bytes()) || len(request.Input.Messages[0].Images) != 0 {
			t.Fatal("normalization modified the stored upload or durable history")
		}
		for _, count := range []int{1, 4} {
			t.Run(fmt.Sprintf("provider_receives_%d_images", count), func(t *testing.T) {
				request.Input.Messages[0].Attachments = make([]llm.AttachmentRef, count)
				for i := range request.Input.Messages[0].Attachments {
					request.Input.Messages[0].Attachments[i].ID = id
				}
				received := 0
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Messages []struct {
							Content []struct {
								Type     string `json:"type"`
								ImageURL struct {
									URL string `json:"url"`
								} `json:"image_url"`
							} `json:"content"`
						} `json:"messages"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					for _, message := range body.Messages {
						for _, part := range message.Content {
							if part.Type != "image_url" {
								continue
							}
							encoded := strings.TrimPrefix(part.ImageURL.URL, "data:image/jpeg;base64,")
							data, err := base64.StdEncoding.DecodeString(encoded)
							if err != nil {
								t.Error(err)
								continue
							}
							config, _, err := image.DecodeConfig(bytes.NewReader(data))
							if err != nil || config.Width != 2048 || config.Height != 2048 {
								t.Errorf("provider received invalid variant: %dx%d %v", config.Width, config.Height, err)
							}
							received++
						}
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"reviewed\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":12000,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
				}))
				defer provider.Close()
				originalClient := h.LLM
				defer func() { h.LLM = originalClient }()
				visionCaps := caps
				visionCaps.ContextTokens = 1_024_000
				h.LLM = llm.New(llm.Config{BaseURL: provider.URL, DefaultModel: "fixture", Capabilities: visionCaps, Admission: modelcontrol.New(testPool, modelcontrol.DefaultLimits(), nil)})
				dbfx.Cleanup(t, "DELETE FROM model_call WHERE task_id=$1", taskID)
				request.LeaseToken = uuid.NewString()
				history, err := json.Marshal(map[string]any{"messages": request.Input.Messages})
				if err != nil {
					t.Fatal(err)
				}
				request.SessionID = dbfx.Insert(t, "native_session", testutil.Cols{
					"workspace_id": testWorkspaceID, "agent_id": agentID, "scope_type": "issue", "scope_id": issueID,
					"daemon_id": machine, "work_dir": t.TempDir(), "active_task_id": taskID, "active_dispatch": dispatched,
					"lease_token": request.LeaseToken, "lease_until": time.Now().Add(time.Minute), "checkpoint": history,
				})
				route := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/native/inference", request), "taskId", taskID)
				route.Header.Set("Authorization", "Bearer "+token)
				route = route.WithContext(middleware.WithDaemonContext(route.Context(), testWorkspaceID, machine))
				response := testutil.Call(t, h.NativeInference, route).Want(http.StatusOK)
				if received != count || !strings.Contains(response.Body.String(), `"response"`) {
					t.Fatalf("image inference did not complete: received=%d expected=%d response=%s", received, count, response.Body.String())
				}
				var reserved, charged int64
				if err := testPool.QueryRow(context.Background(), "SELECT reserved_tokens,charged_tokens FROM model_call WHERE task_id=$1 AND session_id=$2", taskID, request.SessionID).Scan(&reserved, &charged); err != nil || reserved >= 1_000_000 || charged != 12020 {
					t.Fatalf("vision admission or actual usage reconciliation failed: reserved=%d charged=%d error=%v", reserved, charged, err)
				}
			})
		}
	})
	input.Input.Messages = []llm.ModelMessage{
		{Role: "user", Content: "Analyze image batch 1 of 2 (1 images).", Attachments: []llm.AttachmentRef{{ID: imageID}}},
		{Role: "assistant", Content: "First image reviewed."},
		{Role: "user", Content: "Analyze image batch 2 of 2 (1 images).", Attachments: []llm.AttachmentRef{{ID: imageID}}},
	}
	result, err = h.hydrateNativeAttachments(r, taskID, input)
	if err != nil || len(result.Messages[0].Images) != 0 || len(result.Messages[2].Images) != 1 {
		t.Fatalf("batch hydration repeated prior images: first=%d current=%d error=%v", len(result.Messages[0].Images), len(result.Messages[2].Images), err)
	}
	_, err = h.Queries.GetAttachment(context.Background(), db.GetAttachmentParams{ID: parseUUID(otherID), WorkspaceID: parseUUID(testWorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNativeDocumentAttachmentRequiresMatchingFormat(t *testing.T) {
	for _, test := range []struct {
		filename, contentType string
		want                  bool
	}{
		{"report.pdf", "application/pdf", true},
		{"report.DOCX", "application/vnd.openxmlformats-officedocument.wordprocessingml.document; charset=binary", true},
		{"report.docx", "application/pdf", false},
		{"report.pdf", "application/octet-stream", false},
		{"report.odt", "application/vnd.oasis.opendocument.text", false},
	} {
		t.Run(test.filename+"/"+test.contentType, func(t *testing.T) {
			if got := nativeDocumentAttachment(test.contentType, test.filename); got != test.want {
				t.Fatalf("nativeDocumentAttachment(%q, %q)=%v want %v", test.contentType, test.filename, got, test.want)
			}
		})
	}
}

func TestNativeAttachmentReadLimitsMatchVisualRequestBudget(t *testing.T) {
	for _, test := range []struct {
		contentType string
		want        int64
	}{
		{"image/jpeg", 4 << 20},
		{"IMAGE/PNG", 4 << 20},
		{"text/plain", 1 << 20},
	} {
		if got := nativeAttachmentByteLimit(test.contentType); got != test.want {
			t.Errorf("limit(%q)=%d want %d", test.contentType, got, test.want)
		}
	}
	large := bytes.Repeat([]byte("x"), 2_900_000)
	if data, err := readNativeAttachmentData(bytes.NewReader(large), nativeAttachmentByteLimit("image/jpeg")); err != nil || len(data) != len(large) {
		t.Fatalf("2.9 MiB image rejected: bytes=%d error=%v", len(data), err)
	}
	if _, err := readNativeAttachmentData(bytes.NewReader(large), nativeAttachmentByteLimit("text/plain")); err == nil {
		t.Fatal("2.9 MiB text attachment exceeded its 1 MiB limit without an error")
	}
}
