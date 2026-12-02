package handler

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func publicationScope(t *testing.T) (ontologyMaterialTestScope, service.OntologyCandidate) {
	t.Helper()
	s, extraction := newOntologyCandidateTestScope(t)
	for _, table := range []string{"stage_review_policy", "stage_review", "stage_review_event", "ontology_publication"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	var initial, ready service.OntologyCandidate
	testutil.Call(t, testHandler.CreateOntologyCandidate, s.request("POST", "/", s.owner, map[string]any{}, "extractionId", extraction.ID)).Want(201).JSON(&initial)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(initial), "extractionId", extraction.ID)).Want(201).JSON(&ready)
	return s, ready
}

func TestOntologyPublicationRequiresExactG0AndKeepsImmutableHistory(t *testing.T) {
	s, candidate := publicationScope(t)
	policy := map[string]any{"expected_revision": 0, "reviewer_ids": []string{s.owner}}
	testutil.Call(t, testHandler.SetStageReviewPolicy, s.request("PUT", "/", s.member, policy, "checkpoint", "G0")).Want(403)
	testutil.Call(t, testHandler.SetStageReviewPolicy, s.request("PUT", "/", s.owner, policy, "checkpoint", "G0")).Want(200)
	input := map[string]any{"expected_revision": candidate.Revision, "candidate_digest": candidate.Digest, "base_version": 0, "client_token": uuid.NewString()}
	var review service.OntologyPublicationReview
	testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, input, "extractionId", candidate.ExtractionID)).Want(201).JSON(&review)
	if review.State != "pending" || review.ContentDigest == "" || len(review.Changes) == 0 {
		t.Fatalf("missing exact review basis: %+v", review)
	}
	decision := map[string]any{"action": "approve", "content_digest": review.ContentDigest, "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed definitions, impact and unimplemented behavior.", "confirmed": true}
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.member, decision, "extractionId", candidate.ExtractionID, "reviewId", review.ID)).Want(403)
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.owner, decision, "extractionId", candidate.ExtractionID, "reviewId", review.ID)).Want(200)
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.owner, decision, "extractionId", candidate.ExtractionID, "reviewId", review.ID)).Want(200)
	page := testutil.Call(t, testHandler.ListOntologyPublications, s.request("GET", "/", s.member, nil, "extractionId", candidate.ExtractionID)).Want(200).Map()
	items := page["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("duplicate publication: %v", page)
	}
	first := items[0].(map[string]any)
	if first["version"] != float64(1) || first["candidate_digest"] != candidate.Digest || first["execution_enabled"] != false {
		t.Fatalf("incorrect publication: %v", first)
	}
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(candidate), "extractionId", candidate.ExtractionID)).Want(201)
	fixed := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", candidate.ExtractionID, "version", "1")).Want(200).Map()
	if fixed["candidate_digest"] != candidate.Digest || fixed["valid"] != true {
		t.Fatalf("editing candidate altered fixed version: %v", fixed)
	}
}

func preparePublicationReview(t *testing.T, s ontologyMaterialTestScope, c service.OntologyCandidate) service.OntologyPublicationReview {
	t.Helper()
	var review service.OntologyPublicationReview
	testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, map[string]any{"expected_revision": c.Revision, "candidate_digest": c.Digest, "base_version": 0, "client_token": uuid.NewString()}, "extractionId", c.ExtractionID)).Want(201).JSON(&review)
	return review
}
func decidePublication(t *testing.T, s ontologyMaterialTestScope, c service.OntologyCandidate, review service.OntologyPublicationReview, action string, status int) service.OntologyPublicationReview {
	t.Helper()
	var out service.OntologyPublicationReview
	result := testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.owner, map[string]any{"action": action, "content_digest": review.ContentDigest, "expected_event": review.Events[len(review.Events)-1].Sequence, "client_token": uuid.NewString(), "reason": "Checked fixed definitions and impact.", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)).Want(status)
	if status == 200 {
		result.JSON(&out)
	}
	return out
}
func assignPublicationReviewer(t *testing.T, s ontologyMaterialTestScope, gate string, revision int, ids ...string) {
	t.Helper()
	testutil.Call(t, testHandler.SetStageReviewPolicy, s.request("PUT", "/", s.owner, map[string]any{"expected_revision": revision, "reviewer_ids": ids}, "checkpoint", gate)).Want(200)
}
func TestOntologyPublicationReviewOutcomesAndCurrentAuthority(t *testing.T) {
	for _, outcome := range []string{"return", "reject", "revoke", "expire", "content", "policy", "membership"} {
		t.Run(outcome, func(t *testing.T) {
			s, c := publicationScope(t)
			assignPublicationReviewer(t, s, "G0", 0, s.owner)
			review := preparePublicationReview(t, s, c)
			expected := ""
			switch outcome {
			case "return":
				decidePublication(t, s, c, review, "return", 200)
				expected = "returned"
			case "reject":
				decidePublication(t, s, c, review, "reject", 200)
				expected = "rejected"
			case "revoke":
				review = decidePublication(t, s, c, review, "approve", 200)
				decidePublication(t, s, c, review, "revoke", 200)
				expected = "revoked"
			case "expire":
				dbfx.Exec(t, "UPDATE stage_review SET expires_at=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2", s.ws, review.ID)
				expected = "expired"
			case "content":
				testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(c), "extractionId", c.ExtractionID)).Want(201)
				expected = "invalidated"
			case "policy":
				assignPublicationReviewer(t, s, "G0", 1, s.member)
				expected = "invalidated"
			case "membership":
				assignPublicationReviewer(t, s, "G0", 1, s.owner, s.member)
				review = preparePublicationReview(t, s, c)
				decidePublication(t, s, c, review, "approve", 200)
				assignPublicationReviewer(t, s, "G0", 2, s.member)
				expected = "invalidated"
			}
			page := testutil.Call(t, testHandler.ListOntologyPublicationReviews, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID)).Want(200).Map()
			record := page["items"].([]any)[0].(map[string]any)
			if record["state"] != expected || len(record["events"].([]any)) < 2 {
				t.Fatalf("lost outcome/history: %v", record)
			}
			decidePublication(t, s, c, review, "approve", map[bool]int{true: 403, false: 409}[outcome == "policy" || outcome == "membership"])
			versions := testutil.Call(t, testHandler.ListOntologyPublications, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID)).Want(200).Map()
			for _, item := range versions["items"].([]any) {
				if item.(map[string]any)["valid"] != false {
					t.Fatal("terminal approval still usable")
				}
			}
		})
	}
}
func TestOntologyPublicationPoliciesAllGatesAndMachineIsolation(t *testing.T) {
	s, c := publicationScope(t)
	review := preparePublicationReview(t, s, c)
	if !review.WaitingForReviewer || review.CanDecide {
		t.Fatal("missing reviewer implicitly approved")
	}
	decidePublication(t, s, c, review, "approve", 403)
	for _, gate := range []string{"G0", "G1", "G2", "G3", "G4", "G5"} {
		assignPublicationReviewer(t, s, gate, 0, s.member)
		req := s.request("PUT", "/", s.owner, map[string]any{"expected_revision": 1, "reviewer_ids": []string{s.owner}}, "checkpoint", gate)
		req.Header.Set("X-Actor-Source", "task_token")
		testutil.Call(t, testHandler.SetStageReviewPolicy, req).Want(403)
		assignPublicationReviewer(t, s, gate, 1, s.member, s.owner)
	}
	items := testutil.Call(t, testHandler.GetStageReviewPolicies, s.request("GET", "/", s.member, nil)).Want(200).Map()["items"].([]any)
	if len(items) != 6 {
		t.Fatal("not all checkpoints configurable")
	}
	for _, item := range items {
		if len(item.(map[string]any)["eligible_ids"].([]any)) != 2 {
			t.Fatal("eligible member cannot cover multiple checkpoints")
		}
	}
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.SetStageReviewPolicy, s.request("PUT", "/", s.owner, map[string]any{"expected_revision": 2, "reviewer_ids": []string{other.owner}}, "checkpoint", "G0")).Want(404)
}

func TestOntologyPublicationSharingNeverGrantsMaterialsOrReviewAuthority(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	source := c.Sources[0]
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, input, "materialId", source.MaterialID)).Want(200)
	review := preparePublicationReview(t, s, c)
	decidePublication(t, s, c, review, "approve", 200)
	testutil.Call(t, testHandler.GetOntologyCandidate, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID)).Want(404)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/", s.member, nil, "materialId", source.MaterialID, "revision", "1")).Want(404)
	library := testutil.Call(t, testHandler.ListOntologyPublicationLibrary, s.request("GET", "/", s.member, nil)).Want(200).Map()
	if len(library["items"].([]any)) != 1 {
		t.Fatal("definition sharing incorrectly inherited raw-source ACL")
	}
	fixed := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).Map()
	encoded, _ := json.Marshal(fixed)
	if strings.Contains(string(encoded), "Assign an owner when a repair order opens.") || strings.Contains(string(encoded), "source_snapshots") || strings.Contains(string(encoded), "decisions") {
		t.Fatal("publication leaked private source material or clarification")
	}
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetOntologyPublication, other.request("GET", "/", other.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(404)
	req := s.request("POST", "/", s.owner, map[string]any{"action": "revoke", "content_digest": review.ContentDigest, "expected_event": 2, "client_token": uuid.NewString(), "reason": "revoke", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)
	req.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.DecideOntologyPublication, req).Want(403)
}
func TestOntologyPublicationConcurrentDecisionsPublishOnce(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := preparePublicationReview(t, s, c)
	var wait sync.WaitGroup
	statuses := make(chan int, 2)
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			req := s.request("POST", "/", s.owner, map[string]any{"action": "approve", "content_digest": review.ContentDigest, "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)
			rec := httptest.NewRecorder()
			testHandler.DecideOntologyPublication(rec, req)
			statuses <- rec.Code
		}()
	}
	wait.Wait()
	close(statuses)
	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("concurrent decisions: %v", counts)
	}
	versions := testutil.Call(t, testHandler.ListOntologyPublications, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID)).Want(200).Map()
	if len(versions["items"].([]any)) != 1 {
		t.Fatal("multiple versions for a single G0 decision")
	}
}

func TestOntologyPublicationSourceRevocationInvalidatesApprovalButPreservesSnapshot(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.member)
	review := preparePublicationReview(t, s, c)
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.member, map[string]any{"action": "approve", "content_digest": review.ContentDigest, "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed source as a workspace member.", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)).Want(200)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, input, "materialId", c.Sources[0].MaterialID)).Want(200)
	fixed := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).Map()
	if fixed["valid"] != false || fixed["review_state"] != "invalidated" || fixed["candidate_digest"] != c.Digest {
		t.Fatalf("source revocation lost authorization or immutable history: %v", fixed)
	}
}
func TestOntologyPublicationRejectsChangedDigestAndBlockingValidation(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := preparePublicationReview(t, s, c)
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.owner, map[string]any{"action": "approve", "content_digest": strings.Repeat("0", 64), "expected_event": 1, "client_token": uuid.NewString(), "reason": "Forged digest", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)).Want(400)
	changed := reviewedCandidateInput(c)
	changed.Reviews = nil
	var blocked service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, changed, "extractionId", c.ExtractionID)).Want(201).JSON(&blocked)
	testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, map[string]any{"expected_revision": blocked.Revision, "candidate_digest": blocked.Digest, "base_version": 0, "client_token": uuid.NewString()}, "extractionId", c.ExtractionID)).Want(409)
	decidePublication(t, s, c, review, "approve", 409)
}

func TestOntologyPublicationWaitsWhenAssignedReviewersCannotInspectEvidence(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.member)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/", s.owner, input, "materialId", c.Sources[0].MaterialID)).Want(200)
	review := preparePublicationReview(t, s, c)
	if !review.WaitingForReviewer || review.CanDecide {
		t.Fatal("assignment without source permission incorrectly counted as an eligible reviewer")
	}
}

func TestOntologyPublicationNewRevisionsPublishNewVersionsWithDifferences(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.owner)
	review := preparePublicationReview(t, s, c)
	decidePublication(t, s, c, review, "approve", 200)
	input := reviewedCandidateInput(c)
	for i := range input.Artifacts {
		if input.Artifacts[i].Name == "m1-object-model.yaml" {
			input.Artifacts[i].Content = strings.Replace(input.Artifacts[i].Content, "cn_name: Repair order", "cn_name: Repair request", 1)
		}
	}
	var draft, ready service.OntologyCandidate
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, input, "extractionId", c.ExtractionID)).Want(201).JSON(&draft)
	testutil.Call(t, testHandler.ReviseOntologyCandidate, s.request("POST", "/", s.owner, reviewedCandidateInput(draft), "extractionId", c.ExtractionID)).Want(201).JSON(&ready)
	var next service.OntologyPublicationReview
	testutil.Call(t, testHandler.RequestOntologyPublication, s.request("POST", "/", s.owner, map[string]any{"expected_revision": ready.Revision, "candidate_digest": ready.Digest, "base_version": 1, "client_token": uuid.NewString()}, "extractionId", c.ExtractionID)).Want(201).JSON(&next)
	if len(next.Changes) != 1 || next.Changes[0].Kind != "changed" || next.Changes[0].Before == nil || next.Changes[0].After == nil || next.Changes[0].Before.Label == next.Changes[0].After.Label {
		t.Fatalf("missing semantic difference: %+v", next.Changes)
	}
	decidePublication(t, s, ready, next, "approve", 200)
	fixed := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).Map()
	updated := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID, "version", "2")).Want(200).Map()
	if fixed["candidate_digest"] != c.Digest || updated["candidate_digest"] != ready.Digest || updated["base_version"] != float64(1) {
		t.Fatal("revision overwrote fixed publication")
	}
}
func TestOntologyPublicationReviewHistoryCursorPreservesTimestampTies(t *testing.T) {
	s, c := publicationScope(t)
	for range 26 {
		preparePublicationReview(t, s, c)
	}
	dbfx.Exec(t, "UPDATE stage_review SET created_at='2026-12-02T00:00:00Z' WHERE workspace_id=$1", s.ws)
	dbfx.Exec(t, "UPDATE stage_review_event SET created_at='2026-12-02T00:00:00Z' WHERE workspace_id=$1", s.ws)
	first := testutil.Call(t, testHandler.ListOntologyPublicationReviews, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID)).Want(200).Map()
	cursor := first["next_before"].(string)
	if cursor == "" || len(first["items"].([]any)) != 25 {
		t.Fatal("missing bounded history cursor")
	}
	last := testutil.Call(t, testHandler.ListOntologyPublicationReviews, s.request("GET", "/?before="+url.QueryEscape(cursor), s.owner, nil, "extractionId", c.ExtractionID)).Want(200).Map()
	if len(last["items"].([]any)) != 1 || last["next_before"] != "" {
		t.Fatalf("timestamp ties skipped history: %v", last)
	}
}

func TestOntologyPublicationRemovedHumanCannotRetainAuthority(t *testing.T) {
	s, c := publicationScope(t)
	assignPublicationReviewer(t, s, "G0", 0, s.member)
	review := preparePublicationReview(t, s, c)
	testutil.Call(t, testHandler.DecideOntologyPublication, s.request("POST", "/", s.member, map[string]any{"action": "approve", "content_digest": review.ContentDigest, "expected_event": 1, "client_token": uuid.NewString(), "reason": "Reviewed by the assigned workspace member.", "confirmed": true}, "extractionId", c.ExtractionID, "reviewId", review.ID)).Want(200)
	var members []MemberResponse
	testutil.Call(t, testHandler.ListMembers, s.request("GET", "/", s.owner, nil)).Want(200).JSON(&members)
	memberID := ""
	for _, member := range members {
		if member.UserID == s.member {
			memberID = member.ID
		}
	}
	if memberID == "" {
		t.Fatal("missing assigned member")
	}
	testutil.Call(t, testHandler.DeleteMember, s.request("DELETE", "/", s.owner, nil, "memberId", memberID)).Want(204)
	fixed := testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.owner, nil, "extractionId", c.ExtractionID, "version", "1")).Want(200).Map()
	if fixed["valid"] != false || fixed["review_state"] != "invalidated" {
		t.Fatal("removed human retained approval authority")
	}
	testutil.Call(t, testHandler.GetOntologyPublication, s.request("GET", "/", s.member, nil, "extractionId", c.ExtractionID, "version", "1")).Want(404)
}
