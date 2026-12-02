package handler

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/harness"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestOntologyRoleBindingPreviewsFixedDefinitionsForExistingMember(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := preparePublicationReview(t, s, c)
	decidePublication(t, s, c, review, "approve", 200)
	runtime := dbfx.Runtime(t, "Binding runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	agent := dbfx.Agent(t, "Existing training member", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	squad := dbfx.Squad(t, "Training squad", agent, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
	for _, table := range []string{"ontology_role_binding", "ontology_run_binding"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	var publication service.OntologyPublication
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).JSON(&publication)
	input := map[string]any{"squad_id": squad, "agent_id": agent, "extraction_id": c.ExtractionID, "version": 1, "content_digest": publication.ContentDigest, "role": "Training", "element_ids": []string{c.Elements[0].ID}, "modules": []any{}, "expected_revision": 0, "client_token": uuid.NewString(), "state": "active"}
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.member, input)).Want(403)
	preview := testutil.Call(t, testHandler.PreviewOntologyRoleBinding, s.request("POST", "/", s.owner, input)).Want(200).Map()
	if preview["execution_enabled"] != false || preview["consumer_digest"] == "" {
		t.Fatalf("missing definition-only consumer preview: %v", preview)
	}
	created := testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201).Map()
	if created["revision"] != float64(1) || created["squad_id"] != squad || created["agent_id"] != agent {
		t.Fatalf("incorrect contextual binding: %v", created)
	}
	replayed := testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201).Map()
	if replayed["usable"] != true || created["id"] != replayed["id"] {
		t.Fatalf("retry changed the usable binding: %v", replayed)
	}
	// Neither task credentials nor caller-supplied definitions may manage roles.
	machine := s.request("PUT", "/", s.owner, input)
	testutil.WithHeaders(machine, "X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, machine).Want(403)
	for _, field := range []string{"content_digest", "element_ids", "consumer"} {
		invalid := map[string]any{}
		for key, value := range input {
			invalid[key] = value
		}
		want := 400
		switch field {
		case "content_digest":
			invalid[field] = strings.Repeat("0", 64)
			want = 409
		case "element_ids":
			invalid[field] = []string{"unpublished-definition"}
		case "consumer":
			invalid[field] = map[string]any{"execution_enabled": true}
		}
		testutil.Call(t, testHandler.PreviewOntologyRoleBinding, s.request("POST", "/", s.owner, invalid)).Want(want)
	}
	// A concurrent edit must never overwrite another role revision.
	requests := make([]*http.Request, 2)
	for i := range requests {
		next := map[string]any{}
		for key, value := range input {
			next[key] = value
		}
		next["expected_revision"], next["client_token"] = 1, uuid.NewString()
		requests[i] = s.request("PUT", "/", s.owner, next)
	}
	statuses := make(chan int, 2)
	var edits sync.WaitGroup
	for _, request := range requests {
		edits.Add(1)
		go func() {
			defer edits.Done()
			out := httptest.NewRecorder()
			testHandler.SaveOntologyRoleBinding(out, request)
			statuses <- out.Code
		}()
	}
	edits.Wait()
	close(statuses)
	createdCount, conflicts := 0, 0
	for status := range statuses {
		if status == 201 {
			createdCount++
		}
		if status == 409 {
			conflicts++
		}
	}
	if createdCount != 1 || conflicts != 1 {
		t.Fatalf("concurrent edit outcomes: created=%d conflicts=%d", createdCount, conflicts)
	}
	page := testutil.Call(t, testHandler.ListOntologyRoleBindings, s.request("GET", "/", s.member, nil)).Want(200).Map()
	if len(page["items"].([]any)) != 1 {
		t.Fatalf("retry duplicated binding: %v", page)
	}
}

func TestOntologyRoleBindingReachesOrdinaryMemberClaimAndPinnedSkill(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := preparePublicationReview(t, s, c)
	decidePublication(t, s, c, review, "approve", 200)
	for _, table := range []string{"ontology_role_binding", "ontology_run_binding"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	runtime := dbfx.Runtime(t, "Role claim runtime", map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	leader := dbfx.Agent(t, "Existing leader", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	worker := dbfx.Agent(t, "Existing data member", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	squad := dbfx.Squad(t, "Bound squad", leader, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
	dbfx.SquadMember(t, squad, "agent", worker)
	var pub service.OntologyPublication
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).JSON(&pub)
	input := map[string]any{"squad_id": squad, "agent_id": worker, "extraction_id": c.ExtractionID, "version": 1, "content_digest": pub.ContentDigest, "role": "Data preparation", "element_ids": []string{c.Elements[0].ID}, "modules": []any{}, "state": "active", "expected_revision": 0, "client_token": uuid.NewString()}
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201)
	issue := dbfx.Issue(t, "Read role definitions", map[string]any{"workspace_id": s.ws})
	task := dbfx.Task(t, worker, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad})
	req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
	req.Header.Set("X-Client-Capabilities", "skill-bundles-v1,deepseek-harness-v1,ontology-behaviors-v1")
	req = testutil.WithURLParams(req, "runtimeId", runtime)
	var response struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(200).JSON(&response)
	if response.Task == nil || response.Task.Ontology == nil {
		t.Fatal("ordinary member claim did not carry its fixed role consumer")
	}
	got := response.Task
	if got.Ontology.Consumer.Role != "Data preparation" || got.Ontology.Consumer.SquadID != squad || got.IsLeaderTask {
		t.Fatalf("wrong role context: %+v", got.Ontology)
	}
	if !strings.Contains(got.Agent.Instructions, "Fixed business role") {
		t.Fatal("missing runtime instructions")
	}
	var ref service.AgentSkillRefData
	for _, r := range got.Agent.SkillRefs {
		if r.Source == "ontology" {
			ref = r
		}
	}
	if ref.ID == "" {
		t.Fatal("missing role skill ref")
	}
	resolve := newDaemonTokenRequest("POST", "/", map[string]any{"skills": []any{map[string]any{"id": ref.ID, "source": ref.Source, "hash": ref.Hash}}}, s.ws, runtimeDaemonID(t, runtime))
	resolve = testutil.WithURLParams(resolve, "runtimeId", runtime, "taskId", task)
	var resolved struct {
		Bundles []service.AgentSkillData `json:"bundles"`
	}
	testutil.Call(t, testHandler.ResolveTaskSkillBundles, resolve).Want(200).JSON(&resolved)
	if len(resolved.Bundles) != 1 || !strings.Contains(resolved.Bundles[0].Files[0].Content, "Data preparation") {
		t.Fatalf("role package not materializable: %+v", resolved)
	}
	skill := resolved.Bundles[0]
	root := t.TempDir()
	files := []execenv.SkillFileContextForEnv{}
	for _, f := range skill.Files {
		files = append(files, execenv.SkillFileContextForEnv{Path: f.Path, Content: f.Content})
	}
	environment, err := execenv.Prepare(execenv.PrepareParams{WorkspacesRoot: root, WorkspaceID: s.ws, TaskID: task, Provider: "native", Task: execenv.TaskContextForEnv{AgentSkills: []execenv.SkillContextForEnv{{Name: skill.Name, Content: skill.Content, Files: files}}}}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(environment.WorkDir, ".multica", "skills", skill.Name, "role.json"))
	if err != nil || !strings.Contains(string(raw), got.Ontology.BindingID) || !strings.Contains(string(raw), `"task_id": "`+task+`"`) {
		t.Fatalf("fixed role was not materialized: %v", err)
	}
	consumerReq := s.request("GET", "/", s.owner, nil)
	consumerReq.Header.Set("Authorization", "Bearer "+got.AuthToken)
	testutil.WithHeaders(consumerReq, "X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", worker)
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumerReq).Want(200)
	dbfx.Exec(t, "UPDATE task_token SET created_at=now()-interval '1 day' WHERE task_id=$1", task)
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumerReq).Want(403)
	dbfx.Exec(t, "UPDATE task_token SET created_at=now() WHERE task_id=$1", task)
	resolve.Body = io.NopCloser(strings.NewReader(`{"skills":[{"id":"` + ref.ID + `","source":"ontology","hash":"wrong"}]}`))
	testutil.Call(t, testHandler.ResolveTaskSkillBundles, resolve).Want(409)
	// A locally cached skill is not execution authority. Verify the native
	// gateway's current-claim authorization independently of cache presence.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", task)
	model := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
	model.Header.Set("Authorization", "Bearer "+got.RemoteMCPDaemonToken)
	claim := harness.Claim{Attempt: got.Attempt, DispatchedAt: *got.DispatchedAt}
	if _, err := testHandler.loadHarnessRun(model, task, claim); err != nil {
		t.Fatalf("valid bound run denied model authorization: %v", err)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='dispatched' WHERE id=$1", task)
	input["expected_revision"] = 1
	input["client_token"] = uuid.NewString()
	input["state"] = "revoked"
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201)
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumerReq).Want(409)
	resolve.Body = io.NopCloser(strings.NewReader(`{"skills":[{"id":"` + ref.ID + `","source":"ontology","hash":"` + ref.Hash + `"}]}`))
	testutil.Call(t, testHandler.ResolveTaskSkillBundles, resolve).Want(409)
	start := newDaemonTokenRequest("POST", "/", map[string]any{"runtime_id": runtime, "dispatched_at": *got.DispatchedAt}, s.ws, runtimeDaemonID(t, runtime))
	testutil.Call(t, testHandler.StartTask, testutil.WithURLParams(start, "taskId", task)).Want(409)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", task)
	if _, err := testHandler.loadHarnessRun(model, task, claim); err == nil {
		t.Fatal("cached skill bypassed revoked model authority")
	}
}

func TestOntologyRoleBindingIsolatesSquadsAndRejectsStaleRuns(t *testing.T) {
	s, candidate := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := decidePublication(t, s, candidate, preparePublicationReview(t, s, candidate), "approve", 200)
	for _, table := range []string{"ontology_role_binding", "ontology_run_binding"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	runtime := dbfx.Runtime(t, "Context isolation", map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	agent := dbfx.Agent(t, "Existing shared member", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
	var pub service.OntologyPublication
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", candidate.ExtractionID, "version", "1")).Want(200).JSON(&pub)
	issue := dbfx.Issue(t, "Contextual execution", map[string]any{"workspace_id": s.ws})
	var tasks []string
	var claimToken string
	var inputs []map[string]any
	for i, role := range []string{"Prepare data", "Review data"} {
		squad := dbfx.Squad(t, role, agent, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
		input := map[string]any{"squad_id": squad, "agent_id": agent, "extraction_id": candidate.ExtractionID, "version": 1, "content_digest": pub.ContentDigest, "role": role, "element_ids": []string{candidate.Elements[0].ID}, "modules": []any{}, "state": "active", "expected_revision": 0, "client_token": uuid.NewString()}
		inputs = append(inputs, input)
		testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201)
		task := dbfx.Task(t, agent, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad, "is_leader_task": true})
		tasks = append(tasks, task)
		req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
		req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
		var response struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(req, "runtimeId", runtime)).Want(200).JSON(&response)
		if response.Task == nil || response.Task.Ontology == nil || response.Task.Ontology.Consumer.Role != role || response.Task.Ontology.Consumer.SquadID != squad || !response.Task.IsLeaderTask || len(response.Task.Agent.Skills) == 0 {
			t.Fatalf("leader context %d did not remain isolated", i)
		}
		if response.Task.PriorSessionID != "" || response.Task.PriorWorkDir != "" {
			t.Fatal("new role context reused another role's conversation or workdir")
		}
		claimToken = response.Task.AuthToken
		if i == 0 {
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', session_id='previous-role-session', work_dir='/tmp/previous-role' WHERE id=$1", task)
		}
	}
	input := inputs[1]
	input["expected_revision"], input["state"], input["client_token"] = 1, "revoked", uuid.NewString()
	// A revoke needs only the contextual identity and expected revision.
	minimal := map[string]any{"squad_id": input["squad_id"], "agent_id": agent, "expected_revision": 1, "state": "revoked", "client_token": input["client_token"]}
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, minimal)).Want(201)
	testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, minimal)).Want(201)
	consumer := s.request("GET", "/", s.owner, nil)
	consumer.Header.Set("Authorization", "Bearer "+claimToken)
	testutil.WithHeaders(consumer, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", tasks[1])
	testutil.Call(t, testHandler.GetTaskOntologyRoleConsumer, consumer).Want(409)
	// The first squad is still independently usable; the shared G0 can then
	// revoke both roles without altering their immutable audit records.
	decidePublication(t, s, candidate, review, "revoke", 200)
	page := testutil.Call(t, testHandler.ListOntologyRoleBindings, s.request("GET", "/", s.owner, nil)).Want(200).Map()
	for _, item := range page["items"].([]any) {
		if item.(map[string]any)["usable"] != false {
			t.Fatal("revoked publication remained usable")
		}
	}
}

func TestOntologyRoleBindingDeniesMissingOrIncompatibleContext(t *testing.T) {
	for _, mode := range []string{"missing-member-role", "member-removed", "publication-revoked", "unknown-contract", "foreign-workspace", "unbound-squad", "quick-create-missing-role", "old-daemon"} {
		t.Run(mode, func(t *testing.T) {
			s, c := publicationScope(t)
			assignPublicationReviewer(t, s, "G0", 0, s.owner)
			review := decidePublication(t, s, c, preparePublicationReview(t, s, c), "approve", 200)
			for _, table := range []string{"ontology_role_binding", "ontology_run_binding"} {
				dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
			}
			runtime := dbfx.Runtime(t, mode, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
			leader := dbfx.Agent(t, "Leader", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
			worker := dbfx.Agent(t, "Worker", runtime, map[string]any{"workspace_id": s.ws, "owner_id": s.owner})
			squad := dbfx.Squad(t, mode, leader, map[string]any{"workspace_id": s.ws, "creator_id": s.owner})
			dbfx.SquadMember(t, squad, "agent", worker)
			var pub service.OntologyPublication
			testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).JSON(&pub)
			boundAgent := worker
			if mode == "missing-member-role" {
				boundAgent = leader
			}
			input := map[string]any{"squad_id": squad, "agent_id": boundAgent, "extraction_id": c.ExtractionID, "version": 1, "content_digest": pub.ContentDigest, "role": "Scoped worker", "element_ids": []string{c.Elements[0].ID}, "modules": []any{}, "state": "active", "expected_revision": 0, "client_token": uuid.NewString()}
			if mode != "unbound-squad" {
				testutil.Call(t, testHandler.SaveOntologyRoleBinding, s.request("PUT", "/", s.owner, input)).Want(201)
			}
			switch mode {
			case "member-removed":
				dbfx.Exec(t, "DELETE FROM squad_member WHERE squad_id=$1 AND member_id=$2", squad, worker)
			case "publication-revoked":
				decidePublication(t, s, c, review, "revoke", 200)
			case "unknown-contract":
				dbfx.Exec(t, `UPDATE ontology_role_binding SET document=jsonb_set(document,'{consumer,contract}','"future-contract"') WHERE workspace_id=$1`, s.ws)
			case "foreign-workspace":
				other := newOntologyMaterialTestScope(t)
				testutil.Call(t, testHandler.SaveOntologyRoleBinding, other.request("PUT", "/", other.owner, input)).Want(404)
				return
			}
			issue := dbfx.Issue(t, mode, map[string]any{"workspace_id": s.ws})
			if mode == "quick-create-missing-role" {
				context, _ := json.Marshal(service.QuickCreateContext{Type: service.QuickCreateContextType, WorkspaceID: s.ws, RequesterID: s.owner, SquadID: squad, Prompt: "Create a scoped issue"})
				dbfx.Task(t, leader, map[string]any{"runtime_id": runtime, "context": context})
			} else {
				dbfx.Task(t, worker, map[string]any{"runtime_id": runtime, "issue_id": issue, "squad_id": squad})
			}
			req := newDaemonTokenRequest("POST", "/", nil, s.ws, runtimeDaemonID(t, runtime))
			req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1,ontology-behaviors-v1")
			if mode == "old-daemon" {
				req.Header.Set("X-Client-Capabilities", "deepseek-harness-v1")
			}
			var response struct {
				Task *AgentTaskResponse `json:"task"`
			}
			testutil.Call(t, testHandler.ClaimTaskByRuntime, testutil.WithURLParams(req, "runtimeId", runtime)).Want(200).JSON(&response)
			if (response.Task != nil) != (mode == "unbound-squad") {
				t.Fatalf("claim delivery did not enforce %s", mode)
			}
		})
	}
}
