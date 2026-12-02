package main

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

// Business validation belongs in the handler suite. This test exercises the
// registered routes, real authentication middleware, and persisted API history.
func TestOntologyCandidateRoutesPersistReviewHistory(t *testing.T) {
	fx := testutil.New(testPool, testWorkspaceID, testUserID)
	base := "/api/workspaces/" + testWorkspaceID + "/ontology"
	resp := authRequest(t, http.MethodPost, base+"/materials", map[string]any{"name": "Review routing fixture", "material_type": "procedure", "original_source": "Synthetic test procedure", "source_version": "1", "code_nature": "not_code", "access_scope": "workspace", "content": "The owner assigns repair orders."})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("source: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var material struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	readJSON(t, resp, &material)
	fx.Cleanup(t, `DELETE FROM ontology_source_material WHERE workspace_id=$1 AND id=$2`, testWorkspaceID, material.Material.ID)
	fx.Cleanup(t, `DELETE FROM ontology_source_material_revision WHERE workspace_id=$1 AND material_id=$2`, testWorkspaceID, material.Material.ID)
	resp = authRequest(t, http.MethodPost, base+"/extractions", map[string]any{"client_token": uuid.NewString(), "sources": []map[string]any{{"material_id": material.Material.ID, "revision": 1}}})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("extraction: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var extraction service.OntologyExtraction
	readJSON(t, resp, &extraction)
	fx.Cleanup(t, `DELETE FROM ontology_extraction WHERE workspace_id=$1 AND id=$2`, testWorkspaceID, extraction.ID)
	fx.Cleanup(t, `DELETE FROM ontology_candidate_revision WHERE workspace_id=$1 AND extraction_id=$2`, testWorkspaceID, extraction.ID)
	raw, err := os.ReadFile("../../internal/service/testdata/ontology_candidate_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Artifacts []nuwa.ExtractionArtifact `json:"artifacts"`
	}
	if err = json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(map[string]any{"document": service.OntologyExtractionDocument{ExtractionReport: nuwa.ExtractionReport{State: "candidate_ready", EngineVersion: "0.9.8.4", Metamodel: "nuwa-six-model-v1", Artifacts: corpus.Artifacts}}})
	if err != nil {
		t.Fatal(err)
	}
	// Seed an explicit construction fixture; this is not a native-build acceptance test.
	fx.Exec(t, `UPDATE ontology_extraction SET state='candidate_ready',document=$3,operation='' WHERE workspace_id=$1 AND id=$2`, testWorkspaceID, extraction.ID, document)
	path := base + "/extractions/" + extraction.ID + "/candidate"
	resp = authRequest(t, http.MethodGet, path, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get before import: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var envelope struct {
		Candidate *service.OntologyCandidate `json:"candidate"`
	}
	readJSON(t, resp, &envelope)
	if envelope.Candidate != nil {
		t.Fatal("GET imported the candidate")
	}
	resp = authRequest(t, http.MethodPost, path, map[string]any{})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("import: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var initial service.OntologyCandidate
	readJSON(t, resp, &initial)
	input := service.OntologyCandidateRevisionInput{ExpectedRevision: 1, ClientToken: uuid.NewString(), Reason: "Record an unresolved source conflict.", Issues: []service.OntologyCandidateIssue{{ID: "owner-conflict", Kind: "conflict", State: "open", Description: "Ownership needs clarification."}}}
	for _, artifact := range initial.Artifacts {
		input.Artifacts = append(input.Artifacts, service.OntologyCandidateFile{Name: artifact.Name, Content: artifact.Content})
	}
	resp = authRequest(t, http.MethodPost, path+"/revisions", input)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("revise: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var updated service.OntologyCandidate
	readJSON(t, resp, &updated)
	if updated.Revision != 2 || updated.CreatedBy != testUserID || updated.EligibleForG0 || updated.G0Approved || updated.Published || updated.ExecutionEnabled {
		t.Fatalf("revision/authority: %+v", updated)
	}
	for _, suffix := range []string{"", "/revisions/1"} {
		resp = authRequest(t, http.MethodGet, path+suffix, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s: %d %s", suffix, resp.StatusCode, respBody(t, resp))
		}
		readJSON(t, resp, &envelope)
		if envelope.Candidate == nil || envelope.Candidate.LatestRevision != 2 {
			t.Fatalf("missing current history: %+v", envelope.Candidate)
		}
		if suffix != "" && envelope.Candidate.Digest != initial.Digest {
			t.Fatal("original changed")
		}
	}
	resp = authRequest(t, http.MethodGet, path+"/revisions?limit=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var page service.OntologyCandidateHistory
	readJSON(t, resp, &page)
	if len(page.Items) != 1 || page.Items[0].Revision != 2 || page.NextBefore != 2 {
		t.Fatalf("history: %+v", page)
	}
	// Continue through the actual registered G0 routes and authentication middleware.
	for _, table := range []string{"stage_review_event", "stage_review", "stage_review_policy", "ontology_publication"} {
		fx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", testWorkspaceID)
	}
	updated.Issues[0].State = "resolved"
	updated.Issues[0].Resolution = "Confirmed the synthetic domain owner."
	reviewed := service.OntologyCandidateRevisionInput{ExpectedRevision: updated.Revision, ClientToken: uuid.NewString(), Reason: "Review the native construction fixture.", Issues: updated.Issues, Reviews: []service.OntologyCandidateReview{}}
	for _, artifact := range updated.Artifacts {
		reviewed.Artifacts = append(reviewed.Artifacts, service.OntologyCandidateFile{Name: artifact.Name, Content: artifact.Content})
	}

	for index := range reviewed.Artifacts {
		if reviewed.Artifacts[index].Name == "manifest.json" {
			var manifest map[string]any
			if err := json.Unmarshal([]byte(reviewed.Artifacts[index].Content), &manifest); err != nil {
				t.Fatal(err)
			}
			metadata, ok := manifest["multica_extraction"].(map[string]any)
			if !ok {
				t.Fatal("missing fixture extraction metadata")
			}
			metadata["id"] = extraction.ID
			metadata["build_id"] = extraction.BuildID
			metadata["input_digest"] = extraction.InputDigest
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			reviewed.Artifacts[index].Content = string(raw)
		}
	}
	for _, element := range updated.Elements {
		reviewed.Reviews = append(reviewed.Reviews, service.OntologyCandidateReview{ElementID: element.ID, ElementDigest: element.Digest, Reviewed: true, Evidence: []string{material.Material.ID + "@1#" + material.Material.SHA256}, DecisionIDs: []string{}, Reason: "Checked the fixed synthetic source."})
	}
	resp = authRequest(t, http.MethodPost, path+"/revisions", reviewed)
	if resp.StatusCode != 201 {
		t.Fatalf("ready revision: %d %s", resp.StatusCode, respBody(t, resp))
	}
	readJSON(t, resp, &updated)
	if !updated.EligibleForG0 {
		t.Fatalf("fixture not ready for G0: %+v", updated.Findings)
	}
	policyPath := "/api/workspaces/" + testWorkspaceID + "/stage-review-policies"
	resp = authRequest(t, http.MethodPut, policyPath+"/G0", map[string]any{"expected_revision": 0, "reviewer_ids": []string{testUserID}})
	if resp.StatusCode != 200 {
		t.Fatalf("G0 policy: %d %s", resp.StatusCode, respBody(t, resp))
	}
	_ = resp.Body.Close()
	publicationPath := base + "/extractions/" + extraction.ID
	resp = authRequest(t, http.MethodPost, publicationPath+"/publication-reviews", map[string]any{"expected_revision": updated.Revision, "candidate_digest": updated.Digest, "base_version": 0, "client_token": uuid.NewString()})
	if resp.StatusCode != 201 {
		t.Fatalf("request G0: %d %s", resp.StatusCode, respBody(t, resp))
	}
	var review service.OntologyPublicationReview
	readJSON(t, resp, &review)
	resp = authRequest(t, http.MethodPost, publicationPath+"/publication-reviews/"+review.ID+"/decision", map[string]any{"action": "approve", "content_digest": review.ContentDigest, "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed exact synthetic definitions and capability limits.", "confirmed": true})
	if resp.StatusCode != 200 {
		t.Fatalf("decide G0: %d %s", resp.StatusCode, respBody(t, resp))
	}
	readJSON(t, resp, &review)
	if review.Events[len(review.Events)-1].ActorID != testUserID || review.State != "approved" {
		t.Fatal("G0 did not use authenticated human identity")
	}
	for _, suffix := range []string{"/publication-reviews", "/versions", "/versions/1"} {
		resp = authRequest(t, http.MethodGet, publicationPath+suffix, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("publication route %s: %d %s", suffix, resp.StatusCode, respBody(t, resp))
		}
		_ = resp.Body.Close()
	}
	resp = authRequest(t, http.MethodGet, base+"/publications", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("publication library: %d %s", resp.StatusCode, respBody(t, resp))
	}
	_ = resp.Body.Close()

	// Continue through role binding routes using the same approved version.
	runtime := fx.Runtime(t, "Role routing fixture")
	agent := fx.Agent(t, "Existing role member", runtime)
	squad := fx.Squad(t, "Role routing squad", agent)
	fx.Cleanup(t, "DELETE FROM ontology_role_binding WHERE workspace_id=$1 AND squad_id=$2", testWorkspaceID, squad)
	bindingInput := service.OntologyRoleBindingInput{SquadID: squad, AgentID: agent, ExtractionID: extraction.ID, Version: 1, ContentDigest: review.ContentDigest, Role: "Data preparation", ElementIDs: []string{updated.Elements[0].ID}, Modules: []service.OntologyRoleModule{}, State: "active", ClientToken: uuid.NewString()}
	for _, call := range []struct {
		method, path string
		body         any
		status       int
	}{
		{http.MethodPost, base + "/role-bindings/preview", bindingInput, 200},
		{http.MethodPut, base + "/role-bindings", bindingInput, 201},
		{http.MethodGet, base + "/role-bindings", nil, 200},
		{http.MethodGet, base + "/role-consumer", nil, 403},
		{http.MethodPost, base + "/behavior-operations", map[string]any{}, 403},
		{http.MethodGet, base + "/behavior-operations/" + uuid.NewString(), nil, 403},
	} {
		resp = authRequest(t, call.method, call.path, call.body)
		if resp.StatusCode != call.status {
			t.Fatalf("role route %s %s: %d %s", call.method, call.path, resp.StatusCode, respBody(t, resp))
		}
		_ = resp.Body.Close()
	}
}
