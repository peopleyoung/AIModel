package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

type ontologyExtractionEngineFunc func(context.Context, nuwa.ExtractionRequest) (nuwa.ExtractionReport, error)

func (f ontologyExtractionEngineFunc) Call(ctx context.Context, request nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
	return f(ctx, request)
}

func TestOntologyExtractionIsBoundToTheCreatingTask(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	runtimeID := dbfx.Runtime(t, "Extraction runtime", testutil.Cols{"owner_id": s.owner, "workspace_id": s.ws})
	agentID := dbfx.Agent(t, "Extraction agent", runtimeID, testutil.Cols{"workspace_id": s.ws, "owner_id": s.owner})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})
	otherTaskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, ontologyMaterialInput())).Want(201).JSON(&material)
	input := map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}}}
	req := s.request("POST", "/", s.owner, input)
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	created := testutil.Call(t, testHandler.CreateOntologyExtraction, req).Want(201).Map()
	id := created["id"].(string)
	if created["task_id"] != taskID {
		t.Fatalf("extraction was not task bound: %v", created)
	}
	req = s.request("GET", "/", s.owner, nil, "extractionId", id)
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", otherTaskID)
	testutil.Call(t, testHandler.GetOntologyExtraction, req).Want(404)
	req = s.request("POST", "/", s.owner, map[string]any{}, "extractionId", id, "action", "cancel")
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", otherTaskID)
	testutil.Call(t, testHandler.OntologyExtractionCommand, req).Want(404)
	req = s.request("GET", "/", s.owner, nil, "extractionId", id)
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	testutil.Call(t, testHandler.GetOntologyExtraction, req).Want(200)

	privateInput := ontologyMaterialInput()
	privateInput["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, privateInput)).Want(201).JSON(&material)
	input["client_token"] = uuid.NewString()
	input["sources"] = []map[string]any{{"material_id": material.Material.ID, "revision": 1}}
	req = s.request("POST", "/", s.owner, input)
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	testutil.Call(t, testHandler.CreateOntologyExtraction, req).Want(404)
}

func TestOntologyExtractionManagedRuntimePersistsSemanticClarification(t *testing.T) {
	distribution := os.Getenv("MULTICA_TEST_NUWA_DIR")
	if distribution == "" {
		t.Skip("explicitly built managed Nuwa distribution required")
	}
	engine, err := nuwa.NewExtractionProcess(distribution, filepath.Join(t.TempDir(), "private-state"))
	if err != nil {
		t.Fatal(err)
	}
	s := newOntologyExtractionTestScope(t)
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{Queries: testHandler.Queries, TxStarter: testPool, Engine: engine}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	input := ontologyMaterialInput()
	input["content"] = "维修工单包含编号和负责人，维修工单记录在系统中。负责人可以分配给维修工单，负责人变更后产生事件。"
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, input)).Want(201).JSON(&material)
	var created service.OntologyExtraction
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, map[string]any{
		"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
	})).Want(201).JSON(&created)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	var waiting service.OntologyExtraction
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", created.ID)).Want(200).JSON(&waiting)
	if waiting.State != "waiting_for_answer" || len(waiting.Cards) == 0 {
		t.Fatalf("managed engine did not expose semantic cards: %+v", waiting)
	}
	card := waiting.Cards[0]
	var schema map[string]any
	if err := json.Unmarshal(card.Expect, &schema); err != nil {
		t.Fatal(err)
	}
	words := schema["properties"].(map[string]any)["actions"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["word"].(map[string]any)["enum"].([]any)
	var actions []map[string]any
	for _, word := range words {
		actions = append(actions, map[string]any{"word": word, "act": "keep", "reason": "S3: The repair procedure uses this business term."})
	}
	evidence := material.Material.ID + "@1#" + material.Material.SHA256
	answer := map[string]any{"card_id": card.ID, "revision": card.Revision + 1, "input_digest": waiting.InputDigest,
		"answer": map[string]any{"actions": actions}, "reason": "The fixed procedure provides the term evidence.", "evidence": []string{evidence}}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, answer, "extractionId", created.ID, "action", "answer")).Want(409)
	answer["revision"] = card.Revision
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, answer, "extractionId", created.ID, "action", "answer")).Want(202)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, answer, "extractionId", created.ID, "action", "answer")).Want(202)
	var settled service.OntologyExtraction
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", created.ID)).Want(200).JSON(&settled)
	if settled.ID != created.ID || settled.BuildID != created.BuildID || len(settled.Decisions) != 1 || settled.Decisions[0].ActorID != s.member || settled.State != "waiting_for_answer" || len(settled.Cards) == 0 || settled.Cards[0].ID == card.ID {
		t.Fatalf("semantic decision or remaining unified clarification was lost: %+v", settled)
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", created.ID, "action", "build")).Want(409)
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", created.ID, "action", "cancel")).Want(202)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", created.ID)).Want(200).JSON(&settled)
	if settled.State != "cancelled" || len(settled.Decisions) != 1 {
		t.Fatalf("managed cancellation lost the decision history: %+v", settled)
	}
}

func TestOntologyExtractionManagedEmbeddingRecoversAndCancelsTheOriginalJob(t *testing.T) {
	distribution := os.Getenv("MULTICA_TEST_NUWA_DIR")
	if distribution == "" {
		t.Skip("explicitly built managed Nuwa distribution required")
	}
	for _, cancelJob := range []bool{false, true} {
		name := "complete"
		if cancelJob {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var job *nuwa.EmbeddingRequest
			var submits, cancels int
			gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer embedding-canary" {
					t.Error("missing operator credential")
				}
				if r.Method == http.MethodPut {
					var input nuwa.EmbeddingRequest
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Error(err)
					}
					job = &input
					submits++
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				if job == nil {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path != "/jobs/"+job.ID {
					t.Error("external job identity changed")
				}
				receipt := nuwa.EmbeddingReceipt{EmbeddingJob: job.EmbeddingJob}
				receipt.State = "running"
				if r.Method == http.MethodDelete {
					cancels++
					if cancels > 1 {
						receipt.State = "cancelled"
					}
				} else if !cancelJob {
					receipt.State = "succeeded"
					for index := range job.Terms {
						receipt.Data = append(receipt.Data, nuwa.EmbeddingVector{Index: index, Embedding: []float64{1, 0.8 + float64(index)*0.001, 0.2}})
					}
				}
				_ = json.NewEncoder(w).Encode(receipt)
			}))
			defer gatewayServer.Close()
			stateRoot := filepath.Join(t.TempDir(), "private-state")
			newEngine := func(revision string) *nuwa.ExtractionProcess {
				t.Helper()
				engine, err := nuwa.NewExtractionProcess(distribution, stateRoot)
				if err != nil {
					t.Fatal(err)
				}
				if revision == "" {
					return engine
				}
				engine.EmbeddingGateway, err = nuwa.NewEmbeddingGateway(nuwa.EmbeddingGatewayConfig{URL: gatewayServer.URL, Model: "semantic-fixture", Revision: revision, APIKey: "embedding-canary"})
				if err != nil {
					t.Fatal(err)
				}
				return engine
			}
			s := newOntologyExtractionTestScope(t)
			previous := testHandler.OntologyExtractions
			testHandler.OntologyExtractions = &service.OntologyExtractionService{Queries: testHandler.Queries, TxStarter: testPool, Engine: newEngine("r1")}
			t.Cleanup(func() { testHandler.OntologyExtractions = previous })
			input := ontologyMaterialInput()
			input["content"] = "维修工单包含编号和负责人，维修工单记录在系统中。负责人可以分配给维修工单，负责人变更后产生事件。"
			var material struct {
				Material service.OntologySourceMaterial `json:"material"`
			}
			testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, input)).Want(201).JSON(&material)
			var run service.OntologyExtraction
			testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, map[string]any{
				"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
			})).Want(201).JSON(&run)
			id, buildID := run.ID, run.BuildID
			read := func() {
				t.Helper()
				testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).JSON(&run)
			}
			tick := func() {
				t.Helper()
				if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
					t.Fatal(err)
				}
				read()
			}
			command := func(action string) {
				t.Helper()
				testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", id, "action", action)).Want(202)
			}
			tick()
			for _, field := range []string{"actions", "fixes"} {
				if run.State != "waiting_for_answer" || len(run.Cards) == 0 {
					t.Fatalf("missing %s card: %+v", field, run)
				}
				card := run.Cards[0]
				rows := []map[string]any{}
				if field == "actions" {
					var schema map[string]any
					if err := json.Unmarshal(card.Expect, &schema); err != nil {
						t.Fatal(err)
					}
					words := schema["properties"].(map[string]any)[field].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["word"].(map[string]any)["enum"].([]any)
					for _, word := range words {
						rows = append(rows, map[string]any{"word": word, "act": "keep", "reason": "S3: Procedure terminology."})
					}
				}
				testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{
					"card_id": card.ID, "revision": card.Revision, "input_digest": run.InputDigest, "answer": map[string]any{field: rows},
					"reason": "The fixed procedure provides this evidence.", "evidence": []string{material.Material.ID + "@1#" + material.Material.SHA256},
				}, "extractionId", id, "action", "answer")).Want(202)
				tick()
			}
			if run.State != "unknown" || run.ErrorCode != "embedding_gateway_state_unknown" || run.Embedding == nil || len(run.Decisions) != 2 {
				t.Fatalf("lost submission must retain the job and both decisions: %+v", run)
			}
			externalID := run.Embedding.ID
			raw := string(mustJSON(t, run))
			if strings.Contains(raw, "embedding-canary") || strings.Contains(raw, gatewayServer.URL) || strings.Contains(raw, `"terms"`) || strings.Contains(raw, `"data"`) {
				t.Fatal("private gateway input leaked through the business API")
			}
			// A restarted process cannot silently rebind an outstanding job.
			testHandler.OntologyExtractions.Engine = newEngine("")
			command("resume")
			tick()
			if run.ErrorCode != "embedding_not_configured" || run.Embedding.ID != externalID {
				t.Fatalf("missing configuration lost the pending job: %+v", run)
			}
			testHandler.OntologyExtractions.Engine = newEngine("r2")
			command("resume")
			tick()
			if run.ErrorCode != "embedding_configuration_changed" || run.Embedding.ID != externalID {
				t.Fatalf("changed configuration rebound the job: %+v", run)
			}
			testHandler.OntologyExtractions.Engine = newEngine("r1")
			command("resume")
			tick()
			if run.ID != id || run.BuildID != buildID || run.Embedding.ID != externalID || len(run.Decisions) != 2 {
				t.Fatalf("restart recovery changed identities or decisions: %+v", run)
			}
			if cancelJob {
				command("cancel")
				tick()
				if run.State != "cancel_requested" {
					t.Fatalf("cancellation was declared stopped before confirmation: %+v", run)
				}
				tick()
				if run.State != "cancelled" || run.Stages[4].State == "completed" {
					t.Fatalf("cancellation did not stop the same job before B5: %+v", run)
				}
			} else {
				if run.State != "answered" || run.ErrorCode != "" || len(run.Artifacts) != 0 {
					t.Fatalf("preparation must not claim a candidate build: %+v", run)
				}
				for _, stage := range run.Stages {
					want := "pending"
					if strings.HasPrefix(stage.Code, "B") {
						want = "completed"
					}
					if stage.State != want {
						t.Fatalf("stage %s = %s, want %s", stage.Code, stage.State, want)
					}
				}
				command("build")
				tick()
				if run.State != "waiting_for_answer" || len(run.Cards) != 1 || run.Cards[0].Kind != "human_review" {
					t.Fatalf("real C1 did not require member review: %+v", run)
				}
				card := run.Cards[0]
				var schema struct {
					Default json.RawMessage `json:"default"`
				}
				if err := json.Unmarshal(card.Expect, &schema); err != nil {
					t.Fatal(err)
				}
				testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{
					"card_id": card.ID, "revision": card.Revision, "input_digest": run.InputDigest, "answer": schema.Default,
					"reason": "Reviewed the real C1 source anchors and candidate names.", "evidence": []string{material.Material.ID + "@1#" + material.Material.SHA256},
				}, "extractionId", id, "action", "answer")).Want(202)
				tick()
				if run.Stages[6].State != "completed" || len(run.Decisions) != 3 || run.Decisions[2].ActorID != s.member || run.Decisions[2].ActorKind != "member" {
					t.Fatalf("real construction confirmation was not persisted: %+v", run)
				}
				command("cancel")
				tick()
				if run.State != "cancelled" || len(run.Decisions) != 3 || len(run.Cards) != 0 {
					t.Fatalf("construction cancellation lost history or retained cards: %+v", run)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if submits != 1 {
				t.Fatalf("submitted %d times after response loss", submits)
			}
		})
	}
}

func TestOntologyExtractionCancelCannotBeReplacedByResume(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{
		Queries: testHandler.Queries, TxStarter: testPool, Engine: ontologyExtractionEngineStub{},
	}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, ontologyMaterialInput())).Want(201).JSON(&material)
	created := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, map[string]any{
		"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
	})).Want(201).Map()
	id := created["id"].(string)
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", id, "action", "cancel")).Want(202)
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", id, "action", "resume")).Want(409)
	got := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	if got["state"] != "cancel_requested" {
		t.Fatalf("resume discarded outstanding cancellation: %v", got)
	}
}

func TestOntologyExtractionRecoversTheSameOperationAfterResponseLoss(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	var calls []string
	engine := ontologyExtractionEngineFunc(func(_ context.Context, request nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
		calls = append(calls, request.Action+":"+request.ID+":"+request.BuildID)
		if len(calls) == 1 {
			return nuwa.ExtractionReport{}, errors.New("response lost: secret-canary")
		}
		return ontologyExtractionEngineStub{}.Call(context.Background(), nuwa.ExtractionRequest{Action: "submit", InputDigest: request.InputDigest})
	})
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{Queries: testHandler.Queries, TxStarter: testPool, Engine: engine}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, ontologyMaterialInput())).Want(201).JSON(&material)
	created := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, map[string]any{
		"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
	})).Want(201).Map()
	id := created["id"].(string)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	unknown := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	if unknown["state"] != "unknown" || unknown["error_code"] != "external_state_unknown" || strings.Contains(string(mustJSON(t, unknown)), "secret-canary") {
		t.Fatalf("uncertain operation leaked errors or lost recoverability: %v", unknown)
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", id, "action", "resume")).Want(202)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	waiting := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	if waiting["state"] != "waiting_for_answer" || len(calls) != 2 || calls[0] != "submit:"+id+":"+created["build_id"].(string) || calls[1] != "query:"+id+":"+created["build_id"].(string) {
		t.Fatalf("recovery did not query the original job: calls=%v response=%v", calls, waiting)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type ontologyExtractionEngineStub struct{}

func newOntologyExtractionTestScope(t *testing.T) ontologyMaterialTestScope {
	t.Helper()
	s := newOntologyMaterialTestScope(t)
	dbfx.Cleanup(t, "DELETE FROM ontology_extraction WHERE workspace_id=$1", s.ws)
	return s
}

func TestOntologyExtractionRechecksSourcesBeforeDispatchAndDisclosure(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	other := newOntologyExtractionTestScope(t)
	var calls int
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{
		Queries: testHandler.Queries, TxStarter: testPool,
		Engine: ontologyExtractionEngineFunc(func(ctx context.Context, request nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
			calls++
			return ontologyExtractionEngineStub{}.Call(ctx, request)
		}),
	}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, ontologyMaterialInput())).Want(201).JSON(&material)
	input := map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}}}
	testutil.Call(t, testHandler.CreateOntologyExtraction, other.request("POST", "/", other.member, input)).Want(404)
	created := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, input)).Want(201).Map()
	id := created["id"].(string)
	testutil.Call(t, testHandler.GetOntologyExtraction, other.request("GET", "/", other.member, nil, "extractionId", id)).Want(404)
	changed := ontologyMaterialInput()
	changed["expected_revision"] = 1
	changed["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, changed, "materialId", material.Material.ID)).Want(200)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("revoked sources were sent to the engine")
	}
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(404)
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, input)).Want(404)
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{}, "extractionId", id, "action", "resume")).Want(404)
	visible := testutil.Call(t, testHandler.ListOntologyExtractions, s.request("GET", "/", s.member, nil)).Want(200).Map()
	if len(visible["items"].([]any)) != 0 {
		t.Fatalf("restricted extraction was listed: %v", visible)
	}
	blocked := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.owner, nil, "extractionId", id)).Want(200).Map()
	if blocked["state"] != "blocked" || blocked["error_code"] != "source_access_revoked" {
		t.Fatalf("revoked dispatch was not blocked: %v", blocked)
	}
}

func (ontologyExtractionEngineStub) Call(_ context.Context, request nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
	report := nuwa.ExtractionReport{
		EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1",
		Cards: []nuwa.ExtractionCard{}, Stages: []nuwa.ExtractionStage{}, Gaps: []string{},
	}
	switch request.Action {
	case "cancel":
		report.State = "cancelled"
	case "submit":
		report.State = "waiting_for_answer"
		report.Cards = []nuwa.ExtractionCard{{
			ID: "semantic-card-1", Revision: 1, InputDigest: request.InputDigest,
			Prompt: "Clarify the extracted term.", Expect: json.RawMessage(`{"type":"object"}`),
		}}
	case "answer", "query":
		var decision service.OntologyDecision
		if err := json.Unmarshal(request.Answer, &decision); err != nil || decision.CardID == "" {
			report.State = "blocked"
			report.ErrorCode = "invalid_answer"
			return report, nil
		}
		report.State = "blocked"
		report.ErrorCode = "embedding_not_configured"
		report.AnsweredCardID = decision.CardID
	default:
		report.State = "blocked"
		report.ErrorCode = "embedding_not_configured"
	}
	return report, nil
}

func TestOntologyExtractionPersistsIdentityAndRejectsChangedRetry(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, ontologyMaterialInput())).Want(201).JSON(&material)
	input := map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": strings.ToUpper(material.Material.ID), "revision": 1}}}
	first := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, input)).Want(201).Map()
	second := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, input)).Want(201).Map()
	if first["id"] == "" || first["id"] != second["id"] || first["input_digest"] == "" {
		t.Fatalf("submission did not preserve its identity: %v / %v", first, second)
	}
	id := first["id"].(string)
	sources := first["sources"].([]any)
	if sources[0].(map[string]any)["material_id"] != material.Material.ID {
		t.Fatalf("source identity was not normalized: %v", sources[0])
	}
	duplicateInput := map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{
		{"material_id": material.Material.ID, "revision": 1},
		{"material_id": strings.ToUpper(material.Material.ID), "revision": 1},
	}}
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, duplicateInput)).Want(400)
	got := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	if got["id"] != id || got["state"] != "blocked" || got["error_code"] != "managed_component_not_configured" {
		t.Fatalf("unavailable engine must retain a recoverable record: %v", got)
	}
	input["sources"] = []map[string]any{{"material_id": material.Material.ID, "revision": 2}}
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, input)).Want(409)
}

func TestOntologyExtractionRespectsMaterialScopeAndCancellation(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	input := ontologyMaterialInput()
	input["access_scope"] = "maintainers"
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, input)).Want(201).JSON(&material)
	submission := map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}}}
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, submission)).Want(404)
	created := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.owner, submission)).Want(201).Map()
	id := created["id"].(string)
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.owner, map[string]any{}, "extractionId", id, "action", "cancel")).Want(202)
	got := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.owner, nil, "extractionId", id)).Want(200).Map()
	if got["state"] != "cancelled" {
		t.Fatalf("cancelled extraction state = %v", got["state"])
	}
}

func TestOntologyExtractionPersistsAcceptedAnswerWhenBuildRemainsBlocked(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.member, ontologyMaterialInput())).Want(201).JSON(&material)

	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{
		Queries: testHandler.Queries, TxStarter: testPool, Engine: ontologyExtractionEngineStub{},
	}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })

	created := testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.member, map[string]any{
		"client_token": uuid.NewString(),
		"sources":      []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
	})).Want(201).Map()
	id := created["id"].(string)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	waiting := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	card := waiting["cards"].([]any)[0].(map[string]any)
	source := waiting["sources"].([]any)[0].(map[string]any)
	evidence := source["material_id"].(string) + "@1#" + source["sha256"].(string)
	answerInput := map[string]any{
		"card_id": card["id"], "revision": card["revision"], "input_digest": waiting["input_digest"],
		"answer": map[string]any{"actions": []map[string]any{{"act": "keep", "word": "repair order", "reason": "Source terminology"}}}, "reason": "The source uses this term consistently.", "evidence": []string{evidence},
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, answerInput, "extractionId", id, "action", "answer")).Want(202)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, answerInput, "extractionId", id, "action", "answer")).Want(202)
	settled := testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", id)).Want(200).Map()
	if settled["state"] != "blocked" || settled["error_code"] != "embedding_not_configured" {
		t.Fatalf("expected a blocked build prerequisite after accepting the answer: %v", settled)
	}
	decisions := settled["decisions"].([]any)
	if len(decisions) != 1 || decisions[0].(map[string]any)["card_id"] != card["id"] {
		t.Fatalf("accepted answer was not persisted exactly once: %v", decisions)
	}
}

func TestOntologyExtractionHumanReviewCannotBeConfirmedByTaskCredentials(t *testing.T) {
	s := newOntologyExtractionTestScope(t)
	runtimeID := dbfx.Runtime(t, "Review runtime", testutil.Cols{"owner_id": s.owner, "workspace_id": s.ws})
	agentID := dbfx.Agent(t, "Review agent", runtimeID, testutil.Cols{"workspace_id": s.ws, "owner_id": s.owner})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})
	var actorKind string
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{
		Queries: testHandler.Queries, TxStarter: testPool,
		Engine: ontologyExtractionEngineFunc(func(_ context.Context, input nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
			report := nuwa.ExtractionReport{EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1"}
			if input.Action == "answer" {
				var record map[string]any
				if err := json.Unmarshal(input.Answer, &record); err != nil {
					t.Fatal(err)
				}
				actorKind, _ = record["actor_kind"].(string)
				report.State, report.AnsweredCardID = "answered", "review:C1:fixed"
				return report, nil
			}
			report.State = "waiting_for_answer"
			report.Cards = []nuwa.ExtractionCard{{ID: "review:C1:fixed", Kind: "human_review", Revision: 1,
				InputDigest: input.InputDigest, Prompt: "Confirm the fixed C1 candidates.", Expect: json.RawMessage(`{"type":"object"}`)}}
			return report, nil
		}),
	}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, ontologyMaterialInput())).Want(201).JSON(&material)
	req := s.request("POST", "/", s.owner, map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}}})
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	var created service.OntologyExtraction
	testutil.Call(t, testHandler.CreateOntologyExtraction, req).Want(201).JSON(&created)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"card_id": "review:C1:fixed", "revision": 1, "input_digest": created.InputDigest,
		"answer": map[string]any{"approve": true}, "reason": "Reviewed the source and exact candidates.",
		"evidence": []string{material.Material.ID + "@1#" + material.Material.SHA256}}
	req = s.request("POST", "/", s.owner, input, "extractionId", created.ID, "action", "answer")
	testutil.WithHeaders(req, "X-Actor-Source", "task_token", "X-Task-ID", taskID)
	testutil.Call(t, testHandler.OntologyExtractionCommand, req).Want(403)
	input["actor_kind"] = "member"
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.owner, input, "extractionId", created.ID, "action", "answer")).Want(400)
	delete(input, "actor_kind")
	testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, input, "extractionId", created.ID, "action", "answer")).Want(202)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got service.OntologyExtraction
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", created.ID)).Want(200).JSON(&got)
	if actorKind != "member" || len(got.Decisions) != 1 || got.Decisions[0].ActorID != s.member {
		t.Fatalf("human identity not preserved: kind=%q decisions=%+v", actorKind, got.Decisions)
	}
}

func TestOntologyExtractionRechecksPendingHumanReviewerBeforeDispatch(t *testing.T) {
	for _, revoke := range []string{"membership", "source"} {
		t.Run(revoke, func(t *testing.T) {
			s := newOntologyExtractionTestScope(t)
			calls := 0
			previous := testHandler.OntologyExtractions
			testHandler.OntologyExtractions = &service.OntologyExtractionService{
				Queries: testHandler.Queries, TxStarter: testPool,
				Engine: ontologyExtractionEngineFunc(func(_ context.Context, input nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
					calls++
					if input.Action == "cancel" {
						if len(input.Answer) != 0 {
							t.Fatal("revoked pending approval must not accompany cancellation")
						}
						return nuwa.ExtractionReport{State: "cancelled", EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1"}, nil
					}
					return nuwa.ExtractionReport{State: "waiting_for_answer", EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1",
						Cards: []nuwa.ExtractionCard{{ID: "review:C1:fixed", Kind: "human_review", Revision: 1,
							InputDigest: input.InputDigest, Prompt: "Confirm the fixed candidates.", Expect: json.RawMessage(`{"type":"object"}`)}}}, nil
				}),
			}
			t.Cleanup(func() { testHandler.OntologyExtractions = previous })
			var material struct {
				Material service.OntologySourceMaterial `json:"material"`
			}
			testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, ontologyMaterialInput())).Want(201).JSON(&material)
			var run service.OntologyExtraction
			testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.owner, map[string]any{
				"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
			})).Want(201).JSON(&run)
			if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
				t.Fatal(err)
			}
			testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.member, map[string]any{
				"card_id": "review:C1:fixed", "revision": 1, "input_digest": run.InputDigest,
				"answer": map[string]any{"approve": true}, "reason": "Reviewed the fixed candidates.",
				"evidence": []string{material.Material.ID + "@1#" + material.Material.SHA256},
			}, "extractionId", run.ID, "action", "answer")).Want(202)
			if revoke == "membership" {
				// Simulate a membership revocation between queueing and worker dispatch.
				dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", s.ws, s.member)
			} else {
				changed := ontologyMaterialInput()
				changed["expected_revision"], changed["access_scope"] = 1, "maintainers"
				testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, changed, "materialId", material.Material.ID)).Want(200)
			}
			if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
				t.Fatal(err)
			}
			testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.owner, nil, "extractionId", run.ID)).Want(200).JSON(&run)
			if calls != 1 || run.State != "blocked" || run.ErrorCode != "reviewer_access_revoked" || len(run.Decisions) != 0 {
				t.Fatalf("revoked reviewer reached the engine: calls=%d run=%+v", calls, run)
			}
			testutil.Call(t, testHandler.OntologyExtractionCommand, s.request("POST", "/", s.owner, map[string]any{}, "extractionId", run.ID, "action", "cancel")).Want(202)
			if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
				t.Fatal(err)
			}
			testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.owner, nil, "extractionId", run.ID)).Want(200).JSON(&run)
			if calls != 2 || run.State != "cancelled" || len(run.Decisions) != 0 {
				t.Fatalf("reviewer revocation prevented owner cancellation: calls=%d run=%+v", calls, run)
			}
		})
	}
}
