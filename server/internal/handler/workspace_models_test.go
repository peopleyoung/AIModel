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
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/modelcontrol"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

func modelTestHandler(t *testing.T) *Handler {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &Handler{Queries: testHandler.Queries, TxStarter: testPool, TaskService: testHandler.TaskService, ModelSecretBox: box, LLM: llm.New(llm.Config{})}
}

func saveChannelForTest(t *testing.T, h *Handler, body map[string]any, id string, status int) workspaceModelChannelResponse {
	t.Helper()
	method := http.MethodPost
	if id != "" {
		method = http.MethodPut
	}
	req := withURLParam(newRequest(method, "/api/workspaces/"+testWorkspaceID+"/model-channels", body), "id", testWorkspaceID)
	req = testutil.WithURLParams(req, "id", testWorkspaceID, "channelId", id)
	var out workspaceModelChannelResponse
	resp := testutil.Call(t, h.SaveWorkspaceModelChannel, req).Want(status)
	if status == 200 || status == 201 {
		resp.JSON(&out)
		if key, _ := body["api_key"].(string); key != "" && strings.Contains(resp.Body.String(), key) {
			t.Fatal("channel API key echoed")
		}
		if id == "" {
			dbfx.Cleanup(t, "DELETE FROM workspace_model_channel WHERE id=$1", out.ID)
		}
	}
	return out
}

func modelTestBody(channelID, name, model string, primary bool) map[string]any {
	return map[string]any{
		"channel_id": channelID,
		"name":       name,
		"model":      model,
		"is_default": primary,
		"enabled":    true,
		"capabilities": llm.Capabilities{
			StreamingToolCalls:   true,
			ContextTokens:        32768,
			MaxOutputTokens:      1024,
			MaxToolArgumentBytes: 4096,
			MaxTools:             32,
		},
	}
}

func saveModelForTest(t *testing.T, h *Handler, body map[string]any, id string, status int) workspaceModelResponse {
	t.Helper()
	method := http.MethodPost
	if id != "" {
		method = http.MethodPut
	}
	req := withURLParam(newRequest(method, "/api/workspaces/"+testWorkspaceID+"/models", body), "id", testWorkspaceID)
	req = testutil.WithURLParams(req, "id", testWorkspaceID, "modelId", id)
	var out workspaceModelResponse
	resp := testutil.Call(t, h.SaveWorkspaceModel, req).Want(status)
	if status == 200 || status == 201 {
		resp.JSON(&out)
		if id == "" {
			dbfx.Cleanup(t, "DELETE FROM workspace_model WHERE id=$1", out.ID)
		}
	}
	return out
}

func TestWorkspaceModelsCredentialsPermissionsAndLifecycle(t *testing.T) {
	h := modelTestHandler(t)
	ctx := context.Background()

	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Primary Channel",
		"base_url": "https://example.test/v1",
		"api_key":  "fixture-" + "key",
	}, "", 201)
	if !ch.HasAPIKey {
		t.Fatal("channel must report has_api_key=true")
	}
	storedChannel, err := h.Queries.GetWorkspaceModelChannel(ctx, db.GetWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		ID:          parseUUID(ch.ID),
	})
	if err != nil || bytes.Contains(storedChannel.ApiKeyEncrypted, []byte("fixture-"+"key")) {
		t.Fatal("channel API key not encrypted")
	}
	plain, err := h.ModelSecretBox.Open(storedChannel.ApiKeyEncrypted)
	if err != nil || string(plain) != "fixture-"+"key" {
		t.Fatal("encrypted channel API key cannot be read")
	}

	// Updating channel without api_key preserves existing encrypted key.
	saveChannelForTest(t, h, map[string]any{
		"name":     "Primary Channel Renamed",
		"base_url": "https://example.test/v1",
	}, ch.ID, 200)
	storedChannel, _ = h.Queries.GetWorkspaceModelChannel(ctx, db.GetWorkspaceModelChannelParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		ID:          parseUUID(ch.ID),
	})
	plain, _ = h.ModelSecretBox.Open(storedChannel.ApiKeyEncrypted)
	if string(plain) != "fixture-"+"key" {
		t.Fatal("omitted channel key erased saved key")
	}

	// Channel listing must never leak plaintext or encrypted key.
	listChReq := withURLParam(newRequest("GET", "/model-channels", nil), "id", testWorkspaceID)
	var chList []workspaceModelChannelResponse
	chListResp := testutil.Call(t, h.ListWorkspaceModelChannels, listChReq).Want(200).JSON(&chList)
	if len(chList) != 1 || strings.Contains(chListResp.Body.String(), "fixture-"+"key") || strings.Contains(chListResp.Body.String(), "encrypted") {
		t.Fatal("unsafe channel listing")
	}

	// Create first model under the channel.
	firstBody := modelTestBody(ch.ID, "first", "same-model", false)
	firstCaps := firstBody["capabilities"].(llm.Capabilities)
	firstCaps.API = "responses"
	firstBody["capabilities"] = firstCaps
	first := saveModelForTest(t, h, firstBody, "", 201)
	if !first.Default || !first.HasAPIKey || first.ChannelID != ch.ID || first.BaseURL != "https://example.test/v1" {
		t.Fatalf("unexpected first model response: %+v", first)
	}

	// Channel with models cannot be deleted (AC6).
	delChReq := testutil.WithURLParams(newRequest("DELETE", "/model-channels", nil), "id", testWorkspaceID, "channelId", ch.ID)
	delChResp := testutil.Call(t, h.DeleteWorkspaceModelChannel, delChReq).Want(409)
	if !strings.Contains(strings.ToLower(delChResp.Body.String()), "model") {
		t.Fatalf("expected clear error message when deleting non-empty channel, got: %s", delChResp.Body.String())
	}

	// Updating model preserves omitted protocol selector.
	body := modelTestBody(ch.ID, "renamed", "same-model", true)
	updated := saveModelForTest(t, h, body, first.ID, 200)
	if updated.Capabilities.API != "responses" {
		t.Fatal("older client erased the saved model protocol")
	}

	req := withURLParam(newRequest("GET", "/models", nil), "id", testWorkspaceID)
	var list []workspaceModelResponse
	response := testutil.Call(t, h.ListWorkspaceModels, req).Want(200).JSON(&list)
	if len(list) != 1 || strings.Contains(response.Body.String(), "fixture-"+"key") || strings.Contains(response.Body.String(), "encrypted") {
		t.Fatal("unsafe model listing")
	}

	// Permissions: member forbidden, admin allowed, agent forbidden for both channels and models.
	for _, role := range []string{"member", "admin"} {
		userID := dbfx.User(t, "models-"+role+"@example.test", role)
		dbfx.Member(t, testWorkspaceID, userID, role)
		expected := 403
		if role == "admin" {
			expected = 201
		}
		chReq := withURLParam(newRequest("POST", "/model-channels", map[string]any{
			"name":     "ch-" + role,
			"base_url": "https://example.test",
		}), "id", testWorkspaceID)
		chReq.Header.Set("X-User-ID", userID)
		chOut := testutil.Call(t, h.SaveWorkspaceModelChannel, chReq).Want(expected)
		if expected == 201 {
			id := chOut.Map()["id"].(string)
			dbfx.Cleanup(t, "DELETE FROM workspace_model_channel WHERE id=$1", id)
		}

		mReq := withURLParam(newRequest("POST", "/models", modelTestBody(ch.ID, role, "m", false)), "id", testWorkspaceID)
		mReq.Header.Set("X-User-ID", userID)
		out := testutil.Call(t, h.SaveWorkspaceModel, mReq).Want(expected)
		if expected == 201 {
			id := out.Map()["id"].(string)
			dbfx.Cleanup(t, "DELETE FROM workspace_model WHERE id=$1", id)
		}
	}

	agentChReq := withURLParam(newRequest("POST", "/model-channels", map[string]any{
		"name":     "agent-ch",
		"base_url": "https://example.test",
	}), "id", testWorkspaceID)
	agentChReq.Header.Set("X-Actor-Source", "task_token")
	agentChReq.Header.Set("X-Agent-ID", uuid.NewString())
	testutil.Call(t, h.SaveWorkspaceModelChannel, agentChReq).Want(403)

	req = withURLParam(newRequest("POST", "/models", body), "id", testWorkspaceID)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", uuid.NewString())
	testutil.Call(t, h.SaveWorkspaceModel, req).Want(403)

	// Default model and assigned model protections remain intact.
	req = testutil.WithURLParams(newRequest("DELETE", "/models", nil), "id", testWorkspaceID, "modelId", first.ID)
	testutil.Call(t, h.DeleteWorkspaceModel, req).Want(409)
	second := saveModelForTest(t, h, modelTestBody(ch.ID, "second", "same-model", true), "", 201)
	rt := dbfx.Runtime(t, "model lifecycle", testutil.Cols{"provider": "native"})
	dbfx.Agent(t, "model lifecycle", rt, testutil.Cols{"model": first.ID})
	testutil.Call(t, h.DeleteWorkspaceModel, req).Want(409)
	body["is_default"], body["enabled"] = false, false
	saveModelForTest(t, h, body, first.ID, 409)
	if _, err := h.workspaceModelClient(ctx, parseUUID(uuid.NewString()), second.ID); err == nil {
		t.Fatal("cross-workspace model accepted")
	}

	// Clearing channel key propagates to models.
	clearedCh := saveChannelForTest(t, h, map[string]any{
		"name":     "Primary Channel Renamed",
		"base_url": "https://example.test/v1",
		"api_key":  "",
	}, ch.ID, 200)
	if clearedCh.HasAPIKey {
		t.Fatal("explicit empty key did not clear channel key")
	}

	// Empty channel can be deleted after its models are removed.
	emptyCh := saveChannelForTest(t, h, map[string]any{
		"name":     "Disposable Channel",
		"base_url": "https://disposable.example.test/v1",
	}, "", 201)
	unused := saveModelForTest(t, h, modelTestBody(emptyCh.ID, "unused", "m", false), "", 201)
	testutil.Call(t, h.DeleteWorkspaceModelChannel, testutil.WithURLParams(newRequest("DELETE", "/model-channels", nil), "id", testWorkspaceID, "channelId", emptyCh.ID)).Want(409)
	testutil.Call(t, h.DeleteWorkspaceModel, testutil.WithURLParams(newRequest("DELETE", "/models", nil), "id", testWorkspaceID, "modelId", unused.ID)).Want(204)
	testutil.Call(t, h.DeleteWorkspaceModelChannel, testutil.WithURLParams(newRequest("DELETE", "/model-channels", nil), "id", testWorkspaceID, "channelId", emptyCh.ID)).Want(204)
}

func TestWorkspaceModelChannelDiscoverModels(t *testing.T) {
	h := modelTestHandler(t)

	// 1. Valid discovery
	validUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer discover-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`)
	}))
	defer validUpstream.Close()

	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Valid Provider",
		"base_url": validUpstream.URL,
		"api_key":  "discover-key",
	}, "", 201)
	var discovered channelModelDiscoveryResponse
	req := testutil.WithURLParams(newRequest("POST", "/model-channels/discover", map[string]any{}), "id", testWorkspaceID, "channelId", ch.ID)
	testutil.Call(t, h.DiscoverWorkspaceModelChannelModels, req).Want(200).JSON(&discovered)
	if !discovered.OK || len(discovered.Models) != 2 || discovered.Models[0] != "gpt-4o" || discovered.Models[1] != "gpt-4o-mini" {
		t.Fatalf("unexpected discovery result: %+v", discovered)
	}

	// Also works when base_url already ends with /v1.
	chWithV1 := saveChannelForTest(t, h, map[string]any{
		"name":     "Valid Provider V1",
		"base_url": validUpstream.URL + "/v1",
		"api_key":  "discover-key",
	}, "", 201)
	var discoveredV1 channelModelDiscoveryResponse
	reqV1 := testutil.WithURLParams(newRequest("POST", "/model-channels/discover", map[string]any{}), "id", testWorkspaceID, "channelId", chWithV1.ID)
	testutil.Call(t, h.DiscoverWorkspaceModelChannelModels, reqV1).Want(200).JSON(&discoveredV1)
	if !discoveredV1.OK || len(discoveredV1.Models) != 2 {
		t.Fatalf("unexpected /v1 discovery result: %+v", discoveredV1)
	}

	// 2. Auth failure (401/403)
	badKeyCh := saveChannelForTest(t, h, map[string]any{
		"name":     "Auth Fail Provider",
		"base_url": validUpstream.URL,
		"api_key":  "wrong-key",
	}, "", 201)
	var authRes channelModelDiscoveryResponse
	reqAuth := testutil.WithURLParams(newRequest("POST", "/model-channels/discover", map[string]any{}), "id", testWorkspaceID, "channelId", badKeyCh.ID)
	testutil.Call(t, h.DiscoverWorkspaceModelChannelModels, reqAuth).Want(200).JSON(&authRes)
	if authRes.OK || authRes.ErrorCode != "auth_failed" {
		t.Fatalf("expected auth_failed, got %+v", authRes)
	}

	// 3. Invalid format response (non-JSON / missing data)
	badFormatUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>not json</html>")
	}))
	defer badFormatUpstream.Close()
	badFormatCh := saveChannelForTest(t, h, map[string]any{
		"name":     "Bad Format Provider",
		"base_url": badFormatUpstream.URL,
	}, "", 201)
	var formatRes channelModelDiscoveryResponse
	reqFormat := testutil.WithURLParams(newRequest("POST", "/model-channels/discover", map[string]any{}), "id", testWorkspaceID, "channelId", badFormatCh.ID)
	testutil.Call(t, h.DiscoverWorkspaceModelChannelModels, reqFormat).Want(200).JSON(&formatRes)
	if formatRes.OK || formatRes.ErrorCode != "invalid_response" {
		t.Fatalf("expected invalid_response, got %+v", formatRes)
	}

	// 4. Network error (unreachable port)
	deadCh := saveChannelForTest(t, h, map[string]any{
		"name":     "Unreachable Provider",
		"base_url": "http://127.0.0.1:1",
	}, "", 201)
	var netRes channelModelDiscoveryResponse
	reqNet := testutil.WithURLParams(newRequest("POST", "/model-channels/discover", map[string]any{}), "id", testWorkspaceID, "channelId", deadCh.ID)
	testutil.Call(t, h.DiscoverWorkspaceModelChannelModels, reqNet).Want(200).JSON(&netRes)
	if netRes.OK || netRes.ErrorCode != "network_error" {
		t.Fatalf("expected network_error, got %+v", netRes)
	}
}

func TestBatchCreateWorkspaceModelsAtomicAndDefaultRules(t *testing.T) {
	h := modelTestHandler(t)
	ctx := context.Background()

	ch := saveChannelForTest(t, h, map[string]any{
		"name":     "Batch Channel",
		"base_url": "https://batch.example.test/v1",
		"api_key":  "batch-key",
	}, "", 201)

	// 1. Validation failure rolls back entire batch (no partial writes).
	badReq := withURLParam(newRequest("POST", "/models/batch", map[string]any{
		"channel_id": ch.ID,
		"purpose":    "chat",
		"model_ids":  []string{"valid-model", "   "},
	}), "id", testWorkspaceID)
	testutil.Call(t, h.BatchCreateWorkspaceModels, badReq).Want(400)
	rows, err := h.Queries.ListWorkspaceModels(ctx, parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ChannelID == parseUUID(ch.ID) {
			t.Fatalf("failed batch left partial model row: %+v", r)
		}
	}

	// 2. First batch for embedding sets first model as default, second as non-default.
	embedReq := withURLParam(newRequest("POST", "/models/batch", map[string]any{
		"channel_id": ch.ID,
		"purpose":    "embedding",
		"model_ids":  []string{"embed-a", "embed-b"},
	}), "id", testWorkspaceID)
	var embedCreated []workspaceModelResponse
	testutil.Call(t, h.BatchCreateWorkspaceModels, embedReq).Want(201).JSON(&embedCreated)
	for _, m := range embedCreated {
		dbfx.Cleanup(t, "DELETE FROM workspace_model WHERE id=$1", m.ID)
	}
	if len(embedCreated) != 2 || !embedCreated[0].Default || embedCreated[1].Default {
		t.Fatalf("first embedding batch default assignment wrong: %+v", embedCreated)
	}

	// 3. Subsequent batch for same purpose does NOT steal default.
	embedReq2 := withURLParam(newRequest("POST", "/models/batch", map[string]any{
		"channel_id": ch.ID,
		"purpose":    "embedding",
		"model_ids":  []string{"embed-c", "embed-d"},
	}), "id", testWorkspaceID)
	var embedCreated2 []workspaceModelResponse
	testutil.Call(t, h.BatchCreateWorkspaceModels, embedReq2).Want(201).JSON(&embedCreated2)
	for _, m := range embedCreated2 {
		dbfx.Cleanup(t, "DELETE FROM workspace_model WHERE id=$1", m.ID)
	}
	if len(embedCreated2) != 2 || embedCreated2[0].Default || embedCreated2[1].Default {
		t.Fatalf("second embedding batch should not steal default: %+v", embedCreated2)
	}
}

// Harness gateways use the assigned endpoint, model and key with shared accounting.
// Editing agent/model/channel settings after configuration must not change the run.
func TestWorkspaceModelsRouteHarnessRunsAndPinConfiguration(t *testing.T) {
	h := modelTestHandler(t)
	h.ModelAdmission = modelcontrol.New(testPool, modelcontrol.DefaultLimits(), nil)
	dbfx.Cleanup(t, "DELETE FROM model_call WHERE workspace_id=$1", testWorkspaceID)
	const machine = "multi-model-test"
	const token = "mdt_multi_model_fixture"
	rt := dbfx.Runtime(t, "multi model", testutil.Cols{"provider": "native", "daemon_id": machine})
	dbfx.Insert(t, "daemon_token", testutil.Cols{"workspace_id": testWorkspaceID, "daemon_id": machine, "token_hash": auth.HashToken(token), "expires_at": time.Now().Add(time.Hour)})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(middleware.WithDaemonContext(r.Context(), testWorkspaceID, machine)))
		})
	})
	router.Get("/api/daemon/native/config", h.NativeModelConfig)
	router.Post("/api/daemon/tasks/{taskId}/harness/{attempt}/{dispatch}/v1/*", h.HarnessModelProxy)
	api := httptest.NewServer(router)
	defer api.Close()
	for i := range 3 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			key, model := fmt.Sprintf("key-%d", i), fmt.Sprintf("model-%d", i)
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model string `json:"model"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Model != model || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("wrong per-agent model or API key")
				}
				calls++
				if i == 2 {
					if r.URL.Path != "/responses" {
						t.Error("saved Responses protocol did not reach the model transport")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n")
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer upstream.Close()
			ch := saveChannelForTest(t, h, map[string]any{
				"name":     "ch-" + model,
				"base_url": upstream.URL,
				"api_key":  key,
			}, "", 201)
			modelBody := modelTestBody(ch.ID, model, model, false)
			if i == 2 {
				caps := modelBody["capabilities"].(llm.Capabilities)
				caps.API = "responses"
				modelBody["capabilities"] = caps
			}
			conf := saveModelForTest(t, h, modelBody, "", 201)
			a := dbfx.Agent(t, "model-agent-"+fmt.Sprint(i), rt, testutil.Cols{"model": conf.ID})
			dispatched := time.Now().UTC().Truncate(time.Microsecond)
			chatID := dbfx.ChatSession(t, a)
			taskID := dbfx.Task(t, a, testutil.Cols{"chat_session_id": chatID, "runtime_id": rt, "status": "running", "attempt": 1, "dispatched_at": dispatched})
			configReq, _ := http.NewRequest(http.MethodGet, api.URL+"/api/daemon/native/config?task_id="+taskID, nil)
			configReq.Header.Set("Authorization", "Bearer "+token)
			configResponse, e := http.DefaultClient.Do(configReq)
			if e != nil {
				t.Fatal(e)
			}
			configResponse.Body.Close()
			if configResponse.StatusCode != 200 {
				t.Fatalf("config %d", configResponse.StatusCode)
			}

			saveChannelForTest(t, h, map[string]any{
				"name":     "ch-" + model,
				"base_url": "http://127.0.0.1:1",
				"api_key":  "wrong-key",
			}, ch.ID, 200)
			changed := modelTestBody(ch.ID, model, "wrong-model", conf.Default)
			saveModelForTest(t, h, changed, conf.ID, 200)
			if _, err := testPool.Exec(context.Background(), "UPDATE agent SET model='' WHERE id=$1", a); err != nil {
				t.Fatal(err)
			}
			route := "chat/completions"
			body := map[string]any{"model": model, "max_tokens": int64(1024), "stream": true, "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
			if i == 2 {
				route = "responses"
				delete(body, "max_tokens")
				delete(body, "messages")
				body["max_output_tokens"] = 1024
				body["input"] = "hello"
			}
			raw, _ := json.Marshal(body)
			request, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/daemon/tasks/%s/harness/1/%s/v1/%s", api.URL, taskID, dispatched.Format(time.RFC3339Nano), route), bytes.NewReader(raw))
			request.Header.Set("Authorization", "Bearer "+token)
			response, e := http.DefaultClient.Do(request)
			if e != nil {
				t.Fatal(e)
			}
			output, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != 200 || !bytes.Contains(output, []byte("done")) || calls != 1 {
				t.Fatalf("proxy response %d %s calls=%d", response.StatusCode, output, calls)
			}
			var accounted int
			if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM model_call WHERE workspace_id=$1 AND task_id=$2 AND purpose='execution' AND outcome='completed' AND http_status=200 AND finished_at IS NOT NULL`, parseUUID(testWorkspaceID), parseUUID(taskID)).Scan(&accounted); err != nil || accounted != 1 {
				t.Fatalf("Harness request missing from execution ledger: count=%d error=%v", accounted, err)
			}

			row, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
			if err != nil || len(row.NativeModelConfig) == 0 || bytes.Contains(row.NativeModelConfig, []byte(key)) {
				t.Fatal("missing or plaintext run snapshot")
			}
			public, _ := json.Marshal(row)
			if bytes.Contains(public, []byte("native_model_config")) || bytes.Contains(public, []byte("credential")) {
				t.Fatal("snapshot leaked in task JSON")
			}
		})
	}
}
