package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/modelcontrol"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestWorkspaceModelConnectionCredentialsNoWriteAndAccounting(t *testing.T) {
	h := modelConnectionHandler(t)
	h.ModelAdmission = modelcontrol.New(testPool, modelcontrol.DefaultLimits(), nil)
	dbfx.Cleanup(t, "DELETE FROM model_call WHERE workspace_id=$1", testWorkspaceID)
	var calls atomic.Int32
	var authHeader atomic.Value
	authHeader.Store("Bearer saved-fixture-key")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != authHeader.Load().(string) || r.URL.Path != "/responses" {
			t.Error("test ignored saved/draft API key or protocol")
		}
		var body struct {
			Model string `json:"model"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "draft-model" {
			t.Error("test ignored current draft model")
		}
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"private-upstream-detail saved-fixture-key","type":"authentication_error"}}`)
	}))
	defer upstream.Close()
	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Stored Channel",
		"base_url": upstream.URL,
		"api_key":  "saved-" + "fixture-key",
	}, "", 201)
	model := saveModelForTest(t, h, modelTestBody(ch.ID, "stored model", "saved-model", false), "", 201)
	before, err := h.Queries.GetWorkspaceModel(context.Background(), db.GetWorkspaceModelParams{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(model.ID)})
	if err != nil {
		t.Fatal(err)
	}
	caps := model.Capabilities
	caps.API, caps.StreamingToolCalls = "responses", false
	body := map[string]any{"base_url": upstream.URL, "model": "draft-model", "capabilities": caps}
	body["base_url"] = "https://stale.example.test/v1"
	reqSaved := testutil.WithURLParams(newRequest("POST", "/models/test", body), "id", testWorkspaceID, "modelId", model.ID)
	var result llm.ConnectionTest
	response := testutil.Call(t, h.TestWorkspaceModel, reqSaved).Want(200).JSON(&result)
	if result.OK || result.Code != "model_authentication_failed" || result.Stage != "text" || strings.Contains(response.Body.String(), "fixture-key") || strings.Contains(response.Body.String(), "private-upstream-detail") || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unsafe failure result: %+v", result)
	}
	body["base_url"] = upstream.URL
	if calls.Load() != 1 {
		t.Fatalf("diagnostic retried requests: %d", calls.Load())
	}
	after, err := h.Queries.GetWorkspaceModel(context.Background(), db.GetWorkspaceModelParams{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(model.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if before.Name != after.Name || before.BaseUrl != after.BaseUrl || before.UpstreamModel != after.UpstreamModel || !bytes.Equal(before.Capabilities, after.Capabilities) || !bytes.Equal(before.ApiKeyEncrypted, after.ApiKeyEncrypted) {
		t.Fatal("test saved draft configuration or API key")
	}
	var accounted int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM model_call WHERE workspace_id=$1 AND purpose='connection_test' AND task_id IS NULL AND finished_at IS NOT NULL AND outcome='failed' AND http_status=401`, parseUUID(testWorkspaceID)).Scan(&accounted); err != nil || accounted != 1 {
		t.Fatalf("diagnostic calls bypassed shared ledger: count=%d error=%v", accounted, err)
	}
	// New drafts have the same transport without creating a model row.
	authHeader.Store("Bearer draft-fixture-key")
	body["api_key"] = "draft-fixture-key"
	req := testutil.WithURLParams(newRequest("POST", "/models/test", body), "id", testWorkspaceID)
	testutil.Call(t, h.TestWorkspaceModel, req).Want(200)
	models, err := h.Queries.ListWorkspaceModels(context.Background(), parseUUID(testWorkspaceID))
	if err != nil || len(models) != 1 {
		t.Fatal("draft test created a model")
	}
}

func TestWorkspaceModelConnectionUsesLiveChannelCredentialsAfterEdit(t *testing.T) {
	h := modelConnectionHandler(t)

	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer oldServer.Close()

	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rotated-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer newServer.Close()

	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Live Channel",
		"base_url": oldServer.URL,
		"api_key":  "initial-key",
	}, "", 201)
	m1 := saveModelForTest(t, h, modelTestBody(ch.ID, "m1", "model-1", false), "", 201)
	m2 := saveModelForTest(t, h, modelTestBody(ch.ID, "m2", "model-2", false), "", 201)

	// Before channel edit, testing m1 hits oldServer (401).
	var res1 llm.ConnectionTest
	testutil.Call(t, h.TestWorkspaceModel, testutil.WithURLParams(newRequest("POST", "/models/test", map[string]any{
		"model":        m1.Model,
		"capabilities": m1.Capabilities,
	}), "id", testWorkspaceID, "modelId", m1.ID)).Want(200).JSON(&res1)
	if res1.OK || res1.Code != "model_authentication_failed" {
		t.Fatalf("expected auth failure against old server, got %+v", res1)
	}

	// Edit channel base_url and api_key without touching m1 or m2.
	saveChannelForTest(t, h, map[string]any{
		"name":     "Live Channel",
		"base_url": newServer.URL,
		"api_key":  "rotated-key",
	}, ch.ID, 200)

	// Both m1 and m2 immediately succeed using the updated channel values.
	for _, m := range []workspaceModelResponse{m1, m2} {
		var res llm.ConnectionTest
		testutil.Call(t, h.TestWorkspaceModel, testutil.WithURLParams(newRequest("POST", "/models/test", map[string]any{
			"model":        m.Model,
			"capabilities": m.Capabilities,
		}), "id", testWorkspaceID, "modelId", m.ID)).Want(200).JSON(&res)
		if !res.OK {
			t.Fatalf("model %s did not pick up updated channel config: %+v", m.Name, res)
		}
	}
}

func TestWorkspaceModelConnectionAuthorizationAndValidation(t *testing.T) {
	h := modelTestHandler(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Saved Channel",
		"base_url": server.URL,
		"api_key":  "fixture-key",
	}, "", 201)
	model := saveModelForTest(t, h, modelTestBody(ch.ID, "saved", "m", false), "", 201)
	body := map[string]any{"base_url": server.URL, "model": "m", "capabilities": model.Capabilities}
	request := func() *http.Request {
		return testutil.WithURLParams(newRequest("POST", "/models/test", body), "id", testWorkspaceID, "modelId", model.ID)
	}
	member := dbfx.User(t, "connection-member@example.test", "Member")
	dbfx.Member(t, testWorkspaceID, member, "member")
	req := request()
	req.Header.Set("X-User-ID", member)
	testutil.Call(t, h.TestWorkspaceModel, req).Want(403)
	req = request()
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", uuid.NewString())
	testutil.Call(t, h.TestWorkspaceModel, req).Want(403)
	other := dbfx.Workspace(t, "Other", "model-connection-"+uuid.NewString())
	foreignCh := uuid.NewString()
	dbfx.Insert(t, "workspace_model_channel", testutil.Cols{"id": foreignCh, "workspace_id": other, "name": "foreign-ch", "base_url": server.URL})
	foreign := uuid.NewString()
	dbfx.Insert(t, "workspace_model", testutil.Cols{"id": foreign, "workspace_id": other, "channel_id": foreignCh, "name": "foreign", "upstream_model": "m", "capabilities": json.RawMessage(`{}`)})
	req = testutil.WithURLParams(request(), "id", testWorkspaceID, "modelId", foreign)
	testutil.Call(t, h.TestWorkspaceModel, req).Want(404)
	req = testutil.WithURLParams(request(), "id", testWorkspaceID, "modelId", "bad-id")
	testutil.Call(t, h.TestWorkspaceModel, req).Want(400)
	body["base_url"] = "https://secret:credential@example.test"
	testutil.Call(t, h.TestWorkspaceModel, request()).Want(400)
	body["base_url"], body["unknown"] = server.URL, true
	testutil.Call(t, h.TestWorkspaceModel, request()).Want(400)
	if calls.Load() != 0 {
		t.Fatal("unauthorized or invalid probe reached upstream")
	}
}

func TestWorkspaceModelConnectionRequiresOfficialRuntime(t *testing.T) {
	t.Setenv("MULTICA_HARNESS_DIR", t.TempDir())
	h := modelTestHandler(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer upstream.Close()
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 32}
	body := map[string]any{"base_url": upstream.URL, "model": "m", "capabilities": caps}
	req := testutil.WithURLParams(newRequest("POST", "/models/test", body), "id", testWorkspaceID)
	var result llm.ConnectionTest
	testutil.Call(t, h.TestWorkspaceModel, req).Want(200).JSON(&result)
	if result.OK || result.Code != "model_runtime_unavailable" || calls.Load() != 0 {
		t.Fatalf("connection check bypassed official runtime: %+v requests=%d", result, calls.Load())
	}
}

func TestWorkspaceModelConnectionSharesAdmissionScope(t *testing.T) {
	controller := modelcontrol.New(testPool, modelcontrol.DefaultLimits(), nil)
	dbfx.Cleanup(t, "DELETE FROM model_call WHERE workspace_id=$1", testWorkspaceID)
	call := llm.Call{Scope: llm.CallScope{WorkspaceID: testWorkspaceID, Purpose: "connection_test"}, Model: "fixture", ReservedTokens: 100}
	finish, err := controller.Acquire(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	defer finish(context.Background(), llm.CallResult{Outcome: "cancelled"})
	h := modelConnectionHandler(t)
	h.ModelAdmission = controller
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	caps := llm.Capabilities{StreamingToolCalls: true, ContextTokens: 32768, MaxOutputTokens: 1024, MaxToolArgumentBytes: 4096, MaxTools: 32}
	body := map[string]any{"base_url": server.URL, "model": "m", "capabilities": caps}
	req := testutil.WithURLParams(newRequest("POST", "/models/test", body), "id", testWorkspaceID)
	var result llm.ConnectionTest
	testutil.Call(t, h.TestWorkspaceModel, req).Want(200).JSON(&result)
	if result.OK || result.Code != "model_quota_exceeded" || requests.Load() != 0 {
		t.Fatalf("probe bypassed quota: %+v", result)
	}
}

// Handler tests isolate draft/secret/access wiring. The official adapter and
// HTTP/MCP execution are covered by modelprobe's explicit-bundle integrations.
func modelConnectionHandler(t *testing.T) *Handler {
	t.Helper()
	h := modelTestHandler(t)
	h.ModelConnectionCheck = func(ctx context.Context, config llm.Config) llm.ConnectionTest {
		result := llm.ConnectionTest{Stage: "text"}
		route, budget := "chat/completions", "max_completion_tokens"
		if config.Capabilities.API == "responses" {
			route, budget = "responses", "max_output_tokens"
		}
		body, _ := json.Marshal(map[string]any{"model": config.DefaultModel, budget: config.Capabilities.MaxOutputTokens, "stream": true})
		response, err := llm.New(config).Forward(ctx, route, body)
		if err != nil {
			result.Code = llm.FailureCode(err)
			return result
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode == http.StatusOK {
			result.OK, result.Stage, result.Code = true, "complete", "ok"
			return result
		}
		result.Code = "model_step_failed"
		if response.StatusCode == 401 {
			result.Code = "model_authentication_failed"
		}
		return result
	}
	return h
}
