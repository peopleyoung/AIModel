package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/annotation"
	"github.com/multica-ai/multica/server/pkg/dataprocess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTrainingFakeWorkerLifecyclePublishesVerifiedModelAndWorkspaceDeleteClearsTrainingTables(t *testing.T) {
	ctx := context.Background()
	scope := newAssetTestScope(t)
	ws, actor := parseUUID(scope.ws), parseUUID(scope.member)
	for _, table := range []string{"training_artifact_upload_part", "training_artifact_upload", "training_cancel_proposal", "training_job_log", "training_job_metric", "training_job", "training_worker"} {
		dbfx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", scope.ws)
	}
	store, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "training-assets"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	bus := events.New()
	var trainingEvents, assetEvents atomic.Int64
	bus.Subscribe(protocol.EventTrainingJobUpdated, func(events.Event) { trainingEvents.Add(1) })
	bus.Subscribe(protocol.EventAssetChanged, func(events.Event) { assetEvents.Add(1) })
	svc := &service.TrainingService{Queries: testHandler.Queries, TxStarter: testPool, Store: store, Bus: bus}
	previousTraining := testHandler.Training
	testHandler.Training = svc
	t.Cleanup(func() { testHandler.Training = previousTraining })
	workerAPI := trainingTestWorkerRouter(testHandler)

	dataset := createVerifiedTrainingDataset(t, scope, store)
	recipe := []byte(fmt.Sprintf(`{"framework":"ultralytics","task_type":"yolo_detect","model_spec":"yolo11n","dataset_version_id":%q,"split":{"train":0.5,"val":0.5,"test":0,"seed":7},"hyperparameters":{"epochs":1,"batch":1,"imgsz":320,"optimizer":"auto","seed":7},"resources":{"gpu_count":1,"timeout_seconds":3600}}`, dataset.ID.String()))
	preview, err := svc.Preflight(ctx, ws, pgUUIDInvalid(), recipe)
	if err != nil || len(preview.Warnings) != 1 || preview.Warnings[0] != "no_online_worker" {
		t.Fatalf("no-worker preflight = %+v, %v", preview, err)
	}
	if _, err = svc.ProposeJob(ctx, ws, actor, pgUUIDInvalid(), "agent", service.TrainingProposalInput{Recipe: recipe, OperationID: uuid.NewString(), AutoQueue: true}); err == nil {
		t.Fatal("agent auto_queue was accepted")
	}

	registration := service.TrainingWorkerRegistration{NodeName: "test-gpu-node", Labels: map[string]string{"zone": "test"}, MaxParallelJobs: 1, Hardware: service.TrainingHardware{OrderedIndices: []int32{0}, GPUs: []service.TrainingGPU{{Index: 0, UUID: "gpu-test-0", MemoryBytes: 16 << 30, FreeMemoryBytes: 16 << 30}}, P2PMatrix: [][]bool{{true}}}}
	credential, err := svc.RegisterWorker(ctx, ws, actor, registration)
	if err != nil || len(credential.Token) != 64 || credential.Worker.TokenHash != "" {
		t.Fatalf("worker registration returned unexpected credentials: %+v, %v", credential, err)
	}
	storedWorker, err := svc.Queries.GetTrainingWorker(ctx, db.GetTrainingWorkerParams{WorkspaceID: ws, ID: credential.Worker.ID})
	if err != nil || storedWorker.TokenHash == credential.Token || len(storedWorker.TokenHash) != 64 {
		t.Fatalf("worker token storage was not hashed: %+v, %v", storedWorker, err)
	}
	if _, err = svc.Heartbeat(ctx, ws, credential.Worker.ID, registration); err != nil {
		t.Fatal(err)
	}
	proposalOperationID := uuid.NewString()
	proposal, err := svc.ProposeJob(ctx, ws, actor, pgUUIDInvalid(), "member", service.TrainingProposalInput{Recipe: recipe, Title: "Control plane test", OperationID: proposalOperationID})
	if err != nil || proposal.Status != "proposed" {
		t.Fatalf("proposal = %+v, %v", proposal, err)
	}
	wrongDigest := "stale-recipe-digest"
	if _, err = svc.ConfirmJob(ctx, ws, proposal.ID, actor, proposal.Version, service.TrainingConfirmOptions{RecipeDigest: &wrongDigest}); !errors.Is(err, service.ErrTrainingConflict) {
		t.Fatalf("stale recipe digest = %v, want conflict", err)
	}
	adjustedRecipe := bytes.Replace(recipe, []byte("\"epochs\":1"), []byte("\"epochs\":2"), 1)
	if _, err = svc.ProposeJob(ctx, ws, actor, pgUUIDInvalid(), "member", service.TrainingProposalInput{Recipe: adjustedRecipe, Title: "Control plane test", OperationID: proposalOperationID}); !errors.Is(err, service.ErrTrainingConflict) {
		t.Fatalf("changed recipe reused an operation ID: %v", err)
	}
	expectedDigest := proposal.RecipeDigest
	job, err := svc.ConfirmJob(ctx, ws, proposal.ID, actor, proposal.Version, service.TrainingConfirmOptions{Recipe: adjustedRecipe, RecipeDigest: &expectedDigest})
	if err != nil || job.Status != "queued" || job.TotalEpochs != 2 {
		t.Fatalf("confirm = %+v, %v", job, err)
	}
	var confirmedResult struct {
		Warnings            []string `json:"warnings"`
		SplitManifestDigest string   `json:"split_manifest_digest"`
	}
	if json.Unmarshal(job.Result, &confirmedResult) != nil || confirmedResult.Warnings == nil || confirmedResult.SplitManifestDigest == "" {
		t.Fatalf("confirm did not persist preflight result fields: %s", job.Result)
	}
	storedConfirmed, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: job.ID})
	if err != nil || !bytes.Equal(storedConfirmed.Recipe, job.Recipe) || storedConfirmed.RecipeDigest != job.RecipeDigest {
		t.Fatalf("confirmed recipe was not persisted: stored=%s/%s response=%s/%s", storedConfirmed.Recipe, storedConfirmed.RecipeDigest, job.Recipe, job.RecipeDigest)
	}
	var confirmedRecipe struct {
		Hyperparameters struct {
			Epochs int `json:"epochs"`
		} `json:"hyperparameters"`
	}
	if json.Unmarshal(storedConfirmed.Recipe, &confirmedRecipe) != nil || confirmedRecipe.Hyperparameters.Epochs != 2 {
		t.Fatalf("stored recipe did not contain adjusted epochs: %s", storedConfirmed.Recipe)
	}
	view, err := svc.JobView(ctx, storedConfirmed)
	if err != nil || !bytes.Equal(view.Recipe, storedConfirmed.Recipe) || view.RecipeDigest != storedConfirmed.RecipeDigest {
		t.Fatalf("job view lost confirmed recipe: %+v, %v", view, err)
	}
	getResponse := httptest.NewRecorder()
	testHandler.TrainingGetJob(getResponse, scope.request(http.MethodGet, "/training/jobs/"+job.ID.String(), scope.member, nil, "jobId", job.ID.String()))
	var getView service.TrainingJobView
	decodeErr := json.Unmarshal(getResponse.Body.Bytes(), &getView)
	var storedRecipeJSON, responseRecipeJSON bytes.Buffer
	storedRecipeErr := json.Compact(&storedRecipeJSON, storedConfirmed.Recipe)
	responseRecipeErr := json.Compact(&responseRecipeJSON, getView.Recipe)
	recipeMatches := storedRecipeErr == nil && responseRecipeErr == nil && bytes.Equal(storedRecipeJSON.Bytes(), responseRecipeJSON.Bytes())
	if getResponse.Code != http.StatusOK || decodeErr != nil || !recipeMatches || getView.RecipeDigest != storedConfirmed.RecipeDigest {
		t.Fatalf("GET training job lost confirmed recipe: %d %s", getResponse.Code, getResponse.Body.String())
	}
	claimResult, err := svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || claimResult.Job.ID != job.ID || claimResult.ExecutionToken == "" {
		t.Fatalf("claim = %+v, %v", claimResult, err)
	}
	claimUUID, err := uuid.Parse(claimResult.ClaimToken)
	if err != nil {
		t.Fatal(err)
	}
	claim := service.TrainingClaim{WorkerID: credential.Worker.ID, JobID: claimResult.Job.ID, ClaimToken: uuidToPG(claimUUID)}
	nullProposal, err := svc.ProposeJob(ctx, ws, actor, pgUUIDInvalid(), "member", service.TrainingProposalInput{Recipe: recipe, Title: "Null recipe compatibility", OperationID: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	nullDigest := nullProposal.RecipeDigest
	nullConfirmed, err := svc.ConfirmJob(ctx, ws, nullProposal.ID, actor, nullProposal.Version, service.TrainingConfirmOptions{Recipe: []byte(" null "), RecipeDigest: &nullDigest})
	if err != nil || nullConfirmed.Status != "queued" || nullConfirmed.RecipeDigest != nullProposal.RecipeDigest {
		t.Fatalf("null recipe confirmation = %+v, %v", nullConfirmed, err)
	}
	if _, err = svc.CancelJob(ctx, ws, nullConfirmed.ID, actor, false, nullConfirmed.Version, "test cleanup"); err != nil {
		t.Fatalf("cancel null recipe compatibility job = %v", err)
	}
	idempotentJob, err := svc.ProposeJob(ctx, ws, actor, pgUUIDInvalid(), "member", service.TrainingProposalInput{Recipe: adjustedRecipe, Title: "Control plane test", OperationID: proposalOperationID})
	if err != nil || idempotentJob.ID != job.ID {
		t.Fatalf("idempotent proposal = %+v, %v", idempotentJob, err)
	}
	idempotentView, err := svc.JobView(ctx, idempotentJob)
	if err != nil {
		t.Fatal(err)
	}
	idempotentJSON, err := json.Marshal(idempotentView)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(idempotentJSON), "claim_token") || strings.Contains(string(idempotentJSON), "execution_token_hash") || !strings.Contains(string(idempotentJSON), `"recipe":{`) {
		t.Fatalf("idempotent job view leaked credentials or encoded recipe: %s", idempotentJSON)
	}
	httpOperationID := uuid.NewString()
	for _, create := range []http.HandlerFunc{testHandler.TrainingCreateProposal, testHandler.TrainingCreateDatasetJob} {
		response := httptest.NewRecorder()
		create(response, scope.request(http.MethodPost, "/training", scope.member, service.TrainingProposalInput{Recipe: recipe, OperationID: httpOperationID}, "assetId", dataset.AssetID.String(), "versionId", dataset.ID.String()))
		if response.Code != http.StatusCreated || strings.Contains(response.Body.String(), "claim_token") || strings.Contains(response.Body.String(), "execution_token_hash") || !strings.Contains(response.Body.String(), `"recipe":{`) {
			t.Fatalf("idempotent create HTTP response = %d %s", response.Code, response.Body.String())
		}
	}
	proposalAutoQueue := httptest.NewRecorder()
	testHandler.TrainingCreateProposal(proposalAutoQueue, scope.request(http.MethodPost, "/training", scope.member, service.TrainingProposalInput{Recipe: recipe, OperationID: uuid.NewString(), AutoQueue: true}))
	if proposalAutoQueue.Code != http.StatusForbidden || !strings.Contains(proposalAutoQueue.Body.String(), "training_confirmation_required") {
		t.Fatalf("generic proposal auto_queue = %d %s", proposalAutoQueue.Code, proposalAutoQueue.Body.String())
	}
	datasetAutoQueue := httptest.NewRecorder()
	testHandler.TrainingCreateDatasetJob(datasetAutoQueue, scope.request(http.MethodPost, "/training", scope.member, service.TrainingProposalInput{Recipe: recipe, OperationID: uuid.NewString(), AutoQueue: true}, "assetId", dataset.AssetID.String(), "versionId", dataset.ID.String()))
	if datasetAutoQueue.Code != http.StatusAccepted || !strings.Contains(datasetAutoQueue.Body.String(), `"status":"queued"`) {
		t.Fatalf("dataset-specific auto_queue = %d %s", datasetAutoQueue.Code, datasetAutoQueue.Body.String())
	}
	var autoQueued service.TrainingJobView
	if err = json.Unmarshal(datasetAutoQueue.Body.Bytes(), &autoQueued); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CancelJob(ctx, ws, autoQueued.ID, actor, false, autoQueued.Version, "cancel boundary test"); err != nil {
		t.Fatal(err)
	}
	rotated, err := svc.RotateWorkerToken(ctx, ws, credential.Worker.ID)
	if err != nil || rotated.Token == credential.Token || rotated.Worker.TokenHash != "" {
		t.Fatalf("rotate worker token = %+v, %v", rotated, err)
	}
	claimed, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: claim.JobID})
	if err != nil || claimed.ExecutionTokenHash != trainingHashForHandler(claimResult.ExecutionToken) {
		t.Fatalf("token rotation changed execution token: %+v, %v", claimed, err)
	}
	if _, err = svc.AuthenticateWorker(ctx, credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); err == nil {
		t.Fatal("old node token and generation authenticated after rotation")
	}
	if _, err = svc.AuthenticateWorker(ctx, credential.Worker.ID, rotated.Worker.TokenGeneration, credential.Token); err == nil {
		t.Fatal("old node token authenticated after rotation")
	}
	if _, err = svc.AuthenticateWorker(ctx, credential.Worker.ID, rotated.Worker.TokenGeneration, rotated.Token); err != nil {
		t.Fatalf("rotated node token failed authentication: %v", err)
	}
	if got := trainingWorkerAuthStatus(testHandler, credential.Worker.ID, rotated.Worker.TokenGeneration, credential.Token); got != http.StatusUnauthorized {
		t.Fatalf("old node token HTTP status after rotation = %d", got)
	}
	for _, path := range []string{"/heartbeat", "/claim"} {
		callTrainingWorkerAPI(t, workerAPI, http.MethodPost, path, nil, credential, "", "", http.StatusUnauthorized)
	}
	transportManifest, err := svc.DatasetManifest(ctx, ws, claim.JobID, claimResult.ExecutionToken)
	if err != nil || len(transportManifest.Files) != 1 || transportManifest.SplitManifestDigest != preview.SplitManifestDigest {
		t.Fatalf("execution-token manifest after rotation = %+v, %v", transportManifest, err)
	}
	if got := trainingExecutionAuthStatus(testHandler, claim.JobID, claimResult.ExecutionToken); got != http.StatusNoContent {
		t.Fatalf("execution-token middleware status after rotation = %d", got)
	}
	manifestResponse := callTrainingWorkerAPI(t, workerAPI, http.MethodGet, "/jobs/"+claim.JobID.String()+"/inputs/manifest", nil, service.TrainingWorkerCredential{}, "", claimResult.ExecutionToken, http.StatusOK)
	var httpManifest service.TrainingDatasetManifest
	if err = json.Unmarshal(manifestResponse.Body.Bytes(), &httpManifest); err != nil || httpManifest.SplitManifestDigest != preview.SplitManifestDigest || len(httpManifest.Files) != 1 || httpManifest.Files[0].Split != "train" {
		t.Fatalf("HTTP manifest split = %+v, %v", httpManifest, err)
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, "/jobs/"+claim.JobID.String()+"/inputs/files/"+httpManifest.Files[0].FileID.String(), nil)
	rangeRequest.Header.Set("X-Training-Execution-Token", claimResult.ExecutionToken)
	rangeRequest.Header.Set("Range", "bytes=0-8")
	rangeResponse := httptest.NewRecorder()
	workerAPI.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent || rangeResponse.Body.String() != "synthetic" || rangeResponse.Header().Get("Content-Range") != "bytes 0-8/26" {
		t.Fatalf("HTTP range response = %d %q %s", rangeResponse.Code, rangeResponse.Body.String(), rangeResponse.Header().Get("Content-Range"))
	}
	fileBody, _, err := svc.OpenDatasetFile(ctx, ws, claim.JobID, transportManifest.Files[0].FileID, claimResult.ExecutionToken, nil)
	if err != nil {
		t.Fatalf("execution-token file transfer after rotation failed: %v", err)
	}
	fileBytes, err := io.ReadAll(fileBody)
	_ = fileBody.Close()
	if err != nil || string(fileBytes) != "synthetic reviewed dataset" {
		t.Fatalf("execution-token dataset file = %q, %v", fileBytes, err)
	}
	leaseResponse := callTrainingWorkerAPI(t, workerAPI, http.MethodPost, "/jobs/"+claim.JobID.String()+"/lease", nil, rotated, claimResult.ClaimToken, "", http.StatusOK)
	if !strings.Contains(leaseResponse.Body.String(), "execution_token_expires_at") {
		t.Fatalf("lease response omitted renewed execution-token expiry: %s", leaseResponse.Body.String())
	}
	for _, status := range []string{"preparing", "running"} {
		callTrainingWorkerAPI(t, workerAPI, http.MethodPost, "/jobs/"+claim.JobID.String()+"/progress", service.TrainingProgress{Status: status, Current: 0, Total: 1, Stage: status, Epoch: 0}, rotated, claimResult.ClaimToken, "", http.StatusOK)
	}
	metric := service.TrainingMetricInput{Sequence: 1, Epoch: 1, Split: "val", Name: "map50", Value: 0.89}
	for i := 0; i < 2; i++ {
		callTrainingWorkerAPI(t, workerAPI, http.MethodPost, "/jobs/"+claim.JobID.String()+"/metrics", []service.TrainingMetricInput{metric}, rotated, claimResult.ClaimToken, "", http.StatusOK)
	}
	logItem := service.TrainingLogInput{Sequence: 1, Level: "info", Stage: "training", Message: "token: private-value"}
	for i := 0; i < 2; i++ {
		callTrainingWorkerAPI(t, workerAPI, http.MethodPost, "/jobs/"+claim.JobID.String()+"/logs", []service.TrainingLogInput{logItem}, rotated, claimResult.ClaimToken, "", http.StatusOK)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM training_job_metric WHERE workspace_id=$1 AND job_id=$2", scope.ws, claim.JobID.String()); got != 1 {
		t.Fatalf("metric idempotency count %d", got)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM training_job_log WHERE workspace_id=$1 AND job_id=$2", scope.ws, claim.JobID.String()); got != 1 {
		t.Fatalf("log idempotency count %d", got)
	}
	logs, err := svc.Queries.ListTrainingLogs(ctx, db.ListTrainingLogsParams{WorkspaceID: ws, JobID: claim.JobID, Sequence: 0, Limit: 10})
	if err != nil || len(logs) != 1 || logs[0].Message != "token: [redacted]" {
		t.Fatalf("log redaction = %+v, %v", logs, err)
	}

	modelBytes := []byte("fake onnx model")
	modelDigest := digestBytes(modelBytes)
	output := service.TrainingReportOutput{RelativePath: "weights/best.onnx", Role: "weights", Size: int64(len(modelBytes)), SHA256: modelDigest}
	jobForReport, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: claim.JobID})
	if err != nil {
		t.Fatal(err)
	}
	report := service.TrainingArtifactReport{SchemaVersion: 1, JobID: jobForReport.ID.String(), Status: "succeeded", RecipeDigest: jobForReport.RecipeDigest, DatasetManifestDigest: jobForReport.DatasetManifestDigest, SplitManifestDigest: preview.SplitManifestDigest, ModelSpec: "yolo11n", TaskType: "yolo_detect", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64), Protocol: "training-worker-v1", Device: "cuda:0", Metrics: map[string]float64{"map50": 0.89, "map50_95": 0.71}, Outputs: []service.TrainingReportOutput{output}}
	reportBytes, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	completeTrainingFileHTTP(t, workerAPI, claim.JobID, claimResult.ExecutionToken, "TRAINING_REPORT.json", "report", reportBytes)
	completeTrainingFileHTTP(t, workerAPI, claim.JobID, claimResult.ExecutionToken, output.RelativePath, output.Role, modelBytes)
	manifest, err := svc.DatasetManifest(ctx, ws, claim.JobID, claimResult.ExecutionToken)
	if err != nil || manifest.SplitManifestDigest != preview.SplitManifestDigest || len(manifest.Files) != 4 || manifest.Files[0].Split == "" {
		t.Fatalf("worker dataset manifest split = %+v, %v", manifest, err)
	}
	jobForCompletion, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: claim.JobID})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := svc.CompleteJob(ctx, ws, claim, service.TrainingCompletion{Status: "succeeded", Version: jobForCompletion.Version})
	if err != nil || completed.Status != "succeeded" || !completed.OutputAssetID.Valid || !completed.OutputVersionID.Valid {
		t.Fatalf("complete job = %+v, %v", completed, err)
	}
	modelAsset, err := svc.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: completed.OutputAssetID})
	if err != nil || modelAsset.Kind != "model" {
		t.Fatalf("published model asset = %+v, %v", modelAsset, err)
	}
	modelFiles, err := svc.Queries.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: ws, AssetID: completed.OutputAssetID, VersionID: completed.OutputVersionID, PageLimit: 10})
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, file := range modelFiles {
		roles[file.RelativePath] = file.Role
	}
	if roles["weights/best.onnx"] != "weights" || roles["TRAINING_REPORT.json"] != "report" {
		t.Fatalf("published artifact roles = %#v", roles)
	}
	modelVersion, err := svc.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: completed.OutputAssetID, ID: completed.OutputVersionID})
	if err != nil || modelVersion.PublicationStatus != "published" || modelVersion.VerificationStatus != "verified" || modelVersion.ReviewStatus != "pending" {
		t.Fatalf("model version = %+v, %v", modelVersion, err)
	}
	var modelMetadata service.AssetMetadata
	if json.Unmarshal(modelVersion.Metadata, &modelMetadata) != nil || modelMetadata.InputSize != 320 || modelMetadata.EvaluationContext == "" || modelMetadata.SampleCount == nil || *modelMetadata.SampleCount != 1 {
		t.Fatalf("model metadata incomplete: %+v", modelMetadata)
	}
	if evaluations, err := svc.Queries.ListAssetEvaluations(ctx, db.ListAssetEvaluationsParams{WorkspaceID: ws, ModelVersionID: completed.OutputVersionID}); err != nil || len(evaluations) != 1 || evaluations[0].TrainingRunID != claim.JobID || evaluations[0].Split != "test" || evaluations[0].ID != claim.JobID {
		t.Fatalf("main evaluation = %+v, %v", evaluations, err)
	}
	if trainingEvents.Load() == 0 || assetEvents.Load() != 1 {
		t.Fatalf("realtime events training=%d asset=%d", trainingEvents.Load(), assetEvents.Load())
	}
	candidate := dataprocess.ModelCandidate{AssetID: completed.OutputAssetID.String(), VersionID: completed.OutputVersionID.String(), TaskType: "yolo_detect", Classes: []string{"object"}, ReviewStatus: "pending", HasWeights: roles["weights/best.onnx"] == "weights", EvalMetrics: map[string]float64{"map50": 0.89}}
	selected := dataprocess.SelectMatchingModels(annotation.SpecPayload{GeometryTypes: []string{"bbox"}, Labels: []annotation.LabelDefinition{{ID: "object", Name: "object"}}}, []dataprocess.ModelCandidate{candidate}, dataprocess.ModelMatchOptions{})
	if selected.Selected == nil || selected.Selected.Candidate.VersionID != completed.OutputVersionID.String() {
		t.Fatalf("model selector rejected published weights role: %+v", selected)
	}

	retryJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	firstAttempt, err := svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || firstAttempt.Job.ID != retryJob.ID {
		t.Fatalf("claim first retry attempt = %+v, %v", firstAttempt, err)
	}
	firstClaimUUID, err := uuid.Parse(firstAttempt.ClaimToken)
	if err != nil {
		t.Fatal(err)
	}
	firstClaim := service.TrainingClaim{WorkerID: credential.Worker.ID, JobID: retryJob.ID, ClaimToken: uuidToPG(firstClaimUUID)}
	if err = advanceTrainingTestJobToRunning(ctx, svc, ws, firstClaim); err != nil {
		t.Fatal(err)
	}
	partial, err := svc.BeginArtifactUpload(ctx, ws, firstClaim, service.TrainingArtifactSpec{RelativePath: "weights/best.onnx", Role: "weights", Size: 4, SHA256: digestBytes([]byte("data"))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = testPool.Exec(ctx, `UPDATE training_job SET lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2`, ws, retryJob.ID); err != nil {
		t.Fatal(err)
	}
	if err = svc.ReclaimExpired(ctx); err != nil {
		t.Fatal(err)
	}
	requeued, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: retryJob.ID})
	if err != nil || requeued.Status != "queued" || requeued.AttemptCount != 1 || requeued.Version <= firstAttempt.Job.Version {
		t.Fatalf("attempt one was not requeued: %+v, %v", requeued, err)
	}
	oldUpload, err := svc.Queries.GetTrainingArtifactUpload(ctx, db.GetTrainingArtifactUploadParams{WorkspaceID: ws, ID: partial.ID})
	if err != nil || oldUpload.State != "expired" {
		t.Fatalf("attempt one upload state = %+v, %v", oldUpload, err)
	}
	secondAttempt, err := svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || secondAttempt.Job.ID != retryJob.ID {
		t.Fatalf("claim second retry attempt = %+v, %v", secondAttempt, err)
	}
	secondClaimUUID, err := uuid.Parse(secondAttempt.ClaimToken)
	if err != nil {
		t.Fatal(err)
	}
	secondClaim := service.TrainingClaim{WorkerID: credential.Worker.ID, JobID: retryJob.ID, ClaimToken: uuidToPG(secondClaimUUID)}
	if err = advanceTrainingTestJobToRunning(ctx, svc, ws, secondClaim); err != nil {
		t.Fatal(err)
	}
	secondUpload, err := svc.BeginArtifactUpload(ctx, ws, secondClaim, service.TrainingArtifactSpec{RelativePath: "weights/best.onnx", Role: "weights", Size: 4, SHA256: digestBytes([]byte("data"))})
	if err != nil {
		t.Fatalf("attempt two could not restart same artifact upload: %v", err)
	}
	newUpload, err := svc.Queries.GetTrainingArtifactUpload(ctx, db.GetTrainingArtifactUploadParams{WorkspaceID: ws, ID: secondUpload.ID})
	if err != nil || newUpload.ObjectKey == oldUpload.ObjectKey {
		t.Fatalf("retry reused expired artifact object key: %v", err)
	}
	completeFakeTrainingFile(t, ctx, svc, ws, secondClaim, "weights/best.onnx", "weights", []byte("data"))
	retryReport := report
	retryReport.JobID = retryJob.ID.String()
	retryReport.RecipeDigest = retryJob.RecipeDigest
	retryReport.Outputs = []service.TrainingReportOutput{{RelativePath: "weights/best.onnx", Role: "weights", Size: 4, SHA256: digestBytes([]byte("data"))}}
	retryReportBytes, err := json.Marshal(retryReport)
	if err != nil {
		t.Fatal(err)
	}
	completeFakeTrainingFile(t, ctx, svc, ws, secondClaim, "TRAINING_REPORT.json", "report", retryReportBytes)
	secondJobState, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: retryJob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CompleteJob(ctx, ws, secondClaim, service.TrainingCompletion{Status: "succeeded", Version: secondJobState.Version}); err != nil {
		t.Fatal(err)
	}

	invalidJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	invalidAttempt, err := svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || invalidAttempt.Job.ID != invalidJob.ID {
		t.Fatalf("claim invalid-artifact job = %+v, %v", invalidAttempt, err)
	}
	invalidClaimID, err := uuid.Parse(invalidAttempt.ClaimToken)
	if err != nil {
		t.Fatal(err)
	}
	invalidClaim := service.TrainingClaim{WorkerID: credential.Worker.ID, JobID: invalidJob.ID, ClaimToken: uuidToPG(invalidClaimID)}
	if err = advanceTrainingTestJobToRunning(ctx, svc, ws, invalidClaim); err != nil {
		t.Fatal(err)
	}
	badReport := service.TrainingArtifactReport{SchemaVersion: 1, JobID: invalidJob.ID.String(), Status: "succeeded", RecipeDigest: invalidAttempt.Job.RecipeDigest, DatasetManifestDigest: invalidAttempt.Job.DatasetManifestDigest, SplitManifestDigest: strings.Repeat("f", 64), ModelSpec: "yolo11n", TaskType: "yolo_detect", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64), Protocol: "training-worker-v1", Device: "cuda:0", Metrics: map[string]float64{"map50": 0.5}, Outputs: []service.TrainingReportOutput{{RelativePath: "weights/best.onnx", Role: "weights", Size: 4, SHA256: digestBytes([]byte("data"))}}}
	badReportBytes, err := json.Marshal(badReport)
	if err != nil {
		t.Fatal(err)
	}
	completeFakeTrainingFile(t, ctx, svc, ws, invalidClaim, "TRAINING_REPORT.json", "report", badReportBytes)
	completeFakeTrainingFile(t, ctx, svc, ws, invalidClaim, "weights/best.onnx", "weights", []byte("data"))
	invalidJobState, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: invalidJob.ID})
	if err != nil {
		t.Fatal(err)
	}
	artifactResponse := callTrainingWorkerAPI(t, workerAPI, http.MethodPost, "/jobs/"+invalidJob.ID.String()+"/complete", service.TrainingCompletion{Status: "succeeded", Version: invalidJobState.Version}, rotated, invalidAttempt.ClaimToken, "", http.StatusUnprocessableEntity)
	if artifactResponse.Code != http.StatusUnprocessableEntity || !strings.Contains(artifactResponse.Body.String(), "artifact_validation_failed") {
		t.Fatalf("invalid artifact HTTP response = %d %s", artifactResponse.Code, artifactResponse.Body.String())
	}
	failedJob, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: invalidJob.ID})
	if err != nil || failedJob.Status != "failed" || failedJob.ErrorCode != "artifact_validation_failed" {
		t.Fatalf("invalid artifact job state = %+v, %v", failedJob, err)
	}
	if failedJob.OutputAssetID.Valid || failedJob.OutputVersionID.Valid || dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE workspace_id=$1 AND object_key LIKE $2", scope.ws, "%/"+invalidJob.ID.String()+"/%") != 2 {
		t.Fatal("invalid artifacts were published or cleanup intents were missing")
	}

	rejectedJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	cancelOperation := uuid.NewString()
	cancelProposal, err := svc.ProposeCancel(ctx, ws, rejectedJob.ID, actor, "stop candidate", cancelOperation)
	if err != nil {
		t.Fatal(err)
	}
	beforeRetry, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: rejectedJob.ID})
	if err != nil {
		t.Fatal(err)
	}
	eventsBeforeRetry := trainingEvents.Load()
	if duplicate, retryErr := svc.ProposeCancel(ctx, ws, rejectedJob.ID, actor, "stop candidate", cancelOperation); retryErr != nil || duplicate.ID != cancelProposal.ID {
		t.Fatalf("idempotent cancel proposal = %+v, %v", duplicate, retryErr)
	}
	afterRetry, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: rejectedJob.ID})
	if err != nil || afterRetry.Version != beforeRetry.Version || trainingEvents.Load() != eventsBeforeRetry {
		t.Fatalf("cancel proposal retry changed version or emitted event: %v", err)
	}
	jobView, err := svc.JobView(ctx, rejectedJob)
	if err != nil || jobView.PendingCancelProposal == nil || jobView.PendingCancelProposal.ID != cancelProposal.ID {
		t.Fatalf("pending cancel proposal view = %+v, %v", jobView.PendingCancelProposal, err)
	}
	rejected, err := svc.DecideCancelProposal(ctx, ws, rejectedJob.ID, cancelProposal.ID, actor, false, cancelProposal.Version, false)
	if err != nil || rejected.Status != "queued" {
		t.Fatalf("reject cancel proposal = %+v, %v", rejected, err)
	}
	if _, err = svc.CancelJob(ctx, ws, rejectedJob.ID, actor, false, rejected.Version, "cleanup after test"); err != nil {
		t.Fatal(err)
	}
	confirmedJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	confirmedProposal, err := svc.ProposeCancel(ctx, ws, confirmedJob.ID, actor, "cancel queued job", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := svc.DecideCancelProposal(ctx, ws, confirmedJob.ID, confirmedProposal.ID, actor, false, confirmedProposal.Version, true)
	if err != nil || confirmed.Status != "cancelled" {
		t.Fatalf("confirm cancel proposal = %+v, %v", confirmed, err)
	}

	secondRegistration := service.TrainingWorkerRegistration{NodeName: "parallel-gpu-node", Labels: map[string]string{}, MaxParallelJobs: 1, Hardware: service.TrainingHardware{OrderedIndices: []int32{0}, GPUs: []service.TrainingGPU{{Index: 0, UUID: "gpu-parallel", MemoryBytes: 16 << 30, FreeMemoryBytes: 16 << 30}}, P2PMatrix: [][]bool{{true}}}}
	secondCredential, err := svc.RegisterWorker(ctx, ws, actor, secondRegistration)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Heartbeat(ctx, ws, secondCredential.Worker.ID, secondRegistration); err != nil {
		t.Fatal(err)
	}
	type concurrentArtifact struct {
		claim   service.TrainingClaim
		session service.TrainingArtifactSession
		content []byte
	}
	parallel := make([]concurrentArtifact, 0, 2)
	for _, workerID := range []pgtype.UUID{credential.Worker.ID, secondCredential.Worker.ID} {
		parallelJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
		claimedParallel, claimErr := svc.ClaimJob(ctx, ws, workerID)
		if claimErr != nil || claimedParallel.Job.ID != parallelJob.ID {
			t.Fatalf("parallel claim = %+v, %v", claimedParallel, claimErr)
		}
		parallelClaimID, parseErr := uuid.Parse(claimedParallel.ClaimToken)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		parallelClaim := service.TrainingClaim{WorkerID: workerID, JobID: parallelJob.ID, ClaimToken: uuidToPG(parallelClaimID)}
		if claimErr = advanceTrainingTestJobToRunning(ctx, svc, ws, parallelClaim); claimErr != nil {
			t.Fatal(claimErr)
		}
		content := []byte("data")
		session, sessionErr := svc.BeginArtifactUpload(ctx, ws, parallelClaim, service.TrainingArtifactSpec{RelativePath: "parallel.bin", Role: "metadata", Size: int64(len(content)), SHA256: digestBytes(content)})
		if sessionErr != nil {
			t.Fatal(sessionErr)
		}
		parallel = append(parallel, concurrentArtifact{claim: parallelClaim, session: session, content: content})
	}
	parallelErrors := make(chan error, 8)
	var parallelWait sync.WaitGroup
	for _, item := range parallel {
		parallelWait.Add(1)
		go func(item concurrentArtifact) {
			defer parallelWait.Done()
			if _, callErr := svc.Heartbeat(ctx, ws, item.claim.WorkerID, registration); callErr != nil {
				parallelErrors <- callErr
			}
			if _, callErr := svc.AppendLogs(ctx, ws, item.claim, []service.TrainingLogInput{{Sequence: 2, Level: "info", Stage: "parallel", Message: "parallel worker log"}}); callErr != nil {
				parallelErrors <- callErr
			}
			if _, callErr := svc.WriteArtifactPart(ctx, ws, item.claim, item.session.ID, 1, int64(len(item.content)), digestBytes(item.content), "bytes 0-3/4", strings.NewReader(string(item.content))); callErr != nil {
				parallelErrors <- callErr
			}
		}(item)
	}
	parallelWait.Add(1)
	go func() {
		defer parallelWait.Done()
		parallelErrors <- svc.ReclaimExpired(ctx)
	}()
	parallelWait.Wait()
	close(parallelErrors)
	for parallelErr := range parallelErrors {
		if parallelErr != nil {
			t.Fatalf("concurrent worker/reclaim operation failed: %v", parallelErr)
		}
	}
	parallelErrors = make(chan error, 3)
	parallelWait = sync.WaitGroup{}
	for _, item := range parallel {
		parallelWait.Add(1)
		go func(item concurrentArtifact) {
			defer parallelWait.Done()
			_, callErr := svc.CompleteArtifacts(ctx, ws, item.claim, item.session.ID)
			parallelErrors <- callErr
		}(item)
	}
	parallelWait.Add(1)
	go func() {
		defer parallelWait.Done()
		parallelErrors <- svc.ReclaimExpired(ctx)
	}()
	parallelWait.Wait()
	close(parallelErrors)
	for parallelErr := range parallelErrors {
		if parallelErr != nil {
			t.Fatalf("concurrent artifact seal/reclaim failed: %v", parallelErr)
		}
	}
	for _, item := range parallel {
		parallelJob, queryErr := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: item.claim.JobID})
		if queryErr != nil {
			t.Fatal(queryErr)
		}
		if _, queryErr = svc.CompleteJob(ctx, ws, item.claim, service.TrainingCompletion{Status: "failed", Version: parallelJob.Version}); queryErr != nil {
			t.Fatalf("finish parallel test job: %v", queryErr)
		}
	}
	exhaustedJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	if _, err = testPool.Exec(ctx, `UPDATE training_job SET max_attempts=1 WHERE workspace_id=$1 AND id=$2`, ws, exhaustedJob.ID); err != nil {
		t.Fatal(err)
	}
	exhaustedAttempt, err := svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || exhaustedAttempt.Job.ID != exhaustedJob.ID {
		t.Fatalf("claim exhausted-budget job = %+v, %v", exhaustedAttempt, err)
	}
	if _, err = testPool.Exec(ctx, `UPDATE training_job SET lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND id=$2`, ws, exhaustedJob.ID); err != nil {
		t.Fatal(err)
	}
	if err = svc.ReclaimExpired(ctx); err != nil {
		t.Fatal(err)
	}
	exhausted, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: exhaustedJob.ID})
	if err != nil || exhausted.Status != "failed" || exhausted.Version <= exhaustedAttempt.Job.Version {
		t.Fatalf("exhausted lease was not versioned and failed: %+v, %v", exhausted, err)
	}

	revokedJob := createTrainingTestJob(t, svc, ws, actor, recipe, true)
	claimResult, err = svc.ClaimJob(ctx, ws, credential.Worker.ID)
	if err != nil || claimResult.Job.ID != revokedJob.ID {
		t.Fatalf("claim before revoke = %+v, %v", claimResult, err)
	}
	claimUUID, err = uuid.Parse(claimResult.ClaimToken)
	if err != nil {
		t.Fatal(err)
	}
	revokedClaim := service.TrainingClaim{WorkerID: credential.Worker.ID, JobID: revokedJob.ID, ClaimToken: uuidToPG(claimUUID)}
	if _, err = svc.RevokeWorker(ctx, ws, credential.Worker.ID); err != nil {
		t.Fatal(err)
	}
	if got := trainingWorkerAuthStatus(testHandler, credential.Worker.ID, rotated.Worker.TokenGeneration, rotated.Token); got != http.StatusUnauthorized {
		t.Fatalf("revoked node token HTTP status = %d", got)
	}
	if got := trainingExecutionAuthStatus(testHandler, revokedClaim.JobID, claimResult.ExecutionToken); got != http.StatusUnauthorized {
		t.Fatalf("revoked execution token HTTP status = %d", got)
	}
	if _, err = svc.AuthenticateTrainingExecution(ctx, revokedClaim.JobID, claimResult.ExecutionToken); err == nil {
		t.Fatal("execution token authenticated after revoke")
	}
	revokedState, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: revokedClaim.JobID})
	if err != nil || revokedState.Status != "cancelling" || len(revokedState.AllocatedGpuIndices) != 0 || revokedState.ExecutionTokenHash != "" {
		t.Fatalf("revoke did not fence active job: %+v, %v", revokedState, err)
	}
	if err = svc.ReclaimExpired(ctx); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := svc.Queries.GetTrainingJob(ctx, db.GetTrainingJobParams{WorkspaceID: ws, ID: revokedClaim.JobID})
	if err != nil || reclaimed.Status != "cancelled" || reclaimed.Version <= revokedState.Version {
		t.Fatalf("reclaimed revoked job = %+v, %v", reclaimed, err)
	}

	if err = svc.Queries.DeleteWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"training_worker", "training_job", "training_job_metric", "training_job_log", "training_cancel_proposal", "training_artifact_upload", "training_artifact_upload_part"} {
		if count := dbfx.Count(t, "SELECT count(*) FROM "+table+" WHERE workspace_id=$1", scope.ws); count != 0 {
			t.Errorf("workspace deletion left %d row(s) in %s", count, table)
		}
	}
	for _, uploadID := range []string{partial.ID.String()} {
		if count := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE id=$1 AND workspace_id=$2 AND state='pending'", uploadID, scope.ws); count != 1 {
			t.Errorf("workspace deletion cleanup intents for upload %s = %d, want one pending intent", uploadID, count)
		}
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE id=$1", secondUpload.ID.String()); count != 0 {
		t.Fatalf("published upload received duplicate cleanup intent, count=%d", count)
	}
}

func trainingTestWorkerRouter(h *Handler) http.Handler {
	router := chi.NewRouter()
	router.Group(func(r chi.Router) {
		r.Use(h.TrainingWorkerAuth)
		r.Post("/register", h.TrainingWorkerHeartbeat)
		r.Post("/heartbeat", h.TrainingWorkerHeartbeat)
		r.Post("/claim", h.TrainingWorkerClaim)
		r.Post("/jobs/{jobId}/lease", h.TrainingWorkerLease)
		r.Post("/jobs/{jobId}/progress", h.TrainingWorkerStatus)
		r.Post("/jobs/{jobId}/metrics", h.TrainingWorkerMetrics)
		r.Post("/jobs/{jobId}/logs", h.TrainingWorkerLogs)
		r.Post("/jobs/{jobId}/complete", h.TrainingWorkerComplete)
	})
	router.Group(func(r chi.Router) {
		r.Use(h.TrainingExecutionAuth)
		r.Get("/jobs/{jobId}/inputs/manifest", h.TrainingWorkerDatasetManifest)
		r.Get("/jobs/{jobId}/inputs/files/{fileId}", h.TrainingWorkerDatasetFile)
		r.Post("/jobs/{jobId}/outputs/sessions", h.TrainingWorkerOutputSession)
		r.Post("/jobs/{jobId}/outputs/parts", h.TrainingWorkerOutputPart)
		r.Post("/jobs/{jobId}/outputs/complete", h.TrainingWorkerOutputComplete)
	})
	return router
}

func callTrainingWorkerAPI(t *testing.T, api http.Handler, method, path string, body any, credential service.TrainingWorkerCredential, claimToken, executionToken string, want int) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	if credential.Worker.ID.Valid {
		request.Header.Set("X-Training-Worker-ID", credential.Worker.ID.String())
		request.Header.Set("X-Training-Worker-Generation", fmt.Sprint(credential.Worker.TokenGeneration))
		request.Header.Set("Authorization", "Bearer "+credential.Token)
	}
	request.Header.Set("X-Training-Claim-Token", claimToken)
	request.Header.Set("X-Training-Execution-Token", executionToken)
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, want, response.Body.String())
	}
	return response
}

func completeTrainingFileHTTP(t *testing.T, api http.Handler, jobID pgtype.UUID, executionToken, relPath, role string, content []byte) {
	t.Helper()
	base := "/jobs/" + jobID.String() + "/outputs"
	response := callTrainingWorkerAPI(t, api, http.MethodPost, base+"/sessions", service.TrainingArtifactSpec{RelativePath: relPath, Role: role, Size: int64(len(content)), SHA256: digestBytes(content)}, service.TrainingWorkerCredential{}, "", executionToken, http.StatusCreated)
	var session service.TrainingArtifactSession
	if err := json.Unmarshal(response.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		request := httptest.NewRequest(http.MethodPost, base+"/parts?upload_id="+session.ID.String()+"&part_number=1", bytes.NewReader(content))
		request.Header.Set("X-Training-Execution-Token", executionToken)
		request.Header.Set("X-Training-Part-SHA256", digestBytes(content))
		request.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(content)-1, len(content)))
		response = httptest.NewRecorder()
		api.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("artifact part HTTP status=%d: %s", response.Code, response.Body.String())
		}
	}
	for i := 0; i < 2; i++ {
		callTrainingWorkerAPI(t, api, http.MethodPost, base+"/complete", map[string]any{"upload_id": session.ID.String()}, service.TrainingWorkerCredential{}, "", executionToken, http.StatusOK)
	}
}

func advanceTrainingTestJobToRunning(ctx context.Context, svc *service.TrainingService, ws pgtype.UUID, claim service.TrainingClaim) error {
	for _, status := range []string{"preparing", "running"} {
		if _, err := svc.AppendProgress(ctx, ws, claim, service.TrainingProgress{Status: status, Current: 0, Total: 1, Stage: status}); err != nil {
			return err
		}
	}
	return nil
}

func createVerifiedTrainingDataset(t *testing.T, scope assetTestScope, store *assetstore.Store) db.AssetVersion {
	t.Helper()
	ctx := context.Background()
	payload := []byte("synthetic reviewed dataset")
	digest := digestBytes(payload)
	sampleCount := int64(2)
	size := int64(len(payload))
	inputs := []service.AssetFileInput{
		{RelativePath: "images/a.jpg", Role: "image", SizeBytes: &size, SHA256: digest},
		{RelativePath: "images/b.jpg", Role: "image", SizeBytes: &size, SHA256: digest},
		{RelativePath: "labels/a.txt", Role: "label", SizeBytes: &size, SHA256: digest},
		{RelativePath: "labels/b.txt", Role: "label", SizeBytes: &size, SHA256: digest},
		{RelativePath: "annotations/metadata.json", Role: "annotation", SizeBytes: &size, SHA256: digest},
	}
	assets := &service.AssetService{Queries: testHandler.Queries, TxStarter: testPool}
	asset, version, err := assets.Register(ctx, parseUUID(scope.ws), parseUUID(scope.member), service.AssetCreateInput{Kind: "dataset", Name: "Training fixture dataset", OwnerID: scope.member, Version: service.AssetVersionInput{Label: "v1", SourceSummary: "Synthetic verified training fixture", Metadata: service.AssetMetadata{Format: "yolo", TaskType: "yolo_detect", Classes: []string{"object"}, SampleCount: &sampleCount}, Files: inputs}})
	if err != nil {
		t.Fatal(err)
	}
	transfer := &service.AssetTransferService{Queries: testHandler.Queries, TxStarter: testPool, Bytes: store, Policy: service.DefaultAssetStoragePolicy()}
	files, err := testHandler.Queries.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: parseUUID(scope.ws), AssetID: asset.ID, VersionID: version.ID, PageLimit: 10})
	if err != nil || len(files) != len(inputs) {
		t.Fatalf("dataset files = %+v, %v", files, err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := testHandler.Queries.WithTx(tx)
	for _, file := range files {
		receipt, err := transfer.StoreBytes(ctx, "training-test/"+uuid.NewString(), payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = q.CreateAssetObjectReceipt(ctx, db.CreateAssetObjectReceiptParams{ID: dbid.NewV7(), WorkspaceID: parseUUID(scope.ws), AssetID: asset.ID, VersionID: version.ID, FileID: file.ID, StoreID: receipt.StoreID, ObjectKey: receipt.Key, SizeBytes: receipt.Size, Sha256: receipt.SHA256}); err != nil {
			t.Fatal(err)
		}
		if err = q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{WorkspaceID: parseUUID(scope.ws), ID: file.ID, SizeBytes: pgInt64(receipt.Size), Sha256: pgText(receipt.SHA256)}); err != nil {
			t.Fatal(err)
		}
	}
	verified, err := service.RefreshAssetManifest(ctx, q, version)
	if err != nil || !verified.ManifestDigest.Valid {
		t.Fatalf("dataset manifest = %+v, %v", verified, err)
	}
	published, err := q.MarkAssetVersionPublishedWithReview(ctx, db.MarkAssetVersionPublishedWithReviewParams{WorkspaceID: parseUUID(scope.ws), AssetID: asset.ID, ID: version.ID, ManifestDigest: verified.ManifestDigest, ReviewStatus: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return published
}

func completeFakeTrainingFile(t *testing.T, ctx context.Context, svc *service.TrainingService, ws pgtype.UUID, claim service.TrainingClaim, relPath, role string, content []byte) {
	t.Helper()
	session, err := svc.BeginArtifactUpload(ctx, ws, claim, service.TrainingArtifactSpec{RelativePath: relPath, Role: role, Size: int64(len(content)), SHA256: digestBytes(content)})
	if err != nil {
		t.Fatal(err)
	}
	contentRange := fmt.Sprintf("bytes 0-%d/%d", len(content)-1, len(content))
	if len(content) == 0 {
		contentRange = "bytes */0"
	}
	if _, err = svc.WriteArtifactPart(ctx, ws, claim, session.ID, 1, int64(len(content)), digestBytes(content), contentRange, strings.NewReader(string(content))); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CompleteArtifacts(ctx, ws, claim, session.ID); err != nil {
		t.Fatal(err)
	}
}

func createTrainingTestJob(t *testing.T, svc *service.TrainingService, ws, actor pgtype.UUID, recipe []byte, autoQueue bool) db.TrainingJob {
	t.Helper()
	job, err := svc.ProposeJob(context.Background(), ws, actor, pgUUIDInvalid(), "member", service.TrainingProposalInput{Recipe: recipe, OperationID: uuid.NewString(), AutoQueue: autoQueue})
	if err != nil {
		t.Fatal(err)
	}
	if autoQueue {
		if job.Status != "queued" {
			t.Fatalf("auto_queue job status %s", job.Status)
		}
		return job
	}
	return job
}

func digestBytes(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func trainingHashForHandler(token string) string { return digestBytes([]byte(token)) }

func trainingWorkerAuthStatus(h *Handler, id pgtype.UUID, generation int32, token string) int {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("X-Training-Worker-ID", id.String())
	req.Header.Set("X-Training-Worker-Generation", fmt.Sprint(generation))
	req.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	h.TrainingWorkerAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(response, req)
	return response.Code
}

func TestTrainingWorkerAuthRejectsMissingWorkerIdentityAsUnauthorized(t *testing.T) {
	h := &Handler{Training: &service.TrainingService{}}
	validID := uuid.NewString()
	for _, testCase := range []struct {
		name          string
		id            string
		gen           string
		authorization string
	}{
		{name: "missing worker id"},
		{name: "malformed worker id", id: "not-a-uuid"},
		{name: "missing generation", id: validID, authorization: "Bearer token"},
		{name: "missing bearer token", id: validID, gen: "1"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/training-workers/v1/pretrained/manifest", nil)
			if testCase.id != "" {
				request.Header.Set("X-Training-Worker-ID", testCase.id)
			}
			if testCase.gen != "" {
				request.Header.Set("X-Training-Worker-Generation", testCase.gen)
			}
			if testCase.authorization != "" {
				request.Header.Set("Authorization", testCase.authorization)
			}
			response := httptest.NewRecorder()
			called := false
			h.TrainingWorkerAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "training_unauthorized") {
				t.Fatalf("auth response = %d %s, want 401 training_unauthorized", response.Code, response.Body.String())
			}
			if called {
				t.Fatal("pretrained handler ran before worker authentication")
			}
		})
	}
}

func TestTrainingWorkerAuthRejectsGenerationInt32Overflow(t *testing.T) {
	h := &Handler{Training: &service.TrainingService{}}
	request := httptest.NewRequest(http.MethodGet, "/api/training-workers/v1/pretrained/manifest", nil)
	request.Header.Set("X-Training-Worker-ID", uuid.NewString())
	request.Header.Set("X-Training-Worker-Generation", "4294967297")
	request.Header.Set("Authorization", "Bearer token")
	response := httptest.NewRecorder()
	called := false
	h.TrainingWorkerAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "training_unauthorized") {
		t.Fatalf("overflow generation response = %d %s, want 401 training_unauthorized", response.Code, response.Body.String())
	}
	if called {
		t.Fatal("pretrained handler ran with an overflowing token generation")
	}
}

func trainingExecutionAuthStatus(h *Handler, jobID pgtype.UUID, token string) int {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("jobId", jobID.String())
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeContext))
	req.Header.Set("X-Training-Execution-Token", token)
	response := httptest.NewRecorder()
	h.TrainingExecutionAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(response, req)
	return response.Code
}

func pgUUIDInvalid() pgtype.UUID { return pgtype.UUID{} }

func pgInt64(value int64) pgtype.Int8 { return pgtype.Int8{Int64: value, Valid: true} }

func pgText(value string) pgtype.Text { return pgtype.Text{String: value, Valid: true} }
