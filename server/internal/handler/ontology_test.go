package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestOntologyPinsModelAndChatAttachment(t *testing.T) {
	h := modelTestHandler(t)
	h.Bus = testHandler.Bus
	state := t.TempDir()
	t.Setenv("MULTICA_NUWA_STATE", state)
	source := t.TempDir()
	t.Setenv("MULTICA_NUWA_SOURCE", source)
	t.Setenv("MULTICA_NUWA_PYTHON", "/unused-python")
	if err := os.WriteFile(filepath.Join(source, "package.json"), []byte(`{"name":"@hdzk/dsh-nuwa","version":"0.9.8.4"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var modelIDs []string
	for _, name := range []string{"original", "replacement"} {
		body := map[string]any{
			"name": name, "base_url": "http://localhost:8444/v1", "model": name,
			"api_key": "fixture-credential", "purpose": "embedding", "enabled": true,
			"is_default": name == "original",
		}
		modelIDs = append(modelIDs, saveModelForTest(t, h, body, "", 201).ID)
	}

	runtime := dbfx.Runtime(t, "Nuwa attachment runtime")
	agent := dbfx.Agent(t, "Nuwa attachment agent", runtime)
	session := createHandlerTestChatSession(t, agent)
	otherSession := createHandlerTestChatSession(t, agent)
	enableOntologyExtraction(t, h, agent)
	dbfx.Cleanup(t, "DELETE FROM nuwa_extraction WHERE chat_session_id=$1", session)
	content := []byte("业务流程\n场景六\n审核通过后回写。\n其他场景\n")
	h.Storage = &mockStorage{}
	attachment, _ := sendOntologyAttachment(t, h, session, "workflow.md", content)
	otherAttachment, _ := sendOntologyAttachment(t, h, otherSession, "workflow.md", content)
	invoke := func(command ontologyCommand) *testutil.Response {
		t.Helper()
		request := withURLParam(newRequest(http.MethodPost, "/ontology", command), "sessionId", session)
		return testutil.Call(t, h.UpdateChatOntology, withChatTestWorkspaceCtx(t, request))
	}
	cmd := ontologyCommand{Action: "start", Domain: "标注", Materials: []ontologyMaterialSelection{{AttachmentID: otherAttachment}}}
	invoke(cmd).Want(400)
	cmd.Materials[0] = ontologyMaterialSelection{AttachmentID: attachment, StartLine: 2, EndLine: 3}
	var first struct{ Extraction ontologySummary }
	invoke(cmd).Want(201).JSON(&first)
	verify := func(extraction ontologySummary, modelID string) []byte {
		t.Helper()
		var materials []ontologyMaterial
		if err := json.Unmarshal(extraction.Materials, &materials); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(content)
		if len(materials) != 1 || materials[0].Digest != hex.EncodeToString(digest[:]) || materials[0].AttachmentID != attachment {
			t.Fatalf("wrong attachment provenance: %+v", materials)
		}
		dir := filepath.Join(state, testWorkspaceID, extraction.ID)
		file, err := os.ReadFile(filepath.Join(dir, "input", materials[0].InputName))
		if err != nil || string(file) != "场景六\n审核通过后回写。" {
			t.Fatalf("wrong material range: %q %v", file, err)
		}
		var sealed []byte
		dbfx.QueryRow(t, "SELECT embedding_config FROM nuwa_extraction WHERE id=$1", extraction.ID).Scan(&sealed)
		raw, err := h.ModelSecretBox.Open(sealed)
		var model taskModelSnapshot
		if err != nil || json.Unmarshal(raw, &model) != nil || uuidToString(model.Model.ID) != modelID {
			t.Fatal("wrong pinned embedding model")
		}
		if bytes.Contains(sealed, []byte("fixture-credential")) {
			t.Fatal("embedding credential leaked")
		}
		located := locateOntologyEvidence(dir, extraction.Materials, []byte(`{"text":"审核通过后回写。","input_name":"01.md"}`))
		if !strings.Contains(string(located), `"start_line":3`) || !strings.Contains(string(located), attachment) {
			t.Fatalf("wrong evidence position: %s", located)
		}
		return sealed
	}
	original := verify(first.Extraction, modelIDs[0])
	ctx := context.Background()
	if err := h.Queries.ClearDefaultWorkspaceModel(ctx, db.ClearDefaultWorkspaceModelParams{
		WorkspaceID: parseUUID(testWorkspaceID), Purpose: "embedding",
	}); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE workspace_model SET is_default=true WHERE id=$1", modelIDs[1])
	var second struct{ Extraction ontologySummary }
	invoke(ontologyCommand{Action: "restart_embedding", Revision: first.Extraction.Revision}).Want(201).JSON(&second)
	if second.Extraction.ID == first.Extraction.ID {
		t.Fatal("switching embedding overwrote the original extraction")
	}
	verify(second.Extraction, modelIDs[1])
	if !bytes.Equal(verify(first.Extraction, modelIDs[0]), original) {
		t.Fatal("switching embedding rewrote the original model snapshot")
	}

	request := withURLParam(newRequest(http.MethodDelete, "/chat", nil), "sessionId", session)
	testutil.Call(t, testHandler.DeleteChatSession, withChatTestWorkspaceCtx(t, request)).Want(http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(state, testWorkspaceID, second.Extraction.ID)); !os.IsNotExist(err) {
		t.Fatalf("deleted chat retained unpublished extraction files: %v", err)
	}
}

func enableOntologyExtraction(t *testing.T, h *Handler, agent string) {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM nuwa_agent_config WHERE agent_id=$1", agent)
	testutil.Call(t, h.SaveAgentOntology, withURLParam(newRequest("PUT", "/ontology",
		ontologyAgentConfig{ExtractionEnabled: true}), "id", agent)).Want(200)
}

func sendOntologyAttachment(t *testing.T, h *Handler, session, name string, content []byte) (string, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("chat_session_id", session); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	request.Header.Set("X-User-ID", testUserID)
	request.Header.Set("X-Workspace-ID", testWorkspaceID)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	var attachment AttachmentResponse
	testutil.Call(t, h.UploadFile, request).Want(200).JSON(&attachment)
	dbfx.Cleanup(t, "DELETE FROM attachment WHERE id=$1", attachment.ID)

	request = withURLParam(newRequest(http.MethodPost, "/messages", SendChatMessageRequest{
		Content: "提取场景六，整理部分标注业务", AttachmentIDs: []string{attachment.ID},
	}), "sessionId", session)
	var turn SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withChatTestWorkspaceCtx(t, request)).Want(201).JSON(&turn)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE id=$1", turn.TaskID)
	if len(turn.AttachmentIDs) != 1 || turn.AttachmentIDs[0] != attachment.ID {
		t.Fatalf("chat did not attach the document: %v", turn.AttachmentIDs)
	}
	return attachment.ID, turn.TaskID
}

func ontologyRunRequests(t *testing.T, machine string) (harness.Claim, func(string, any) *http.Request) {
	t.Helper()
	token := "mdt_" + uuid.NewString()
	dbfx.Insert(t, "daemon_token", testutil.Cols{
		"workspace_id": testWorkspaceID, "daemon_id": machine,
		"token_hash": auth.HashToken(token), "expires_at": time.Now().Add(time.Hour),
	})
	stamp := time.Now().UTC().Truncate(time.Microsecond)
	claim := harness.Claim{Attempt: 1, DispatchedAt: stamp.Format(time.RFC3339Nano)}
	return claim, func(run string, body any) *http.Request {
		r := withURLParam(testutil.JSONRequest("POST", "/harness/ontology", body), "taskId", run)
		r.Header.Set("Authorization", "Bearer "+token)
		return r.WithContext(middleware.WithDaemonContext(r.Context(), testWorkspaceID, machine))
	}
}

func TestOntologyRemoteTool(t *testing.T) {
	var session, calls atomic.Int32
	var drift, toolError atomic.Bool
	const tool = "inspect_image"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || r.Header.Get("Authorization") != "Bearer fixture-mcp" {
			w.WriteHeader(400)
			return
		}
		if request.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != fmt.Sprint(session.Load()) {
			t.Error("MCP discovery and call did not use the same session")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch request.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", fmt.Sprint(session.Add(1)))
			result = map[string]any{"protocolVersion": "2025-03-26"}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			valueType := "string"
			if drift.Load() {
				valueType = "integer"
			}
			result = map[string]any{"tools": []nuwa.Tool{{
				Name: tool, InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","required":["image_id"],"properties":{"image_id":{"type":%q}}}`, valueType)),
			}}}
		case "tools/call":
			calls.Add(1)
			if request.Params.Name != tool || request.Params.Arguments["image_id"] != "IMG-01" {
				t.Errorf("unexpected MCP call: %+v", request.Params)
			}
			result = map[string]any{"isError": toolError.Load(), "content": []map[string]string{{"type": "text", "text": "image result"}}}
		default:
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer server.Close()
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	serverID := createWorkspaceMcpServerForTest(t, "annotation_mcp", fmt.Sprintf(
		`{"type":"http","url":%q,"headers":{"Authorization":"Bearer fixture-mcp"}}`, server.URL))
	machine := uuid.NewString()
	runtime := dbfx.Runtime(t, "Remote ontology runtime", testutil.Cols{"daemon_id": machine})
	agent := dbfx.Agent(t, "Remote ontology agent", runtime, testutil.Cols{
		"mcp_config": `{"mcpServers":{"annotation_mcp":{"url":"https://manual.example/mcp"}}}`,
	})
	sessionID := createHandlerTestChatSession(t, agent)
	project := dbfx.Project(t, "Remote ontology project")
	dbfx.Exec(t, "UPDATE chat_session SET project_id=$1 WHERE id=$2", project, sessionID)
	published := dbfx.Insert(t, "nuwa_extraction", testutil.Cols{
		"id": uuid.NewString(), "workspace_id": testWorkspaceID, "chat_session_id": sessionID, "project_id": project, "creator_id": testUserID,
		"domain": "Annotation", "engine_version": nuwa.Version, "embedding_config": []byte{1}, "materials": "[]",
		"published_catalog": `{"behaviors":[{"name":"InspectImage"}]}`,
		"stage":             "published", "published_at": time.Now(), "published_by": testUserID,
	})
	h := testHandler
	testutil.Call(t, h.AddAgentMcpServer, withURLParam(newRequest("POST", "/mcp", AddAgentMcpServerRequest{ServerID: serverID}), "id", agent)).Want(200)
	dbfx.Cleanup(t, "DELETE FROM nuwa_agent_config WHERE agent_id=$1", agent)
	binding := ontologyAgentConfig{Binding: ontologyBinding{
		VersionID: published, ProjectID: project, RemoteTools: map[string]ontologyRemoteTool{
			"InspectImage": {ServerID: serverID, Name: tool},
		},
	}}
	var saved ontologyAgentConfig
	testutil.Call(t, h.SaveAgentOntology, withURLParam(newRequest("PUT", "/ontology", binding), "id", agent)).Want(200).JSON(&saved)
	if pinned := saved.Binding.RemoteTools["InspectImage"]; pinned.SchemaDigest == "" || pinned.ServerDigest == "" {
		t.Fatal("tool schema and endpoint configuration were not pinned")
	}
	direct, err := h.Queries.ListEnabledAgentMcpServers(context.Background(), db.ListEnabledAgentMcpServersParams{
		AgentID: parseUUID(agent), UsesOntologyBroker: true,
	})
	if err != nil || len(direct) != 0 {
		t.Fatalf("ontology-managed workspace server was mounted directly: %v, %v", direct, err)
	}
	claim, daemonRequest := ontologyRunRequests(t, machine)
	runID := dbfx.Task(t, agent, testutil.Cols{
		"runtime_id": runtime, "chat_session_id": sessionID, "status": "running", "attempt": claim.Attempt, "dispatched_at": claim.DispatchedAt,
	})
	name := ontologyRemoteToolName("InspectImage")
	var tools []nuwa.Tool
	testutil.Call(t, h.HarnessOntologyTools, daemonRequest(runID, claim)).Want(200).JSON(&tools)
	if !slices.ContainsFunc(tools, func(tool nuwa.Tool) bool { return tool.Name == name }) {
		t.Fatal("mapped tool was not exposed to the run")
	}
	invoke := func(imageID any) *testutil.Response {
		t.Helper()
		return testutil.Call(t, h.HarnessOntologyRemoteTool, daemonRequest(runID, map[string]any{
			"claim": claim, "tool": name, "arguments": map[string]any{"image_id": imageID},
		}))
	}
	invoke(42).Want(400)
	invoke("IMG-01").Want(200)
	toolError.Store(true)
	if reply := invoke("IMG-01").Want(200).Map(); reply["isError"] != true {
		t.Fatalf("tool-level error was lost: %v", reply)
	}
	drift.Store(true)
	invoke("IMG-01").Want(502)
	request := testutil.WithURLParams(newRequest("PATCH", "/mcp", map[string]bool{"enabled": false}), "id", agent, "serverId", serverID)
	testutil.Call(t, h.SetAgentMcpServerEnabled, request).Want(200)
	invoke("IMG-01").Want(409)
	if calls.Load() != 2 {
		t.Fatalf("invalid requests or schema drift reached tools/call: %d total calls", calls.Load())
	}

	replacement := dbfx.Insert(t, "nuwa_extraction", testutil.Cols{
		"id": uuid.NewString(), "workspace_id": testWorkspaceID, "chat_session_id": sessionID, "project_id": project, "creator_id": testUserID,
		"domain": "Annotation", "engine_version": nuwa.Version, "embedding_config": []byte{1}, "materials": "[]",
		"candidate": `{"m3-rule-model.yaml":"Rule for version two"}`, "published_catalog": `{"behaviors":[{"name":"InspectImage"}]}`,
		"stage": "published", "published_at": time.Now(), "published_by": testUserID,
	})
	binding.Binding.VersionID = replacement
	binding.Binding.RemoteTools = nil
	testutil.Call(t, h.SaveAgentOntology, withURLParam(newRequest("PUT", "/ontology", binding), "id", agent)).Want(200)
	read := func(run string) *testutil.Response {
		t.Helper()
		return testutil.Call(t, h.HarnessReadOntology, daemonRequest(run, map[string]any{
			"claim": claim, "arguments": map[string]string{"file": "m3-rule-model.yaml"},
		}))
	}
	read(runID).Want(403)
	nextRun := dbfx.Task(t, agent, testutil.Cols{
		"runtime_id": runtime, "chat_session_id": sessionID, "status": "running", "attempt": claim.Attempt, "dispatched_at": claim.DispatchedAt,
	})
	testutil.Call(t, h.HarnessOntologyTools, daemonRequest(nextRun, claim)).Want(200).JSON(&tools)
	if len(tools) != 1 || tools[0].Name != nuwa.PublishedOntologyTool {
		t.Fatalf("an unmapped behavior was exposed after rebinding: %v", tools)
	}
	if reply := read(nextRun).Want(200).Map(); reply["version_id"] != replacement || reply["content"] != "Rule for version two" {
		t.Fatalf("new run did not read the replacement ontology: %v", reply)
	}
}

func TestOntologyEmbeddingConnectionReportsDimension(t *testing.T) {
	h := modelTestHandler(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Errorf("unexpected embedding provider request: %s", r.URL.Path)
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"index":1,"embedding":[0.3,0.4]},{"index":0,"embedding":[0.1,0.2]}]}`))
	}))
	defer upstream.Close()
	req := withURLParam(newRequest("POST", "/models/test", map[string]any{
		"purpose": "embedding", "base_url": upstream.URL + "/v1", "model": "embed", "api_key": "fixture-key",
	}), "id", testWorkspaceID)
	result := testutil.Call(t, h.TestWorkspaceModel, req).Want(200).Map()
	if result["ok"] != true || result["dimensions"] != float64(2) {
		t.Fatalf("unexpected embedding test response: %+v", result)
	}
}
