package nuwa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	testExtractionID = "00000000-0000-4000-8000-000000000011"
	testWorkspaceID  = "00000000-0000-4000-8000-000000000001"
	testBuildID      = "00000000-0000-4000-8000-000000000012"
	testOperationID  = "00000000-0000-4000-8000-000000000013"
	testInputDigest  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func TestPrivateExtractionDirectoryRejectsSharedAndSymlinkDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed Nuwa process currently targets POSIX hosts")
	}

	root := filepath.Join(t.TempDir(), "private-root")
	work, err := privateExtractionDirectory(root, testWorkspaceID, testExtractionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, filepath.Dir(work), work} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("directory %s mode = %v, err = %v", path, info, err)
		}
	}

	if err := os.Chmod(filepath.Dir(work), 0750); err != nil {
		t.Fatal(err)
	}
	if _, err := privateExtractionDirectory(root, testWorkspaceID, testExtractionID); err == nil {
		t.Fatal("shared workspace directory was accepted")
	}

	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := privateExtractionDirectory(link, testWorkspaceID, testExtractionID); err == nil {
		t.Fatal("symlinked extraction root was accepted")
	}
}

func TestExtractionProcessValidatesManagedEntryPointAndBindsResponse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed Nuwa process currently targets POSIX hosts")
	}
	t.Setenv("MULTICA_TOKEN", "business-canary")
	t.Setenv("DSH_MULTICA_MODEL_TOKEN", "model-canary")
	t.Setenv("PYTHONPATH", "/untrusted-python")

	root := fakeDistribution(t, `
[ -z "$MULTICA_TOKEN$DSH_MULTICA_MODEL_TOKEN$PYTHONPATH" ] || exit 11
[ "$1" = "-I" ] && [ "$2" = "-B" ] && [ "$4" = "$HOME" ] && [ "$HOME" = "$TMPDIR" ] || exit 12
IFS= read -r payload
printf '{"id":"`+testExtractionID+`","build_id":"`+testBuildID+`","operation_id":"`+testOperationID+`","input_digest":"`+testInputDigest+`","state":"blocked","engine_version":"0.9.8.4","metamodel":"nuwa-six-model-v1","error_code":"tokenizer_dependency_missing","stages":[],"cards":[],"artifacts":[],"gaps":[]}'
`)
	process, err := NewExtractionProcess(root, filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	report, err := process.Call(context.Background(), ExtractionRequest{
		Action: "submit", ID: testExtractionID, WorkspaceID: testWorkspaceID,
		BuildID: testBuildID, OperationID: testOperationID, InputDigest: testInputDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.State != "blocked" || report.ErrorCode != "tokenizer_dependency_missing" {
		t.Fatalf("unexpected extraction report: %+v", report)
	}

	process.Distribution = t.TempDir()
	if _, err := process.Call(context.Background(), ExtractionRequest{
		Action: "query", ID: testExtractionID, WorkspaceID: testWorkspaceID,
		BuildID: testBuildID, OperationID: testOperationID, InputDigest: testInputDigest,
	}); err == nil {
		t.Fatal("distribution without a hashed extraction entry point was accepted")
	}
}

func TestExtractionProcessRejectsMalformedIdentityAndResponse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed Nuwa process currently targets POSIX hosts")
	}
	root := fakeDistribution(t, `cat >/dev/null; printf '{"state":"blocked"}'`)
	process, err := NewExtractionProcess(root, filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	request := ExtractionRequest{Action: "query", ID: testExtractionID, WorkspaceID: testWorkspaceID,
		BuildID: testBuildID, OperationID: testOperationID, InputDigest: testInputDigest}
	request.ID = "../outside"
	if _, err := process.Call(context.Background(), request); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("invalid identity result = %v", err)
	}
	request.ID = testExtractionID
	if _, err := process.Call(context.Background(), request); err == nil || !strings.Contains(err.Error(), "response") {
		t.Fatalf("unbound response result = %v", err)
	}
}

func TestExtractionProcessDoesNotDriveEmbeddingAfterProtocolFailure(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	gateway, err := NewEmbeddingGateway(EmbeddingGatewayConfig{URL: server.URL, Model: "semantic", Revision: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	job := EmbeddingJob{ID: testOperationID, Model: "semantic", Revision: "r1", GatewayID: gateway.Identity().GatewayID,
		InputDigest: "14366828eb12f3bd0104625f3cbd2a3c9212d6660afd7152f47e47315efeb4d9", State: "queued"}
	raw, err := json.Marshal(map[string]any{
		"id": testExtractionID, "build_id": testBuildID, "operation_id": testOperationID, "input_digest": testInputDigest,
		"state": "blocked", "engine_version": "0.9.8.4", "metamodel": "nuwa-six-model-v1", "error_code": "embedding_input_changed",
		"stages": []ExtractionStage{}, "cards": []ExtractionCard{}, "artifacts": []ExtractionArtifact{}, "gaps": []string{"embedding_input_changed"},
		"embedding": job, "embedding_request": EmbeddingRequest{EmbeddingJob: job, Terms: []string{"维修工单", "负责人"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	root := fakeDistribution(t, "cat >/dev/null\ncat <<'NUWA_TEST_RECEIPT'\n"+string(raw)+"\nNUWA_TEST_RECEIPT\n")
	process, err := NewExtractionProcess(root, filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	process.EmbeddingGateway = gateway
	report, err := process.Call(context.Background(), ExtractionRequest{Action: "query", ID: testExtractionID, WorkspaceID: testWorkspaceID,
		BuildID: testBuildID, OperationID: testOperationID, InputDigest: testInputDigest})
	if err != nil || report.ErrorCode != "embedding_input_changed" || requests != 0 {
		t.Fatalf("protocol failure drove the gateway: requests=%d, report=%+v, err=%v", requests, report, err)
	}
}
