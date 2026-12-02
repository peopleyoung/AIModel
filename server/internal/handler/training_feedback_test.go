package handler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func testTrainingFeedback(t *testing.T, scope, other ontologyMaterialTestScope, process, deployment string) {
	t.Helper()
	dbfx.Cleanup(t, "DELETE FROM training_feedback_revision WHERE workspace_id=$1", scope.ws)
	params := []string{"processId", process, "deploymentId", deployment}
	createMaterial := func(access, content string) *service.TrainingFeedbackMaterial {
		t.Helper()
		input := ontologyMaterialInput()
		input["access_scope"], input["content"] = access, content
		var out struct {
			Material service.OntologySourceMaterial
		}
		testutil.Call(t, testHandler.CreateOntologySourceMaterial, scope.request("POST", "/", scope.owner, input)).Want(201).JSON(&out)
		return &service.TrainingFeedbackMaterial{ID: out.Material.ID, Revision: out.Material.LatestRevision}
	}
	write := func(actor, id string, input service.TrainingFeedbackInput, want int) service.TrainingFeedback {
		t.Helper()
		var out service.TrainingFeedback
		req := scope.request("POST", "/", actor, input, append(params, "feedbackId", id)...)
		res := testutil.Call(t, testHandler.TrainingDeploymentFeedback, req).Want(want)
		if want == 201 {
			res.JSON(&out)
		}
		return out
	}
	write(scope.member, "", service.TrainingFeedbackInput{Action: "record", Kind: "opinion",
		ClientToken: uuid.NewString(), Summary: "Example accidentally included PASSWORD=synthetic-only"}, 400)
	sample := service.TrainingFeedbackInput{Action: "record", Kind: "sample", ClientToken: uuid.NewString(), Summary: "Inspect the false positive from production",
		Material: createMaterial("workspace", "synthetic image production.bin")}
	record := write(scope.member, "", sample, 201)
	if record.State != "recorded" || record.Basis.ModelVersionID == "" || record.Basis.DatasetDigest == "" || record.Basis.AcceptanceID == "" {
		t.Fatalf("sample lost its fixed training lineage: %+v", record)
	}
	private := sample
	private.ClientToken, private.Material = uuid.NewString(), createMaterial("maintainers", "restricted production sample")
	write(scope.member, "", private, 404)
	privateRecord := write(scope.owner, "", private, 201)
	testutil.Call(t, testHandler.TrainingDeploymentFeedback, scope.request("GET", "/", scope.member, nil, append(params, "feedbackId", privateRecord.ID)...)).Want(404)
	testutil.Call(t, testHandler.TrainingDeploymentFeedback, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	drift := service.TrainingFeedbackInput{Action: "record", Kind: "verified_fact", SignalID: "drift-alert",
		ClientToken: uuid.NewString(), Summary: "Claim unsupported quality conclusion"}
	write(scope.owner, "", drift, 409)
	drift.Kind, drift.ClientToken = "signal", uuid.NewString()
	if signal := write(scope.owner, "", drift, 201); signal.SignalID != "drift-alert" || signal.State != "recorded" {
		t.Fatalf("signal provenance was lost: %+v", signal)
	}
	proposal := service.TrainingFeedbackIterationInput{ClientToken: uuid.NewString(), ExpectedDigest: record.ContentDigest,
		Name: "Tune production false positives", Rationale: "Add a reviewed false positive to training", Areas: []string{"data"}}
	propose := func(want int) service.TrainingIteration {
		t.Helper()
		var out service.TrainingIteration
		res := testutil.Call(t, testHandler.ProposeTrainingFeedbackIteration, scope.request("POST", "/", scope.owner, proposal,
			append(params, "feedbackId", record.ID)...)).Want(want)
		if want == 201 {
			res.JSON(&out)
		}
		return out
	}
	propose(409)
	manifest := reviewedDatasetManifest()
	manifest.Samples = append(manifest.Samples, service.DatasetSample{Path: "production.bin", State: "negative", Split: "test", Annotations: []service.DatasetAnnotation{}})
	bad := managedTrainingDatasetForTask(t, scope, manifest, false, "detection", "train.bin", "test.bin", "production.bin")
	badInput := trainingDatasetInput(bad)
	correction := service.TrainingFeedbackInput{Action: "correct", ClientToken: uuid.NewString(), Summary: "Reviewed the source and removed the false positive",
		ExpectedRevision: 1, ExpectedDigest: record.ContentDigest, Candidate: &badInput.Dataset}
	write(scope.member, record.ID, correction, 409)
	manifest.Samples[2].Split = "train"
	candidate := managedTrainingDatasetForTask(t, scope, manifest, false, "detection", "train.bin", "test.bin", "production.bin")
	candidateInput := trainingDatasetInput(candidate)
	correction.ClientToken, correction.Candidate = uuid.NewString(), &candidateInput.Dataset
	corrected := write(scope.member, record.ID, correction, 201)
	if corrected.State != "corrected" || corrected.Revision != 2 {
		t.Fatalf("correction is missing from review queue: %+v", corrected)
	}
	write(scope.member, record.ID, correction, 201)
	correction.ClientToken = uuid.NewString()
	write(scope.member, record.ID, correction, 409)
	testutil.Call(t, testHandler.AssetTrainingApproval, scope.request("POST", "/", scope.owner, map[string]any{
		"manifest_digest": candidateInput.Dataset.ManifestDigest, "rationale": "Try to bypass feedback review", "approve": true,
	}, "assetId", candidate.Asset.ID.String(), "versionId", candidate.Version.ID.String())).Want(409)
	proposal.ClientToken, proposal.ExpectedDigest = uuid.NewString(), corrected.ContentDigest
	propose(409)
	review := service.TrainingFeedbackInput{Action: "review", ClientToken: uuid.NewString(), Summary: "Confirmed the exact annotation and the original test",
		ExpectedRevision: 2, ExpectedDigest: corrected.ContentDigest, Confirmed: true}
	write(scope.member, record.ID, review, 403)
	reviewed := write(scope.owner, record.ID, review, 201)
	var history service.TrainingFeedbackList
	testutil.Call(t, testHandler.TrainingDeploymentFeedback, scope.request("GET", "/", scope.owner, nil, append(params, "feedbackId", record.ID)...)).Want(200).JSON(&history)
	if len(history.Items) != 3 || history.Items[0].State != "reviewed" || history.Items[2].ContentDigest != record.ContentDigest {
		t.Fatalf("review overwrote feedback history: %+v", history)
	}
	proposal.ClientToken, proposal.ExpectedDigest = uuid.NewString(), reviewed.ContentDigest
	draft := propose(201)
	if draft.SuccessorID != nil || draft.Feedback == nil || draft.Feedback.ID != record.ID || draft.TestBasis != draft.OriginalTest {
		t.Fatalf("feedback skipped confirmation or changed the fixed test: %+v", draft)
	}
	confirm := service.TrainingIterationConfirmation{ClientToken: uuid.NewString(), ProposalDigest: draft.ProposalDigest, Confirmed: true}
	var successor service.TrainingIteration
	testutil.Call(t, testHandler.ConfirmTrainingIteration, scope.request("POST", "/", scope.owner, confirm,
		"processId", process, "iterationId", draft.ID)).Want(200).JSON(&successor)
	if successor.SuccessorID == nil {
		t.Fatal("confirmed feedback iteration has no successor process")
	}
	next := testutil.Call(t, testHandler.GetTrainingProcess, scope.request("GET", "/", scope.owner, nil, "processId", *successor.SuccessorID)).Want(200).Map()
	if next["stage"] != "objectives" || next["blocked_reason"] != "g1_not_requested" {
		t.Fatalf("feedback bypassed the next process's G1: %v", next)
	}
}
