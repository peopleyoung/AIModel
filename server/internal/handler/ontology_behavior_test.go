package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// Exercise the business HTTP boundary with real claims, publication approval,
// persisted operations and the actual workspace asset catalog.
func TestOntologyBehaviorQueriesAssetsWithExactClaimAndReplay(t *testing.T) {
	s, c := publicationScope(t)
	input := reviewedCandidateInput(c)
	for i := range input.Artifacts {
		if input.Artifacts[i].Name == "m2-behavior-model.yaml" {
			input.Artifacts[i].Content = strings.Replace(input.Artifacts[i].Content, "events: [OwnerAssigned]}]", "events: [OwnerAssigned]}, {name: SearchAssets, cn_name: Search assets, type: 查询, object: RepairOrder, params: [], returns: [], writes: []}]", 1)
		}
	}
	var changed service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, input, "extractionId", c.ExtractionID)).Want(201).JSON(&changed)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(changed), "extractionId", c.ExtractionID)).Want(201).JSON(&c)
	if !c.EligibleForG0 {
		t.Fatalf("candidate not eligible: %+v", c.Findings)
	}
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	decidePublication(t, s, c, preparePublicationReview(t, s, c), "approve", 200)
	var pub service.OntologyPublication
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).JSON(&pub)
	behavior := ""
	for _, e := range c.Elements {
		if e.Name == "SearchAssets" {
			behavior = e.ID
		}
	}
	if behavior == "" {
		t.Fatal("query behavior fixture missing")
	}
	runtime := dbfx.Runtime(t, "Behavior runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	agent := dbfx.Agent(t, "Asset reader", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	squad := dbfx.Squad(t, "Behavior squad", agent, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
	for _, table := range []string{"ontology_role_binding", "ontology_run_binding", "ontology_behavior_operation"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	for _, table := range []string{"asset", "asset_version", "asset_file", "asset_location", "asset_relation", "asset_audit"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	catalog := assetTestScope{s.ws, s.owner, s.member}
	asset := catalog.create(t, "synthetic dataset", service.AssetVersionInput{Label: "v1", SourceSummary: "Synthetic asset fixture", Files: []service.AssetFileInput{{RelativePath: "data.json"}}, Locations: []service.AssetLocationInput{{Kind: "external", Node: "test-node", Path: "/fixtures"}}})
	testutil.Call(t, testHandler.PublishAssetVersion, catalog.request("POST", "/", s.owner, map[string]any{"revision": 1}, "assetId", asset.Asset.ID.String(), "versionId", asset.Version.ID.String())).Want(200)
	binding := map[string]any{"squad_id": squad, "agent_id": agent, "extraction_id": c.ExtractionID, "version": 1, "content_digest": pub.ContentDigest, "role": "Asset discovery", "element_ids": []string{behavior}, "modules": []any{}, "state": "active", "expected_revision": 0, "client_token": uuid.NewString(), "behavior_mappings": []any{map[string]any{"behavior_id": behavior, "connector_version": "multica.assets.search/v1"}}}
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, binding)).Want(201)
	issue := dbfx.Issue(t, "Find assets", map[string]any{"workspace_id": s.ws})
	task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad})
	claim := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
	claim.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
	var response struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(claim, "runtimeId", runtime)).Want(200).JSON(&response)
	if response.Task == nil {
		t.Fatal("claim unavailable")
	}
	if len(response.Task.Ontology.Execution.Mappings) != 1 {
		t.Fatal("claim did not pin the configured mapping")
	}
	request := func(method string, body any, ids ...string) *http.Request {
		r := s.request(method, "/", s.owner, body, ids...)
		testutil.WithHeaders(r, "Authorization", "Bearer "+response.Task.AuthToken, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
		return r
	}
	op := uuid.NewString()
	args := map[string]any{"operation_id": op, "behavior_id": behavior, "connector_version": "multica.assets.search/v1", "parameters": map[string]any{"search": "synthetic", "limit": 10}}
	first := testutil.Call(t, testHandler.ExecuteOntologyBehavior, request("POST", args)).Want(200).Map()
	if first["status"] != "succeeded" || first["initiating_agent_id"] != agent || first["operation_id"] != op || first["binding_id"] != response.Task.Ontology.BindingID {
		t.Fatalf("missing exact operation identity: %v", first)
	}
	items := first["result"].(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["asset"].(map[string]any)["id"] != asset.Asset.ID.String() {
		t.Fatalf("real catalog query failed: %v", first)
	}
	retry := testutil.Call(t, testHandler.ExecuteOntologyBehavior, request("POST", args)).Want(200).Map()
	if retry["completed_at"] != first["completed_at"] {
		t.Fatal("retry executed the query again")
	}
	testutil.Call(t, testHandler.GetOntologyBehaviorOperation, request("GET", nil, "operationId", op)).Want(200)
	args["parameters"] = map[string]any{"search": "different"}
	testutil.Call(t, testHandler.ExecuteOntologyBehavior, request("POST", args)).Want(409)
	args["operation_id"] = uuid.NewString()
	args["parameters"] = map[string]any{"workspace_id": uuid.NewString()}
	testutil.Call(t, testHandler.ExecuteOntologyBehavior, request("POST", args)).Want(400)
	testutil.Call(t, testHandler.ExecuteOntologyBehavior, s.request("POST", "/", s.owner, args)).Want(403)

	// Run the real authentication middleware and business handlers. Spoofed
	// scope headers cannot open raw writes or raw asset reads for a bound task.
	router := chi.NewRouter()
	router.Use(middleware.Auth(testHandler.Queries, nil, nil, nil))
	router.Use(testHandler.RestrictOntologyTask)
	base := "/api/workspaces/" + s.ws + "/ontology"
	router.Post(base+"/behavior-operations", testHandler.ExecuteOntologyBehavior)
	router.Get(base+"/behavior-operations/{operationId}", testHandler.GetOntologyBehaviorOperation)
	router.Get("/api/workspaces/{id}/ontology/role-consumer", testHandler.GetTaskOntologyRoleConsumer)
	router.Post("/api/workspaces/{id}/assets", testHandler.CreateAsset)
	router.Get("/api/workspaces/{id}/assets", testHandler.ListAssets)
	router.Put("/api/issues/{id}", testHandler.UpdateIssue)
	router.Put("/api/workspaces/{id}/ontology/role-bindings", testHandler.SaveOntologyRoleBinding)
	for _, endpoint := range []struct{ method, path string }{
		{"POST", "/api/workspaces/" + s.ws + "/assets"}, {"GET", "/api/workspaces/" + s.ws + "/assets"},
		{"PUT", "/api/issues/" + issue}, {"PUT", base + "/role-bindings"},
	} {
		r := testutil.JSONRequest(endpoint.method, endpoint.path, map[string]any{"status": "done"})
		testutil.WithHeaders(r, "Authorization", "Bearer "+response.Task.AuthToken, "X-Actor-Source", "human", "X-Workspace-ID", uuid.NewString())
		out := httptest.NewRecorder()
		router.ServeHTTP(out, r)
		if out.Code != 403 || !strings.Contains(out.Body.String(), "raw_business_api_disabled") {
			t.Fatalf("raw endpoint bypass %s %s: %d %s", endpoint.method, endpoint.path, out.Code, out.Body.String())
		}
	}
	call := func(body any) *httptest.ResponseRecorder {
		r := request("POST", body)
		out := httptest.NewRecorder()
		testHandler.ExecuteOntologyBehavior(out, r)
		return out
	}
	// Concurrent retries have one persisted outcome; no external write is
	// inferred from acceptance, a timeout, or a duplicated operation identity.
	args = map[string]any{"operation_id": uuid.NewString(), "behavior_id": behavior, "connector_version": "multica.assets.search/v1", "parameters": map[string]any{}}
	var wg sync.WaitGroup
	results := make(chan string, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := call(args)
			if out.Code != 200 {
				results <- out.Body.String()
				return
			}
			results <- out.Body.String()
		}()
	}
	wg.Wait()
	close(results)
	a, b := <-results, <-results
	if a != b || !strings.Contains(a, `"status":"succeeded"`) {
		t.Fatal("concurrent retry changed outcome")
	}
	args["operation_id"] = uuid.NewString()
	args["write_intent"] = map[string]any{"action": "publish", "subject_id": asset.Version.ID.String(), "expected_state": "draft", "expected_revision": 1, "target_state": "published", "review_id": uuid.NewString()}
	blocked := call(args)
	if blocked.Code != 200 || !strings.Contains(blocked.Body.String(), `"blocked_reason":"atomic_write_unavailable"`) || !strings.Contains(blocked.Body.String(), `"approving_human_id":""`) {
		t.Fatalf("fabricated approval enabled write: %s", blocked.Body.String())
	}
	delete(args, "write_intent")
	args["operation_id"] = uuid.NewString()
	args["behavior_id"] = "not-in-role"
	if out := call(args); out.Code != 200 || !strings.Contains(out.Body.String(), `"blocked_reason":"behavior_not_in_role"`) {
		t.Fatalf("unbound behavior executed: %s", out.Body.String())
	}
	args["behavior_id"] = behavior
	args["operation_id"] = uuid.NewString()
	args["connector_version"] = "future/v9"
	if out := call(args); out.Code != 200 || !strings.Contains(out.Body.String(), `"blocked_reason":"connector_mismatch"`) {
		t.Fatalf("unknown connector executed: %s", out.Body.String())
	}
	args["connector_version"] = "multica.assets.search/v1"
	args["operation_id"] = uuid.NewString()
	dbfx.Exec(t, "UPDATE task_token SET created_at=now()-interval '1 day' WHERE task_id=$1", task)
	if out := call(args); out.Code != 403 {
		t.Fatalf("stale claim accepted: %d", out.Code)
	}
	dbfx.Exec(t, "UPDATE task_token SET created_at=now() WHERE task_id=$1", task)
	binding["expected_revision"], binding["client_token"], binding["state"] = 1, uuid.NewString(), "revoked"
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, binding)).Want(201)
	if out := call(args); out.Code != 409 {
		t.Fatalf("revoked binding accepted: %d %s", out.Code, out.Body.String())
	}
}
