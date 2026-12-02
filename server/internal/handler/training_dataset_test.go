package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestTrainingDatasetRequiresCurrentG1AndHumanAccess(t *testing.T) {
	s, input := trainingProcessScope(t)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, input)).Want(201).Map()
	id := p["id"].(string)
	body := map[string]any{"expected_revision": 0, "client_token": uuid.NewString(), "dataset": map[string]any{"version_id": uuid.NewString(), "manifest_digest": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, "delivery": map[string]any{"revision": "manual-1", "evidence": "Human reviewed export", "latest_confirmed": true, "pending_changes": false}, "reason": "Select reviewed data"}
	testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, body, "processId", id)).Want(409)
	req := s.request("POST", "/", s.owner, body, "processId", id)
	req.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.SaveTrainingDataset, req).Want(403)
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetTrainingDataset, other.request("GET", "/", other.owner, nil, "processId", id)).Want(404)
}

func trainingDatasetReadyProcess(t *testing.T, connectors ...string) (ontologyMaterialTestScope, map[string]any) {
	t.Helper()
	s, in := trainingProcessScope(t, connectors...)
	assignPublicationReviewer(t, s, "G1", 0, s.owner)
	p := testutil.Call(t, testHandler.CreateTrainingProcess, s.request("POST", "/", s.owner, in)).Want(201).Map()
	approveTrainingProcess(t, s, p)
	old := testHandler.AssetTransfers
	store, err := assetstore.NewLocal(t.TempDir() + "/private-assets")
	if err != nil {
		t.Fatal(err)
	}
	testHandler.AssetTransfers = &service.AssetTransferService{Queries: testHandler.Queries, TxStarter: testHandler.TxStarter, Bytes: store, Policy: service.DefaultAssetStoragePolicy()}
	t.Cleanup(func() { testHandler.AssetTransfers = old; store.Close() })
	dbfx.Cleanup(t, "DELETE FROM training_dataset_revision WHERE workspace_id=$1", s.ws)
	for _, table := range []string{"asset", "asset_version", "asset_file", "asset_location", "asset_relation", "asset_audit", "asset_upload_session", "asset_upload_part", "asset_object_receipt", "asset_cleanup_intent"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", s.ws)
	}
	return s, p
}
func reviewedDatasetManifest() service.DatasetReviewManifest {
	return service.DatasetReviewManifest{Schema: "multica-dataset-review/v1", Classes: []string{"defect"}, Samples: []service.DatasetSample{
		{Path: "train.bin", Split: "train", State: "reviewed", Annotations: []service.DatasetAnnotation{{Class: "defect", Box: []float64{0.1, 0.2, 0.3, 0.4}}}},
		{Path: "test.bin", Split: "test", State: "negative", Annotations: []service.DatasetAnnotation{}},
	}}
}
func managedTrainingDataset(t *testing.T, s ontologyMaterialTestScope, m service.DatasetReviewManifest, sameBytes bool) service.AssetRecord {
	t.Helper()
	return managedTrainingDatasetForTask(t, s, m, sameBytes, "detection")
}
func managedTrainingDatasetForTask(t *testing.T, s ontologyMaterialTestScope, m service.DatasetReviewManifest, sameBytes bool, taskType string, declaredPaths ...string) service.AssetRecord {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	payloads := map[string]string{"train.bin": "synthetic training image", "test.bin": "synthetic held-out image", "review.json": string(raw)}
	if sameBytes {
		payloads["test.bin"] = payloads["train.bin"]
	}
	if len(declaredPaths) == 0 {
		declaredPaths = []string{"train.bin", "test.bin"}
	}
	files := []service.AssetFileInput{}
	for _, path := range append(declaredPaths, "review.json") {
		payload, ok := payloads[path]
		if !ok {
			payload = "synthetic image " + path
			payloads[path] = payload
		}
		spec := assetTestSpec(payload)
		role := "data"
		if path == "review.json" {
			role = "review_manifest"
		}
		files = append(files, service.AssetFileInput{RelativePath: path, Role: role, SizeBytes: &spec.Size, SHA256: spec.SHA256})
	}
	var record service.AssetRecord
	body := service.AssetCreateInput{Kind: "dataset", Name: "Reviewed synthetic dataset", OwnerID: s.owner, Version: service.AssetVersionInput{Label: uuid.NewString(), SourceSummary: "Explicit manual reviewed delivery", Metadata: service.AssetMetadata{Classes: []string{"defect"}, TaskType: taskType}, Files: files}}
	testutil.Call(t, testHandler.CreateAsset, s.request("POST", "/", s.owner, body)).Want(201).JSON(&record)
	var listed service.AssetPage[db.AssetFile]
	testutil.Call(t, testHandler.ListAssetFiles, s.request("GET", "/", s.owner, nil, "assetId", record.Asset.ID.String(), "versionId", record.Version.ID.String())).Want(200).JSON(&listed)
	for _, f := range listed.Items {
		svc := testHandler.AssetTransfers
		ws, actor := parseUUID(s.ws), parseUUID(s.owner)
		upload, e := svc.Reserve(context.Background(), ws, record.Asset.ID, record.Version.ID, actor, service.AssetUploadInput{ClientToken: uuid.NewString(), Revision: 1, FileID: f.ID.String()})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = svc.Initialize(context.Background(), ws, upload.ID, actor); e != nil {
			t.Fatal(e)
		}
		if e = svc.PutPart(context.Background(), ws, upload.ID, actor, 1, assetTestSpec(payloads[f.RelativePath]), strings.NewReader(payloads[f.RelativePath])); e != nil {
			t.Fatal(e)
		}
		if _, e = svc.Complete(context.Background(), ws, upload.ID, actor); e != nil {
			t.Fatal(e)
		}
	}
	testutil.Call(t, testHandler.PublishAssetVersion, s.request("POST", "/", s.owner, map[string]any{"revision": 1}, "assetId", record.Asset.ID.String(), "versionId", record.Version.ID.String())).Want(200).JSON(&record.Version)
	return record
}
func trainingDatasetInput(record service.AssetRecord) service.TrainingDatasetInput {
	return service.TrainingDatasetInput{Dataset: service.TrainingReference{VersionID: record.Version.ID.String(), ManifestDigest: record.Version.ManifestDigest.String}, Delivery: service.DatasetDelivery{Revision: "review-export-1", Evidence: "Human checked the latest annotations and resolved every pending modification", LatestConfirmed: true}, ExpectedRevision: 0, ClientToken: uuid.NewString(), Reason: "Freeze existing reviewed data"}
}
func requestDatasetReview(t *testing.T, s ontologyMaterialTestScope, p map[string]any, data map[string]any) map[string]any {
	t.Helper()
	v := data["current"].(map[string]any)
	return testutil.Call(t, testHandler.RequestTrainingDatasetReview, s.request("POST", "/", s.owner, map[string]any{"expected_revision": v["revision"], "content_digest": v["content_digest"], "client_token": uuid.NewString()}, "processId", p["id"].(string))).Want(201).Map()
}
func decideDataset(t *testing.T, s ontologyMaterialTestScope, p, review map[string]any, actor, action string, event int, status int) map[string]any {
	t.Helper()
	return testutil.Call(t, testHandler.DecideTrainingDatasetReview, s.request("POST", "/", actor, map[string]any{"action": action, "content_digest": review["content_digest"], "expected_event": event, "client_token": uuid.NewString(), "reason": "Checked the latest human reviewed export and exact bytes", "confirmed": true}, "processId", p["id"].(string), "reviewId", review["id"].(string))).Want(status).Map()
}
func TestTrainingDatasetFreezesExistingContentWithoutGrantingTrainingAuthority(t *testing.T) {
	s, p := trainingDatasetReadyProcess(t)
	record := managedTrainingDataset(t, s, reviewedDatasetManifest(), false)
	in := trainingDatasetInput(record)
	id := p["id"].(string)
	data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(201).Map()
	retry := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(201).Map()
	if data["state"] != "ready" || retry["current"].(map[string]any)["content_digest"] != data["current"].(map[string]any)["content_digest"] {
		t.Fatalf("save not ready/idempotent: %v", retry)
	}
	review := requestDatasetReview(t, s, p, data)
	if review["waiting_for_reviewer"] != true {
		t.Fatal("missing G2 reviewer did not wait")
	}
	assignPublicationReviewer(t, s, "G2", 0, s.owner)
	review = requestDatasetReview(t, s, p, data)
	decideDataset(t, s, p, review, s.member, "approve", 1, 403)
	approved := decideDataset(t, s, p, review, s.owner, "approve", 1, 200)
	if approved["state"] != "approved" {
		t.Fatal(approved)
	}
	frozen := testutil.Call(t, testHandler.GetTrainingDataset, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if frozen["state"] != "frozen" || frozen["can_request"] != false {
		t.Fatalf("G2 not frozen: %v", frozen)
	}
	inventory := frozen["inputs"].([]any)[0].(map[string]any)
	if inventory["publication_status"] != "published" || inventory["verification_status"] != "verified" || inventory["review_status"] != "unknown" || inventory["training_authorized"] != false || inventory["import_receipt"] != "not_supplied" {
		t.Fatalf("conflated independent evidence: %v", inventory)
	}
	// Superseding manual delivery invalidates G2 while preserving both documents.
	in.ExpectedRevision = 1
	in.ClientToken = uuid.NewString()
	in.Delivery.Revision = "review-export-2"
	changed := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(201).Map()
	if changed["state"] != "ready" {
		t.Fatal("old approval reused", changed)
	}
	reviews := changed["reviews"].([]any)
	if reviews[0].(map[string]any)["state"] != "invalidated" {
		t.Fatal("old approval not invalidated", reviews)
	}
	history := testutil.Call(t, testHandler.ListTrainingDatasetHistory, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if len(history["items"].([]any)) != 2 {
		t.Fatal("history lost")
	}
	testutil.Call(t, testHandler.SaveAssetVersion, s.request("PUT", "/", s.owner, service.AssetVersionInput{Label: "changed", Revision: record.Version.Revision, SourceSummary: "Changed reviewed bytes"}, "assetId", record.Asset.ID.String(), "versionId", record.Version.ID.String())).Want(409)
}
func TestTrainingDatasetQualityAndLatestReviewBlockFreezing(t *testing.T) {
	for _, kind := range []string{"pending_changes", "not_latest", "unprocessed", "coverage", "geometry", "labels", "split", "leakage", "negative_with_labels"} {
		t.Run(kind, func(t *testing.T) {
			s, p := trainingDatasetReadyProcess(t)
			m := reviewedDatasetManifest()
			expected := kind
			switch kind {
			case "unprocessed":
				m.Samples[1].State = "failed"
				expected = "unprocessed_sample"
			case "coverage":
				m.Samples = m.Samples[:1]
			case "geometry":
				m.Samples[0].Annotations[0].Box[2] = 2
			case "labels":
				m.Samples[0].Annotations[0].Class = "unknown"
				expected = "label_mapping"
			case "split":
				m.Samples[0].Split = "unknown"
			case "negative_with_labels":
				m.Samples[0].State = "negative"
				expected = "annotation_state"
			case "pending_changes", "not_latest":
				expected = "latest_review_required"
			}
			record := managedTrainingDataset(t, s, m, kind == "leakage")
			in := trainingDatasetInput(record)
			if kind == "pending_changes" {
				in.Delivery.PendingChanges = true
			}
			if kind == "not_latest" {
				in.Delivery.LatestConfirmed = false
			}
			data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", p["id"].(string))).Want(201).Map()
			if data["state"] != "waiting" || data["can_request"] != false {
				t.Fatal("unsafe data ready", data)
			}
			found := false
			for _, issue := range data["checks"].([]any) {
				if issue.(map[string]any)["code"] == expected {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing %s check: %v", expected, data["checks"])
			}
			v := data["current"].(map[string]any)
			testutil.Call(t, testHandler.RequestTrainingDatasetReview, s.request("POST", "/", s.owner, map[string]any{"expected_revision": 1, "content_digest": v["content_digest"], "client_token": uuid.NewString()}, "processId", p["id"].(string))).Want(409)
		})
	}
}

func TestTrainingDatasetRejectsIdenticalBytesAcrossRolesEvenWhenSplitNamesMatch(t *testing.T) {
	s, p := trainingDatasetReadyProcess(t)
	dataset := managedTrainingDataset(t, s, reviewedDatasetManifest(), false)
	evaluationManifest := reviewedDatasetManifest()
	evaluationManifest.Samples[0].Split = "test"
	evaluation := managedTrainingDataset(t, s, evaluationManifest, false)
	input := trainingDatasetInput(dataset)
	input.Evaluation = &service.TrainingReference{VersionID: evaluation.Version.ID.String(), ManifestDigest: evaluation.Version.ManifestDigest.String}
	data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, input, "processId", p["id"].(string))).Want(201).Map()
	if data["state"] != "waiting" {
		t.Fatalf("cross-role duplicate bytes were accepted: %v", data)
	}
	for _, raw := range data["checks"].([]any) {
		issue := raw.(map[string]any)
		if issue["code"] == "leakage" && issue["role"] == "evaluation" && issue["path"] == "test.bin" {
			return
		}
	}
	t.Fatalf("missing cross-role leakage finding: %v", data["checks"])
}

func TestTrainingDatasetSegmentationRequiresSimpleNondegeneratePolygons(t *testing.T) {
	for _, tc := range []struct {
		name    string
		polygon [][]float64
		valid   bool
	}{
		{"concave", [][]float64{{0, 0}, {1, 0}, {0.5, 0.5}, {1, 1}, {0, 1}}, true},
		{"closed", [][]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}, {0, 0}}, true},
		{"collinear", [][]float64{{0, 0}, {0.5, 0.5}, {1, 1}}, false},
		{"crossing", [][]float64{{0, 0}, {1, 1}, {0, 1}, {0.8, 0}}, false},
		{"repeated_edge", [][]float64{{0, 0}, {1, 0}, {1, 0}, {0, 1}}, false},
		{"too_many_vertices", func() [][]float64 {
			points := make([][]float64, 513)
			for i := range points {
				points[i] = []float64{float64(i % 2), float64((i / 2) % 2)}
			}
			return points
		}(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := trainingDatasetReadyProcess(t)
			m := reviewedDatasetManifest()
			m.Samples[0].Annotations[0].Box = nil
			m.Samples[0].Annotations[0].Polygon = tc.polygon
			record := managedTrainingDatasetForTask(t, s, m, false, "segmentation")
			data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, trainingDatasetInput(record), "processId", p["id"].(string))).Want(201).Map()
			if tc.valid {
				if data["state"] != "ready" {
					t.Fatalf("valid polygon blocked: %v", data["checks"])
				}
				return
			}
			found := false
			for _, issue := range data["checks"].([]any) {
				found = found || issue.(map[string]any)["code"] == "geometry"
			}
			if data["state"] != "waiting" || !found {
				t.Fatalf("invalid polygon accepted: %v", data)
			}
			v := data["current"].(map[string]any)
			testutil.Call(t, testHandler.RequestTrainingDatasetReview, s.request("POST", "/", s.owner, map[string]any{"expected_revision": 1, "content_digest": v["content_digest"], "client_token": uuid.NewString()}, "processId", p["id"].(string))).Want(409)
		})
	}
}

type unreadDatasetBytes struct{ service.AssetBytes }

func (b unreadDatasetBytes) Open(context.Context, string, *assetstore.ByteRange) (io.ReadCloser, error) {
	return nil, errors.New("test-owned inaccessible bytes")
}
func TestTrainingDatasetRevocationReviewerLossAndUnreadBytesInvalidateFreeze(t *testing.T) {
	for _, action := range []string{"return", "reject", "revoke", "reviewer_removed", "unread", "archived"} {
		t.Run(action, func(t *testing.T) {
			s, p := trainingDatasetReadyProcess(t)
			record := managedTrainingDataset(t, s, reviewedDatasetManifest(), false)
			assignPublicationReviewer(t, s, "G2", 0, s.owner)
			data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, trainingDatasetInput(record), "processId", p["id"].(string))).Want(201).Map()
			review := requestDatasetReview(t, s, p, data)
			if action == "return" || action == "reject" {
				decideDataset(t, s, p, review, s.owner, action, 1, 200)
			} else {
				decideDataset(t, s, p, review, s.owner, "approve", 1, 200)
				switch action {
				case "revoke":
					decideDataset(t, s, p, review, s.owner, "revoke", 2, 200)
				case "reviewer_removed":
					assignPublicationReviewer(t, s, "G2", 1, s.member)
				case "unread":
					testHandler.AssetTransfers.Bytes = unreadDatasetBytes{testHandler.AssetTransfers.Bytes}
				case "archived":
					testutil.Call(t, testHandler.ArchiveAsset, s.request("POST", "/", s.owner, nil, "assetId", record.Asset.ID.String())).Want(200)
				}
			}
			view := testutil.Call(t, testHandler.GetTrainingDataset, s.request("GET", "/", s.member, nil, "processId", p["id"].(string))).Want(200).Map()
			if view["state"] == "frozen" {
				t.Fatalf("%s retained freeze: %v", action, view)
			}
			if action == "unread" && view["blocked_reason"] != "data_checks_failed" {
				t.Fatal("unread content was not held for recovery", view)
			}
		})
	}
}
func TestTrainingDatasetRejectsStaleForeignAndUnauthorizedDelivery(t *testing.T) {
	s, p := trainingDatasetReadyProcess(t)
	record := managedTrainingDataset(t, s, reviewedDatasetManifest(), false)
	in := trainingDatasetInput(record)
	id := p["id"].(string)
	testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.member, in, "processId", id)).Want(403)
	foreign := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.SaveTrainingDataset, foreign.request("POST", "/", foreign.owner, in, "processId", id)).Want(404)
	in.Dataset.VersionID = uuid.NewString()
	testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(404)
	in = trainingDatasetInput(record)
	saved := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(201).Map()
	in.ClientToken = uuid.NewString()
	testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(409)
	// Same token with different evidence is a conflict, not an accepted retry.
	in.ClientToken = saved["current"].(map[string]any)["input"].(map[string]any)["client_token"].(string)
	in.Delivery.Evidence = "Different evidence with reused operation identity"
	testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, in, "processId", id)).Want(409)
}

func TestTrainingDatasetReviewHistoryPagesAndQualifiedMemberCanApprove(t *testing.T) {
	s, p := trainingDatasetReadyProcess(t)
	record := managedTrainingDataset(t, s, reviewedDatasetManifest(), false)
	assignPublicationReviewer(t, s, "G2", 0, s.member)
	data := testutil.Call(t, testHandler.SaveTrainingDataset, s.request("POST", "/", s.owner, trainingDatasetInput(record), "processId", p["id"].(string))).Want(201).Map()
	for i := 0; i < 27; i++ {
		review := requestDatasetReview(t, s, p, data)
		decideDataset(t, s, p, review, s.member, "return", 1, 200)
	}
	id := p["id"].(string)
	first := testutil.Call(t, testHandler.ListTrainingDatasetReviews, s.request("GET", "/", s.owner, nil, "processId", id)).Want(200).Map()
	if len(first["items"].([]any)) != 25 || first["next_before"] == "" {
		t.Fatal("review history truncated", first)
	}
	second := testutil.Call(t, testHandler.ListTrainingDatasetReviews, s.request("GET", "/?before="+url.QueryEscape(first["next_before"].(string)), s.owner, nil, "processId", id)).Want(200).Map()
	if len(second["items"].([]any)) != 2 || second["next_before"] != "" {
		t.Fatal("review cursor lost history", second)
	}
	review := requestDatasetReview(t, s, p, data)
	decideDataset(t, s, p, review, s.member, "approve", 1, 200)
	frozen := testutil.Call(t, testHandler.GetTrainingDataset, s.request("GET", "/", s.member, nil, "processId", id)).Want(200).Map()
	if frozen["state"] != "frozen" || frozen["can_edit"] != false {
		t.Fatal("qualified member cannot independently review", frozen)
	}
}
