package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

func TestOntologyChatUsesUploadedSnapshotsAcrossTurns(t *testing.T) {
	ctx := context.Background()
	scope := newOntologyExtractionTestScope(t)
	otherWorkspace := newOntologyExtractionTestScope(t)
	runtimeID := dbfx.Runtime(t, "Ontology runtime", testutil.Cols{"workspace_id": scope.ws, "owner_id": scope.owner})
	agentID := dbfx.Agent(t, "Ontology agent", runtimeID, testutil.Cols{"workspace_id": scope.ws, "owner_id": scope.owner})

	const procedure = "工单须由值班主管批准。"
	store := &mockStorage{}
	objectURL, err := store.Upload(ctx, "procedure.md", []byte(procedure), "text/markdown", "procedure.md")
	if err != nil {
		t.Fatal(err)
	}
	attachment := func(ws, user string) string {
		return dbfx.Insert(t, "attachment", testutil.Cols{
			"workspace_id": ws, "uploader_id": user, "uploader_type": "member",
			"filename": "procedure.md", "content_type": "text/markdown", "url": objectURL, "size_bytes": len(procedure),
		})
	}
	documentID := attachment(scope.ws, scope.owner)
	foreignDocumentID := attachment(otherWorkspace.ws, otherWorkspace.owner)

	previousStorage, previousExtractions := testHandler.Storage, testHandler.OntologyExtractions
	testHandler.Storage = store
	testHandler.OntologyExtractions = &service.OntologyExtractionService{
		Queries: testHandler.Queries, TxStarter: testPool,
		Engine: ontologyExtractionEngineFunc(func(_ context.Context, request nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
			if len(request.Sources) != 1 || request.Sources[0].Content != procedure {
				t.Fatalf("unexpected sources sent to engine: %+v", request.Sources)
			}
			report := nuwa.ExtractionReport{EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1"}
			switch request.Action {
			case "submit":
				report.State = "waiting_for_answer"
				report.Cards = []nuwa.ExtractionCard{{
					ID: "clarify-approver", Kind: "semantic", Revision: 1, InputDigest: request.InputDigest,
					Prompt: "Who approves the order?", Expect: json.RawMessage(`{"type":"object"}`),
				}}
			case "answer":
				var decision service.OntologyDecision
				if err := json.Unmarshal(request.Answer, &decision); err != nil {
					t.Fatal(err)
				}
				report.AnsweredCardID = decision.CardID
				report.State = "waiting_for_answer"
				switch decision.CardID {
				case "clarify-approver":
					if decision.ActorKind != "task" {
						t.Fatalf("semantic decision actor = %q", decision.ActorKind)
					}
					report.Cards = []nuwa.ExtractionCard{{
						ID: "review-approver", Kind: "human_review", Revision: 1, InputDigest: request.InputDigest,
						Prompt: "Review the approver definition.", Expect: json.RawMessage(`{"type":"object","properties":{"approve":{"const":true}},"required":["approve"]}`),
					}}
				case "review-approver":
					if decision.ActorKind != "member" || decision.ActorID != scope.owner {
						t.Fatalf("review actor = %q %q", decision.ActorKind, decision.ActorID)
					}
					report.State = "candidate_ready"
				default:
					t.Fatalf("unexpected answer %q", decision.CardID)
				}
			default:
				t.Fatalf("unexpected extraction operation %q", request.Action)
			}
			return report, nil
		}),
	}
	t.Cleanup(func() {
		testHandler.Storage, testHandler.OntologyExtractions = previousStorage, previousExtractions
	})

	chatRequest := func(method string, body any, sessionID string) *http.Request {
		req := scope.request(method, "/", scope.owner, body, "sessionId", sessionID)
		return req.WithContext(middleware.SetMemberContext(req.Context(), scope.ws, db.Member{Role: "owner"}))
	}
	var session ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, chatRequest("POST", map[string]any{
		"agent_id": agentID, "title": "Ontology clarification", "ontology_mode": true,
	}, "")).Want(201).JSON(&session)
	if !session.OntologyMode || session.OntologyExtractionID != nil {
		t.Fatalf("new ontology chat has wrong state: %+v", session)
	}
	dbfx.Cleanup(t, "DELETE FROM chat_session WHERE id=$1", session.ID)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE chat_session_id=$1", session.ID)

	testutil.Call(t, testHandler.SendChatMessage, chatRequest("POST", SendChatMessageRequest{
		Content: "请提取业务本体", AttachmentIDs: []string{documentID, foreignDocumentID},
	}, session.ID)).Want(400)
	testutil.Call(t, testHandler.GetChatSession, chatRequest("GET", nil, session.ID)).Want(200).JSON(&session)
	if session.OntologyExtractionID != nil {
		t.Fatal("invalid upload registered an extraction")
	}
	var first, second SendChatMessageResponse
	testutil.Call(t, testHandler.SendChatMessage, chatRequest("POST", SendChatMessageRequest{
		Content: "请提取业务本体", AttachmentIDs: []string{documentID},
	}, session.ID)).Want(201).JSON(&first)
	testutil.Call(t, testHandler.GetChatSession, chatRequest("GET", nil, session.ID)).Want(200).JSON(&session)
	if session.OntologyExtractionID == nil || len(first.AttachmentIDs) != 1 || first.AttachmentIDs[0] != documentID {
		t.Fatalf("first send did not bind its document and extraction: %+v %+v", session, first)
	}
	extractionID := *session.OntologyExtractionID

	tick := func() {
		t.Helper()
		if n, err := testHandler.TickOntologyExtractions(ctx); n != 1 || err != nil {
			t.Fatalf("reconcile extraction: processed %d, error %v", n, err)
		}
	}
	tick()
	testutil.Call(t, testHandler.SendChatMessage, chatRequest("POST", SendChatMessageRequest{
		Content: "这里的值班主管是当班负责人。",
	}, session.ID)).Want(201).JSON(&second)
	if first.TaskID == second.TaskID {
		t.Fatal("follow-up did not receive a separate task")
	}

	taskRequest := func(method, path, taskID string, body any, params ...string) *http.Request {
		req := scope.request(method, path, scope.owner, body, append([]string{"extractionId", extractionID}, params...)...)
		return testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	}
	unrelatedTask := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})
	testutil.Call(t, testHandler.GetOntologyExtraction, taskRequest("GET", "/", unrelatedTask, nil)).Want(404)
	testutil.Call(t, testHandler.GetOntologyExtraction, otherWorkspace.request("GET", "/", otherWorkspace.owner, nil, "extractionId", extractionID)).Want(404)

	var extraction service.OntologyExtraction
	testutil.Call(t, testHandler.GetOntologyExtraction, taskRequest("GET", "/", second.TaskID, nil)).Want(200).JSON(&extraction)
	source := extraction.Sources[0]
	textSnapshot := testutil.Call(t, testHandler.ReadOntologyChatSource, taskRequest("GET", "/?material_id="+source.MaterialID, second.TaskID, nil)).Want(200).Map()
	if textSnapshot["content"] != procedure {
		t.Fatalf("source read returned %v", textSnapshot)
	}
	cardAnswer := func(cardID string, answer map[string]any) map[string]any {
		return map[string]any{
			"card_id": cardID, "revision": 1, "input_digest": extraction.InputDigest,
			"answer": answer, "reason": "值班主管是当班负责人。",
			"evidence": []string{source.MaterialID + "@1#" + source.SHA256},
		}
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, taskRequest("POST", "/", second.TaskID,
		cardAnswer("clarify-approver", map[string]any{"approver": "当班负责人"}), "action", "answer")).Want(202)
	tick()
	approval := cardAnswer("review-approver", map[string]any{"approve": true})
	testutil.Call(t, testHandler.OntologyExtractionCommand, taskRequest("POST", "/", second.TaskID, approval, "action", "answer")).Want(403)
	testutil.Call(t, testHandler.OntologyExtractionCommand, taskRequest("POST", "/", second.TaskID, approval, "action", "propose")).Want(202)
	testutil.Call(t, testHandler.GetOntologyExtraction, scope.request("GET", "/", scope.owner, nil, "extractionId", extractionID)).Want(200).JSON(&extraction)
	if extraction.ReviewProposal == nil || extraction.State != "waiting_for_answer" {
		t.Fatalf("proposal changed approval state: %+v", extraction)
	}
	confirmation := map[string]string{"proposal_id": extraction.ReviewProposal.ID}
	testutil.Call(t, testHandler.OntologyExtractionCommand, taskRequest("POST", "/", second.TaskID, confirmation, "action", "confirm-review")).Want(403)
	testutil.Call(t, testHandler.OntologyExtractionCommand, scope.request("POST", "/", scope.owner, confirmation,
		"extractionId", extractionID, "action", "confirm-review")).Want(202)
	tick()
	testutil.Call(t, testHandler.GetOntologyExtraction, scope.request("GET", "/", scope.owner, nil, "extractionId", extractionID)).Want(200).JSON(&extraction)
	if extraction.State != "candidate_ready" || len(extraction.Decisions) != 2 {
		t.Fatalf("review did not advance the same extraction: %+v", extraction)
	}
}
