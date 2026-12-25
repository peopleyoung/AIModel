package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestRenderTrainingInstallScriptIsSingleUseBootstrapOnly(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	script := renderTrainingInstallScript("https://platform.example", code, "/srv/custom-training")
	for _, fragment := range []string{
		"set -euo pipefail", "nvidia-smi", "docker compose", "/bootstrap/exchange?code=$BOOTSTRAP_CODE",
		"chmod", "TRAINING_WORKER_TOKEN", "TRAINING_ALLOW_NETWORK: \"false\"", "docker load", "sha256",
		"driver: nvidia", "count: all", "capabilities: [gpu]",
		"GPU_CSV=", "docker info --format", "TRAINING_MAX_PARALLEL_JOBS=", "TRAINING_HOST_DATA_DIR='/srv/custom-training'",
	} {
		if !strings.Contains(script, fragment) {
			t.Errorf("install script missing %q", fragment)
		}
	}
	if strings.Contains(script, "ssh_password") || strings.Contains(script, "private_key") {
		t.Fatal("install script contains SSH credentials")
	}
}

func TestRenderTrainingInstallScriptComposeHasGPUAndLogRotation(t *testing.T) {
	script := renderTrainingInstallScript("https://platform.example", strings.Repeat("a", 64), "/srv/custom-training")
	composeStart := strings.Index(script, `cat > "$DEPLOY_DIR/docker-compose.worker.yml"`)
	if composeStart < 0 {
		t.Fatal("install script does not write the worker compose file")
	}
	compose := script[composeStart:]
	for _, fragment := range []string{
		"deploy:", "driver: nvidia", "count: all", "capabilities: [gpu]",
		"logging:", "driver: json-file", `max-size: "20m"`, `max-file: "5"`,
	} {
		if !strings.Contains(compose, fragment) {
			t.Errorf("install script compose missing %q", fragment)
		}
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
