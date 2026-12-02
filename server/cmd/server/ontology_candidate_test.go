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
}
