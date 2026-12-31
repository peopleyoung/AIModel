package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestRenderTrainingInstallScriptIsSingleUseBootstrapOnly(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	script := renderTrainingInstallScript("https://platform.example", code, "/srv/custom-training")
	for _, fragment := range []string{
		"set -euo pipefail", "nvidia-smi", "docker compose", "/bootstrap/exchange?code=$BOOTSTRAP_CODE_URLENCODED",
		"chmod", "TRAINING_WORKER_TOKEN", "TRAINING_ALLOW_NETWORK: \"false\"", "docker load", "sha256",
		`--env-file "$DEPLOY_DIR/.env.worker"`, "BOOTSTRAP_CODE_URLENCODED",
		"GPU_CSV=", "docker info --format", "TRAINING_MAX_PARALLEL_JOBS=", "TRAINING_HOST_DATA_DIR='/srv/custom-training'",
	} {
		if !strings.Contains(script, fragment) {
			t.Errorf("install script missing %q", fragment)
		}
	}
	composeCommand := `docker compose -f "$DEPLOY_DIR/docker-compose.worker.yml" --env-file "$DEPLOY_DIR/.env.worker" up -d`
	if strings.Count(script, "docker compose") != 1 || !strings.Contains(script, composeCommand) {
		t.Fatalf("install script compose command must pass .env.worker before up -d, got %q", strings.Split(script, "\n"))
	}
	if strings.Contains(script, "ssh_password") || strings.Contains(script, "private_key") {
		t.Fatal("install script contains SSH credentials")
	}
}

func TestTrainingInstallScriptWritesEnvFromBootstrapResponseJSON(t *testing.T) {
	response := service.TrainingWorkerBootstrapResponse{
		WorkerID:                   pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, Valid: true},
		Generation:                 3,
		Token:                      "worker-token-$HOME-'quoted'",
		PlatformBaseURL:            "https://platform.test/base path",
		WorkerImage:                "registry.test/worker:stable",
		RuntimeImage:               "registry.test/runtime:stable",
		OfflineBundlesAvailable:    true,
		PretrainedWeightsAvailable: true,
		HostDataDir:                "/srv/training #1",
		NodeName:                   "gpu node #1 $HOME 'quoted' \\ path",
		Labels:                     nil,
		MaxParallelJobs:            2,
	}
	responseJSON, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal bootstrap response: %v", err)
	}
	var responseFields map[string]json.RawMessage
	if err := json.Unmarshal(responseJSON, &responseFields); err != nil {
		t.Fatalf("decode bootstrap response fields: %v", err)
	}
	for _, key := range []string{"worker_id", "generation", "token", "platform_base_url", "worker_image", "runtime_image", "offline_bundles_available", "pretrained_weights_available", "host_data_dir", "node_name", "labels", "max_parallel_jobs"} {
		if _, ok := responseFields[key]; !ok {
			t.Errorf("TrainingWorkerBootstrapResponse JSON is missing %q", key)
		}
	}
	if _, ok := responseFields["platform_public_url"]; ok {
		t.Fatal("bootstrap exchange response unexpectedly contains platform_public_url")
	}

	deployDir := t.TempDir()
	command := exec.Command("python3", "-c", trainingWorkerEnvWriterPython)
	command.Env = append(os.Environ(), "RESPONSE="+string(responseJSON), "DEPLOY_DIR="+deployDir, "DOCKER_GID=998")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("bootstrap response env writer failed: %v\n%s", err, output)
	}
	envBytes, err := os.ReadFile(filepath.Join(deployDir, ".env.worker"))
	if err != nil {
		t.Fatalf("read generated .env.worker: %v", err)
	}
	content := string(envBytes)
	for _, key := range []string{
		"PLATFORM_BASE_URL", "TRAINING_WORKER_IMAGE", "TRAINING_WORKER_ID", "TRAINING_WORKER_GENERATION",
		"TRAINING_WORKER_TOKEN", "TRAINING_WORKER_NODE_NAME", "TRAINING_RUNTIME_IMAGE", "TRAINING_HOST_DATA_DIR",
		"TRAINING_MAX_PARALLEL_JOBS", "DOCKER_GID", "TRAINING_WORKER_LABELS",
	} {
		if !strings.Contains(content, key+"=") {
			t.Errorf("generated .env.worker is missing required key %s", key)
		}
	}
	for _, expected := range []string{
		`PLATFORM_BASE_URL="https://platform.test/base path"`,
		`TRAINING_WORKER_TOKEN="worker-token-$$HOME-'quoted'"`,
		`TRAINING_WORKER_NODE_NAME="gpu node #1 $$HOME 'quoted' \\ path"`,
		`TRAINING_HOST_DATA_DIR="/srv/training #1"`,
		`TRAINING_WORKER_LABELS=""`,
	} {
		if !strings.Contains(content, expected+"\n") {
			t.Errorf("generated .env.worker does not preserve expected value %s", expected)
		}
	}
}

func TestTrainingWorkerEnvWriterRejectsNonObjectLabelsWithoutPartialFile(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		labels  json.RawMessage
		wantErr bool
	}{
		{name: "null labels are accepted", labels: json.RawMessage("null")},
		{name: "array labels are rejected", labels: json.RawMessage("[]"), wantErr: true},
		{name: "string labels are rejected", labels: json.RawMessage(`""`), wantErr: true},
		{name: "number labels are rejected", labels: json.RawMessage("0"), wantErr: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			response := map[string]any{
				"worker_id": "worker-1", "generation": 3, "token": "worker-token",
				"platform_base_url": "https://platform.test", "worker_image": "worker:stable",
				"node_name": "gpu-node", "runtime_image": "runtime:stable",
				"host_data_dir": "/srv/training", "max_parallel_jobs": 1,
				"labels": testCase.labels,
			}
			responseJSON, err := json.Marshal(response)
			if err != nil {
				t.Fatalf("marshal bootstrap response: %v", err)
			}
			deployDir := t.TempDir()
			command := exec.Command("python3", "-c", trainingWorkerEnvWriterPython)
			command.Env = append(os.Environ(), "RESPONSE="+string(responseJSON), "DEPLOY_DIR="+deployDir, "DOCKER_GID=998")
			output, runErr := command.CombinedOutput()
			if testCase.wantErr {
				if runErr == nil {
					t.Fatal("Python writer accepted a non-object labels value")
				}
				if _, statErr := os.Stat(filepath.Join(deployDir, ".env.worker")); !os.IsNotExist(statErr) {
					t.Fatalf("Python writer left a partial .env.worker, stat error=%v, output=%s", statErr, output)
				}
				return
			}
			if runErr != nil {
				t.Fatalf("Python writer rejected null labels: %v\n%s", runErr, output)
			}
			if _, err := os.Stat(filepath.Join(deployDir, ".env.worker")); err != nil {
				t.Fatalf("Python writer did not create .env.worker for null labels: %v", err)
			}
		})
	}
}

func TestTrainingHTTPErrorDoesNotWriteForCancelledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodGet, "/training/workers/onboarding", nil).WithContext(ctx)
	response := httptest.NewRecorder()

	trainingHTTPError(response, pgx.ErrNoRows, request)

	if response.Body.Len() != 0 || response.Code != http.StatusOK {
		t.Fatalf("cancelled request error response = %d %q, expected no response write", response.Code, response.Body.String())
	}
}

func TestTrainingHTTPErrorMapsContextErrorsForActiveRequest(t *testing.T) {
	for _, testCase := range []struct {
		name string
		err  error
		want int
	}{
		{name: "internal cancellation", err: context.Canceled, want: http.StatusInternalServerError},
		{name: "internal deadline", err: context.DeadlineExceeded, want: http.StatusGatewayTimeout},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/training/workers/onboarding", nil)
			response := httptest.NewRecorder()
			trainingHTTPError(response, testCase.err, request)
			if response.Code != testCase.want || response.Body.Len() == 0 {
				t.Fatalf("active request error response = %d %q, want non-empty status %d", response.Code, response.Body.String(), testCase.want)
			}
		})
	}
}

func TestWorkspaceMemberLookupDoesNotReportNotFoundForCancelledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	request.Header.Set("X-User-ID", "00000000-0000-4000-8000-000000000001")
	response := httptest.NewRecorder()

	_, ok := (&Handler{}).requireWorkspaceMember(response, request, "00000000-0000-4000-8000-000000000002", "workspace not found")

	if ok || response.Body.Len() != 0 || response.Code != http.StatusOK {
		t.Fatalf("cancelled workspace lookup = ok %v, response %d %q, expected no response write", ok, response.Code, response.Body.String())
	}
}

func TestWorkspaceMemberLookupPreservesNotFoundForActiveInvalidWorkspace(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-User-ID", "00000000-0000-4000-8000-000000000001")
	response := httptest.NewRecorder()

	_, ok := (&Handler{}).requireWorkspaceMember(response, request, "invalid-workspace-id", "workspace not found")

	if ok || response.Code != http.StatusNotFound || response.Body.Len() == 0 {
		t.Fatalf("active workspace lookup = ok %v, response %d %q, want baseline 404", ok, response.Code, response.Body.String())
	}
}

func TestTrainingHTTPErrorLogsRequestIDAndRedactsCredentials(t *testing.T) {
	var logOutput bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logOutput, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	request := httptest.NewRequest(http.MethodGet, "/training/workers/onboarding", nil)
	request = request.WithContext(context.WithValue(request.Context(), chimw.RequestIDKey, "training-request-123"))
	sshPassword := "ssh-password-never-log"
	bootstrapCode := "bootstrap-code-never-log"
	privateKeyPayload := "private-key-payload-never-log"

	response := httptest.NewRecorder()
	trainingHTTPError(response, errors.New("unexpected failure ssh_password=\""+sshPassword+"\"\nbootstrap_code=\""+bootstrapCode+"\"\nssh_private_key=-----BEGIN OPENSSH PRIVATE KEY-----\n"+privateKeyPayload+"\n-----END OPENSSH PRIVATE KEY-----"), request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("internal error response status = %d, want 500", response.Code)
	}
	var entry map[string]any
	if err := json.Unmarshal(logOutput.Bytes(), &entry); err != nil {
		t.Fatalf("decode structured training error log: %v\n%s", err, logOutput.String())
	}
	if entry["request_id"] != "training-request-123" {
		t.Fatalf("logged request_id = %#v", entry["request_id"])
	}
	if entry["error_type"] != "*errors.errorString" {
		t.Fatalf("logged error_type = %#v", entry["error_type"])
	}
	if strings.Contains(logOutput.String(), sshPassword) || strings.Contains(logOutput.String(), bootstrapCode) || strings.Contains(logOutput.String(), privateKeyPayload) {
		t.Fatalf("structured error log leaked credentials: %s", logOutput.String())
	}
	if !strings.Contains(logOutput.String(), "ssh_password=") || !strings.Contains(logOutput.String(), "bootstrap_code=[redacted]") || !strings.Contains(logOutput.String(), "ssh_private_key=[redacted]") {
		t.Fatalf("structured error log does not retain safely redacted diagnostics: %s", logOutput.String())
	}
}

func TestTrainingHTTPErrorRedactsPasswordSuffixesAndIncompletePrivateKeys(t *testing.T) {
	var logOutput bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logOutput, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	for _, testCase := range []struct {
		name    string
		message string
		secrets []string
	}{
		{name: "comma suffix", message: "ssh_password=firstpart,secondpart", secrets: []string{"secondpart"}},
		{name: "space suffix", message: "ssh_password=firstpart secondpart", secrets: []string{"secondpart"}},
		{name: "password key suffix", message: "password=firstpart,password-tail-never-log", secrets: []string{"password-tail-never-log"}},
		{name: "escaped quote suffix", message: `ssh_password="pa\"ss word"`, secrets: []string{"ss word"}},
		{name: "multiline incomplete PEM", message: "-----BEGIN RSA PRIVATE KEY-----\nBASE64MULTILINEBODYNEVERLOG", secrets: []string{"BASE64MULTILINEBODYNEVERLOG"}},
		{name: "single-line incomplete PEM", message: "-----BEGIN PRIVATE KEY-----BASE64BODYLINENOEND", secrets: []string{"BASE64BODYLINENOEND"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			logOutput.Reset()
			response := httptest.NewRecorder()
			trainingHTTPError(response, errors.New(testCase.message), httptest.NewRequest(http.MethodGet, "/", nil))
			if response.Code != http.StatusInternalServerError {
				t.Fatalf("response status = %d, want 500", response.Code)
			}
			for _, secret := range testCase.secrets {
				if strings.Contains(logOutput.String(), secret) {
					t.Fatalf("structured error log leaked %q: %s", secret, logOutput.String())
				}
			}
		})
	}
}

func TestRenderTrainingInstallScriptComposeSupportsCPUNodes(t *testing.T) {
	script := renderTrainingInstallScript("https://platform.example", strings.Repeat("a", 64), "/srv/custom-training")
	composeStart := strings.Index(script, `cat > "$DEPLOY_DIR/docker-compose.worker.yml"`)
	if composeStart < 0 {
		t.Fatal("install script does not write the worker compose file")
	}
	compose := script[composeStart:]
	for _, fragment := range []string{
		"services:", "training-worker:", "TRAINING_ALLOW_NETWORK: \"false\"",
		"logging:", "driver: json-file", `max-size: "20m"`, `max-file: "5"`,
	} {
		if !strings.Contains(compose, fragment) {
			t.Errorf("install script compose missing %q", fragment)
		}
	}
	if strings.Contains(strings.ToLower(compose), "nvidia") {
		t.Fatal("worker compose must remain usable on CPU-only nodes without NVIDIA runtime")
	}
}

func TestTrainingManagedManifestEndpointsServeConfiguredFiles(t *testing.T) {
	images := t.TempDir()
	pretrained := t.TempDir()
	imageManifest := "{\"schema_version\":1,\"images\":[]}"
	weightsManifest := "{\"schema_version\":1,\"weights\":[]}"
	if err := os.WriteFile(filepath.Join(images, "IMAGES_MANIFEST.json"), []byte(imageManifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pretrained, "PRETRAINED_WEIGHTS_MANIFEST.json"), []byte(weightsManifest), 0600); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{Training: &service.TrainingService{Onboarding: service.TrainingOnboardingConfig{ImageBundlesDir: images, PretrainedDir: pretrained}}}
	requestContext := context.WithValue(context.Background(), trainingWorkerContextKey{}, trainingWorkerIdentity{})
	for _, testCase := range []struct {
		name   string
		handle http.HandlerFunc
		want   string
	}{
		{name: "images", handle: handler.TrainingImageBundleManifest, want: imageManifest},
		{name: "pretrained", handle: handler.TrainingPretrainedManifest, want: weightsManifest},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/manifest", nil).WithContext(requestContext)
			testCase.handle(recorder, request)
			if recorder.Code != http.StatusOK || recorder.Body.String() != testCase.want {
				t.Fatalf("manifest response = %d %q, want 200 %q", recorder.Code, recorder.Body.String(), testCase.want)
			}
		})
	}
}

func TestRenderTrainingInstallScriptHasValidShellSyntax(t *testing.T) {
	script := renderTrainingInstallScript("https://platform.example", strings.Repeat("a", 64), "/srv/custom-training")
	command := exec.Command("bash", "-n")
	command.Stdin = strings.NewReader(script)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("rendered install script has invalid shell syntax: %v\n%s", err, output)
	}
}

func TestSafeTrainingManagedFilenameRejectsTraversal(t *testing.T) {
	for _, filename := range []string{"../secret", "..\\secret", "/etc/passwd", "", ".", "..", "a..b"} {
		if safeTrainingManagedFilename(filename) {
			t.Errorf("accepted unsafe managed filename %q", filename)
		}
	}
	if !safeTrainingManagedFilename("worker.tar.gz") {
		t.Fatal("rejected a safe managed filename")
	}
}

func TestServeTrainingManagedFileRejectsSymlinkFiles(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.tar.gz")
	if err := os.WriteFile(outside, []byte("secret managed content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "bundle.tar.gz")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/bundles/images/bundle.tar.gz", nil)
	recorder := httptest.NewRecorder()
	serveTrainingManagedFile(recorder, request, root, "bundle.tar.gz")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("symlink response status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
	if strings.Contains(recorder.Body.String(), "secret managed content") {
		t.Fatal("managed file endpoint served symlink target content")
	}
}

func TestServeTrainingManagedFileRejectsSymlinkRoot(t *testing.T) {
	rootParent := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "bundle.tar.gz"), []byte("secret root target content"), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(rootParent, "managed-root")
	if err := os.Symlink(target, root); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/bundles/images/bundle.tar.gz", nil)
	recorder := httptest.NewRecorder()
	serveTrainingManagedFile(recorder, request, root, "bundle.tar.gz")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("symlink root response status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
	if strings.Contains(recorder.Body.String(), "secret root target content") {
		t.Fatal("managed file endpoint served content through a symlink root")
	}
}

func TestServeTrainingManagedFileAllowsIntermediateRootSymlink(t *testing.T) {
	parent := t.TempDir()
	realRoot := filepath.Join(parent, "real-root")
	if err := os.Mkdir(realRoot, 0700); err != nil {
		t.Fatal(err)
	}
	managedRoot := filepath.Join(realRoot, "managed")
	if err := os.Mkdir(managedRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managedRoot, "bundle.tar.gz"), []byte("managed archive payload"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "intermediate-alias")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/bundles/images/bundle.tar.gz", nil)
	recorder := httptest.NewRecorder()
	serveTrainingManagedFile(recorder, request, filepath.Join(alias, "managed"), "bundle.tar.gz")
	if recorder.Code != http.StatusOK || recorder.Body.String() != "managed archive payload" {
		t.Fatalf("intermediate symlink response = %d %q", recorder.Code, recorder.Body.String())
	}
}

func TestServeTrainingManagedFileRejectsSymlinkReplacementAndServesRanges(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.tar.gz")
	if err := os.WriteFile(outside, []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside.tar.gz")
	if err := os.WriteFile(inside, []byte("managed archive payload"), 0600); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(root, "bundle.tar.gz")
	if err := os.Symlink(inside, managed); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/bundles/images/bundle.tar.gz", nil)
	recorder := httptest.NewRecorder()
	serveTrainingManagedFile(recorder, request, root, "bundle.tar.gz")
	if recorder.Code != http.StatusNotFound || strings.Contains(recorder.Body.String(), "managed archive payload") || strings.Contains(recorder.Body.String(), "outside secret") {
		t.Fatalf("symlink response = %d %q", recorder.Code, recorder.Body.String())
	}
	if err := os.Remove(managed); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managed, []byte("managed archive payload"), 0600); err != nil {
		t.Fatal(err)
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, "/bundles/images/bundle.tar.gz", nil)
	rangeRequest.Header.Set("Range", "bytes=8-14")
	rangeRecorder := httptest.NewRecorder()
	serveTrainingManagedFile(rangeRecorder, rangeRequest, root, "bundle.tar.gz")
	if rangeRecorder.Code != http.StatusPartialContent || rangeRecorder.Body.String() != "archive" || rangeRecorder.Header().Get("Content-Range") != "bytes 8-14/23" {
		t.Fatalf("range response = %d %q %q", rangeRecorder.Code, rangeRecorder.Body.String(), rangeRecorder.Header().Get("Content-Range"))
	}
}

func TestTrainingWorkerOnboardingDelete(t *testing.T) {
	ctx := t.Context()
	scope := newAssetTestScope(t)
	ws := parseUUID(scope.ws)
	svc := &service.TrainingService{Queries: testHandler.Queries, TxStarter: testPool}
	previous := testHandler.Training
	testHandler.Training = svc
	t.Cleanup(func() { testHandler.Training = previous })
	dbfx.Cleanup(t, "DELETE FROM training_worker_onboarding WHERE workspace_id=$1", scope.ws)
	dbfx.Cleanup(t, "DELETE FROM training_worker WHERE workspace_id=$1", scope.ws)

	row, code, err := svc.CreateTrainingWorkerOnboarding(ctx, ws, parseUUID(scope.owner), service.TrainingOnboardingRequest{Mode: "command", NodeName: "node"})
	if err != nil {
		t.Fatal(err)
	}
	remove := func(scope assetTestScope, user, id string, want int) {
		t.Helper()
		req := scope.request("DELETE", "/training/workers/onboarding/"+id, user, nil, "onboardingId", id)
		testutil.Call(t, testHandler.TrainingWorkerOnboardingDelete, req).Want(want)
	}
	id := row.ID.String()
	remove(scope, scope.owner, "invalid", http.StatusBadRequest)
	remove(scope, scope.owner, id, http.StatusConflict)
	ssh := dbfx.Insert(t, "training_worker_onboarding", testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": scope.ws, "created_by": scope.owner,
		"mode": "ssh", "state": "running",
	})
	remove(scope, scope.owner, ssh, http.StatusConflict)
	credential, err := svc.ExchangeTrainingWorkerBootstrap(ctx, code, service.TrainingWorkerBootstrapRegistration{Hostname: "node"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Heartbeat(ctx, ws, credential.WorkerID, service.TrainingWorkerRegistration{NodeName: "node", Labels: map[string]string{}, MaxParallelJobs: 1}); err != nil {
		t.Fatal(err)
	}
	other := newAssetTestScope(t)
	remove(other, other.owner, id, http.StatusNotFound)
	remove(scope, scope.member, id, http.StatusForbidden)
	remove(scope, scope.owner, id, http.StatusNoContent)
	remove(scope, scope.owner, id, http.StatusNotFound)
	dbfx.Exec(t, "UPDATE training_worker_onboarding SET state='failed' WHERE workspace_id=$1 AND id=$2", scope.ws, ssh)
	remove(scope, scope.owner, ssh, http.StatusNoContent)
	worker, err := svc.AuthenticateWorker(ctx, credential.WorkerID, credential.Generation, credential.Token)
	if err != nil || worker.State != "active" || !worker.LastHeartbeatAt.Valid {
		t.Fatalf("worker after history deletion: state=%q, heartbeat=%v, err=%v", worker.State, worker.LastHeartbeatAt.Valid, err)
	}

	cancelled := dbfx.Insert(t, "training_worker_onboarding", testutil.Cols{
		"id": testutil.Raw("gen_random_uuid()"), "workspace_id": scope.ws, "created_by": scope.owner,
		"mode": "ssh", "state": "cancelled", "error_message": "token_revoke_pending",
	})
	remove(scope, scope.owner, cancelled, http.StatusConflict)
	dbfx.Exec(t, "UPDATE training_worker_onboarding SET error_message='' WHERE workspace_id=$1 AND id=$2", scope.ws, cancelled)
	remove(scope, scope.owner, cancelled, http.StatusNoContent)
}
