package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

func candidateArtifacts() []nuwa.ExtractionArtifact {
	files := []struct{ name, body string }{
		{"m1-object-model.yaml", "model_type: object\naggregates: [{name: RepairOrder, cn_name: Repair order, type: 读写对象, attributes: [{name: owner, type: string}]}]\n"},
		{"m2-behavior-model.yaml", "model_type: behavior\nbehaviors: [{name: assign_owner, cn_name: Assign owner, type: 命令, object: RepairOrder, rules: [OwnerRequired], events: [OwnerAssigned]}]\n"},
		{"m3-rule-model.yaml", "model_type: rule\nrules: [{name: OwnerRequired, cn_name: Owner required, type: 校验, message: Owner is required, object: RepairOrder, expr: owner != null, used_by: [assign_owner]}]\n"},
		{"me-event-model.yaml", "model_type: event\nevents: [{name: OwnerAssigned, cn_name: Owner assigned, after: Assignment succeeds, producer: assign_owner, subscribers: []}]\n"},
		{"m4-scene-model.yaml", "model_type: scene\nuse_cases: [{name: AssignRepair, cn_name: Assign repair, entry: assign_owner, steps: [{type: action, ref: assign_owner}, {type: check, ref: OwnerRequired}, {type: fact, ref: OwnerAssigned}]}]\n"},
		{"m6-flow-model.yaml", "model_type: flow\nflows: [{name: RepairFlow, cn_name: Repair flow, objects: [RepairOrder], start: Start, end: End, activities: [{name: Start, type: 开始, next: Assign}, {name: Assign, type: 场景调用, use_case: AssignRepair, next: End}, {name: End, type: 结束}]}]\n"},
		{"io-model.yaml", "model_type: io\ntables: [{name: repair_order, cn_name: Repair orders, object: RepairOrder, columns: [{name: owner, type: TEXT}]}]\nqueries: []\ncontracts: []\n"},
		{"cases.yaml", "model_type: cases\ncases: [{name: AssignSuccess, cn_name: Successful assignment, given: An open order, when: Assign an owner, then: OwnerAssigned}]\n"},
		{"manifest.json", `{"model_type":"MANIFEST","model_files":["m1-object-model.yaml","m2-behavior-model.yaml","m3-rule-model.yaml","me-event-model.yaml","m4-scene-model.yaml","m6-flow-model.yaml"],"io_file":"io-model.yaml","cases_file":"cases.yaml","human_approval":false,"production_enabled":false,"multica_extraction":{"g0_approved":false,"publication":false,"implementation_execution":false}}`},
	}
	artifacts := make([]nuwa.ExtractionArtifact, 0, len(files))
	for _, file := range files {
		if file.name != "manifest.json" {
			file.body += "version: '1.0'\nframework: v6\nphase: P2\ndomain: review-fixture\n"
		}
		sum := sha256.Sum256([]byte(file.body))
		artifacts = append(artifacts, nuwa.ExtractionArtifact{Name: file.name, Content: file.body, SHA256: hex.EncodeToString(sum[:])})
	}
	return artifacts
}

func newOntologyCandidateTestScope(t *testing.T) (ontologyMaterialTestScope, service.OntologyExtraction) {
	t.Helper()
	s := newOntologyExtractionTestScope(t)
	dbfx.Cleanup(t, "DELETE FROM ontology_candidate_revision WHERE workspace_id=$1", s.ws)
	previous := testHandler.OntologyExtractions
	testHandler.OntologyExtractions = &service.OntologyExtractionService{Queries: testHandler.Queries, TxStarter: testPool,
		Engine: ontologyExtractionEngineFunc(func(context.Context, nuwa.ExtractionRequest) (nuwa.ExtractionReport, error) {
			return nuwa.ExtractionReport{State: "candidate_ready", EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1", Artifacts: candidateArtifacts()}, nil
		})}
	t.Cleanup(func() { testHandler.OntologyExtractions = previous })
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/", s.owner, ontologyMaterialInput())).Want(201).JSON(&material)
	var extraction service.OntologyExtraction
	testutil.Call(t, testHandler.CreateOntologyExtraction, s.request("POST", "/", s.owner, map[string]any{
		"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}},
	})).Want(201).JSON(&extraction)
	if _, err := testHandler.TickOntologyExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, extraction
}

func TestOntologyCandidateReviewKeepsOriginalAndRejectsStaleRevisions(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	get := func(revision string) map[string]any {
		t.Helper()
		params := []string{"extractionId", extraction.ID}
		if revision != "" {
			params = append(params, "revision", revision)
		}
		return testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.member, nil, params...)).Want(200).Map()
	}
	if get("")["candidate"] != nil {
		t.Fatal("reading started a review")
	}
	created := testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).Map()
	if created["revision"] != float64(1) || created["created_by"] != s.member || created["eligible_for_g0"] != false || created["g0_approved"] != false {
		t.Fatalf("unexpected initial review: %v", created)
	}
	artifacts := candidateArtifacts()
	artifacts[0].Content = strings.Replace(artifacts[0].Content, "RepairOrder", "ChangedOrder", 1)
	files := make([]map[string]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		files = append(files, map[string]string{"name": artifact.Name, "content": artifact.Content})
	}
	input := map[string]any{"expected_revision": 1, "client_token": uuid.NewString(), "reason": "Correct the object name; dependent references still need repair.", "artifacts": files, "reviews": []any{}, "issues": []any{}}
	updated := testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201).Map()
	if updated["revision"] != float64(2) || updated["parent_revision"] != float64(1) || updated["eligible_for_g0"] != false || updated["created_by"] != s.member {
		t.Fatalf("revision history or validation lost: %v", updated)
	}
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201)
	input["client_token"] = uuid.NewString()
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(409)
	old := get("1")["candidate"].(map[string]any)
	if old["digest"] != created["digest"] || old["revision"] != float64(1) {
		t.Fatal("original candidate changed")
	}
	current := get("")["candidate"].(map[string]any)
	if current["digest"] != updated["digest"] || current["revision"] != float64(2) {
		t.Fatal("latest revision was not persisted")
	}
	var original service.OntologyExtraction
	testutil.Call(t, testHandler.GetOntologyExtraction, s.request("GET", "/", s.member, nil, "extractionId", extraction.ID)).Want(200).JSON(&original)
	if original.Artifacts[0].Content != candidateArtifacts()[0].Content {
		t.Fatal("review overwrote extraction artifacts")
	}
}

func reviewedCandidateInput(candidate service.OntologyCandidate) service.OntologyCandidateRevisionInput {
	input := service.OntologyCandidateRevisionInput{ExpectedRevision: candidate.Revision, ClientToken: uuid.NewString(), Reason: "Reviewed against the fixed repair procedure.", Reviews: []service.OntologyCandidateReview{}, Issues: []service.OntologyCandidateIssue{}}
	for _, file := range candidate.Artifacts {
		input.Artifacts = append(input.Artifacts, service.OntologyCandidateFile{Name: file.Name, Content: file.Content})
	}
	source := candidate.Sources[0]
	evidence := source.MaterialID + "@1#" + source.SHA256
	for _, element := range candidate.Elements {
		input.Reviews = append(input.Reviews, service.OntologyCandidateReview{ElementID: element.ID, ElementDigest: element.Digest, Reviewed: true, Evidence: []string{evidence}, DecisionIDs: []string{}, Reason: "The registered repair procedure supports this definition."})
	}
	return input
}

func TestOntologyCandidateCannotEraseAnUnresolvedConflictToGainEligibility(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	var initial service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
	input := reviewedCandidateInput(initial)
	input.Issues = []service.OntologyCandidateIssue{{ID: "owner-conflict", Kind: "conflict", State: "open", Description: "Two source statements disagree on ownership."}}
	var blocked service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201).JSON(&blocked)
	if blocked.EligibleForG0 {
		t.Fatal("an unresolved conflict became eligible")
	}
	input = reviewedCandidateInput(blocked)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(400)
	input.Issues = blocked.Issues
	input.Issues[0].State = "resolved"
	input.Issues[0].Resolution = "The domain owner confirmed that the current procedure governs assignment."
	var resolved service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201).JSON(&resolved)
	if !resolved.EligibleForG0 || resolved.ValidationState != "valid" || resolved.G0Approved || resolved.Published || resolved.ExecutionEnabled {
		t.Fatalf("review and publication authority confused: %+v", resolved)
	}
}

func TestOntologyCandidateValidationBlocksInvalidChanges(t *testing.T) {
	changeFile := func(input *service.OntologyCandidateRevisionInput, name, old, replacement string) {
		for i := range input.Artifacts {
			if input.Artifacts[i].Name == name {
				input.Artifacts[i].Content = strings.Replace(input.Artifacts[i].Content, old, replacement, 1)
				return
			}
		}
		t.Fatalf("missing fixture file %s", name)
	}
	cases := []struct {
		name, code string
		change     func(*service.OntologyCandidateRevisionInput)
	}{
		{"missing object reference", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m2-behavior-model.yaml", "object: RepairOrder", "object: MissingOrder")
		}},
		{"wrong reference kind", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m2-behavior-model.yaml", "rules: [OwnerRequired]", "rules: [assign_owner]")
		}},
		{"invalid nested schema", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "type: string", "type: []")
		}},
		{"changed reviewed content", "review_stale", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "cn_name: Repair order", "cn_name: Revised order")
		}},
		{"unregistered evidence", "invalid_evidence", func(input *service.OntologyCandidateRevisionInput) {
			input.Reviews[0].Evidence = []string{uuid.NewString() + "@1#" + strings.Repeat("a", 64)}
		}},
		{"missing evidence", "evidence_missing", func(input *service.OntologyCandidateRevisionInput) { input.Reviews[0].Evidence = nil }},
		{"unknown clarification", "invalid_evidence", func(input *service.OntologyCandidateRevisionInput) {
			input.Reviews[0].DecisionIDs = []string{"forged-card@1"}
		}},
		{"missing review", "review_required", func(input *service.OntologyCandidateRevisionInput) { input.Reviews = input.Reviews[1:] }},
		{"manifest approval claim", "authority_claim", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "manifest.json", `"human_approval":false`, `"human_approval":true`)
		}},
		{"flow target missing", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m6-flow-model.yaml", "next: Assign", "next: MissingActivity")
		}},
		{"duplicate YAML key", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "model_type: object", "model_type: object\nmodel_type: object")
		}},
		{"YAML alias", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "aggregates:", "alias: &a [a]\ncopy: *a\naggregates:")
		}},
		{"required table object", "invalid_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "io-model.yaml", "object: RepairOrder", "object: null")
		}},
		{"required behavior type", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m2-behavior-model.yaml", "type: 命令", "type: null")
		}},
		{"required rule message", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m3-rule-model.yaml", "message: Owner is required", "message: []")
		}},
		{"invalid file header", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "framework: v6", "framework: []")
		}},
		{"invalid attribute enum", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "type: string", "type: enum, enum: not_an_array")
		}},
		{"invalid behavior return shape", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m2-behavior-model.yaml", "object: RepairOrder", "object: RepairOrder, returns: {invalid: shape}")
		}},
		{"tool name collision", "duplicate_name", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "io-model.yaml", "queries: []", "queries: [{name: assign_owner, object: RepairOrder}]")
		}},
		{"event payload reference", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "me-event-model.yaml", "subscribers: []", "subscribers: [], payload: [{name: owner, from: MissingBehavior}]")
		}},
		{"event subscriber has wrong kind", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "me-event-model.yaml", "subscribers: []", "subscribers: [assign_owner]")
		}},
		{"query references", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "io-model.yaml", "queries: []", "queries: [{name: OpenOrders, object: RepairOrder, behavior: MissingBehavior}]")
		}},
		{"contract query reference", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "io-model.yaml", "contracts: []", "contracts: [{name: ReadOrders, operations: [{query: MissingQuery}]}]")
		}},
		{"flow branch reference", "missing_reference", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m6-flow-model.yaml", "use_case: AssignRepair", "use_case: AssignRepair, branches: [{to: MissingScene}]")
		}},
		{"multiple YAML documents", "invalid_schema", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "m1-object-model.yaml", "model_type: object", "---\nmodel_type: object\n---\nmodel_type: object")
		}},
		{"duplicate manifest key", "invalid_manifest", func(input *service.OntologyCandidateRevisionInput) {
			changeFile(input, "manifest.json", `"human_approval":false`, `"human_approval":true,"human_approval":false`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, extraction := newOntologyCandidateTestScope(t)
			var initial service.OntologyCandidate
			testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
			input := reviewedCandidateInput(initial)
			tc.change(&input)
			var blocked service.OntologyCandidate
			testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201).JSON(&blocked)
			found := false
			for _, finding := range blocked.Findings {
				if finding.Code == tc.code {
					found = true
				}
			}
			if !found || blocked.EligibleForG0 || blocked.G0Approved || blocked.Published || blocked.ExecutionEnabled {
				t.Fatalf("expected %s to block eligibility, got eligible=%v findings=%v", tc.code, blocked.EligibleForG0, blocked.Findings)
			}
		})
	}
}

func TestOntologyCandidateRechecksSourceAccessAndRejectsForgedAuthority(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	var initial service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetOntologyCandidate, other.request("GET", "/", other.member, nil, "extractionId", extraction.ID)).Want(404)
	for _, source := range []string{"task_token", "cloud_pat"} {
		request := s.request("GET", "/", s.owner, nil, "extractionId", extraction.ID)
		request.Header.Set("X-Actor-Source", source)
		testutil.Call(t, testHandler.GetOntologyCandidate, request).Want(403)
		request = s.request("POST", "/", s.owner, map[string]any{}, "extractionId", extraction.ID)
		request.Header.Set("X-Actor-Source", source)
		testutil.Call(t, testHandler.CreateOntologyCandidate, request).Want(403)
	}
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, map[string]any{"created_by": s.owner, "published": true}, "extractionId", extraction.ID)).Want(400)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, input, "materialId", initial.Sources[0].MaterialID)).Want(200)
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.member, nil, "extractionId", extraction.ID)).Want(404)
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.member, nil, "extractionId", extraction.ID, "revision", "1")).Want(404)
	testutil.Call(t, testHandler.ListOntologyCandidateRevisions, s.request("GET", "/", s.member, nil, "extractionId", extraction.ID)).Want(404)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, reviewedCandidateInput(initial), "extractionId", extraction.ID)).Want(404)
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.owner, nil, "extractionId", extraction.ID)).Want(200)
}

func TestOntologyCandidateConcurrentRevisionsAndHistory(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	var initial service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		input := reviewedCandidateInput(initial)
		request := s.request("POST", "/", s.member, input, "extractionId", extraction.ID)
		wg.Add(1)
		go func() {
			defer wg.Done()
			recorder := httptest.NewRecorder()
			testHandler.ReviseOntologyCandidate(recorder, request)
			statuses <- recorder.Code
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}
	if counts[201] != 1 || counts[409] != 1 {
		t.Fatalf("concurrent edits were not fenced: %v", counts)
	}
	var page service.OntologyCandidateHistory
	testutil.Call(t, testHandler.ListOntologyCandidateRevisions, s.request("GET", "/?limit=1", s.member, nil, "extractionId", extraction.ID)).Want(200).JSON(&page)
	if len(page.Items) != 1 || page.Items[0].Revision != 2 || page.NextBefore != 2 {
		t.Fatalf("incorrect first history page: %+v", page)
	}
	testutil.Call(t, testHandler.ListOntologyCandidateRevisions, s.request("GET", "/?limit=1&before=2", s.member, nil, "extractionId", extraction.ID)).Want(200).JSON(&page)
	if len(page.Items) != 1 || page.Items[0].Revision != 1 || page.NextBefore != 0 || page.Items[0].CreatedBy != s.member {
		t.Fatalf("original history lost: %+v", page)
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?before=no", "?limit=1&limit=2", "?unknown=1"} {
		testutil.Call(t, testHandler.ListOntologyCandidateRevisions, s.request("GET", "/"+query, s.member, nil, "extractionId", extraction.ID)).Want(400)
	}
}

func TestOntologyCandidateOnlyLatestReviewedRevisionCanProceedToG0(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	var initial, reviewed, changed service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, reviewedCandidateInput(initial), "extractionId", extraction.ID)).Want(201).JSON(&reviewed)
	if !reviewed.EligibleForG0 {
		t.Fatalf("fixture was not fully reviewed: %v", reviewed.Findings)
	}
	input := reviewedCandidateInput(reviewed)
	input.Reviews[0].Reviewed = false
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, input, "extractionId", extraction.ID)).Want(201).JSON(&changed)
	var history struct {
		Candidate service.OntologyCandidate `json:"candidate"`
	}
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.member, nil, "extractionId", extraction.ID, "revision", "2")).Want(200).JSON(&history)
	if history.Candidate.Digest != reviewed.Digest || history.Candidate.LatestRevision != 3 || history.Candidate.EligibleForG0 {
		t.Fatal("a superseded review retained eligibility for a new approval")
	}
}

func TestOntologyCandidateWorkspaceDeletionCleansRevisionHistory(t *testing.T) {
	s, extraction := newOntologyCandidateTestScope(t)
	var candidate service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.member, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&candidate)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.member, reviewedCandidateInput(candidate), "extractionId", extraction.ID)).Want(201)
	testutil.Call(t, testHandler.DeleteWorkspace, s.request("DELETE", "/", s.owner, nil)).Want(204)
	var count int
	dbfx.QueryRow(t, `SELECT count(*) FROM ontology_candidate_revision WHERE workspace_id=$1`, s.ws).Scan(&count)
	if count != 0 {
		t.Fatalf("workspace deletion left %d candidate revisions", count)
	}
}
