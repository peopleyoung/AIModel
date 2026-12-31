package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseTrainingMetricsReadsAllStructuredLines(t *testing.T) {
	raw := "{\"sequence\":4,\"epoch\":1,\"split\":\"val\",\"metric_name\":\"map50\",\"metric_value\":0.7}\nnoise\n{\"sequence\":5,\"epoch\":1,\"split\":\"val\",\"metric_name\":\"precision\",\"metric_value\":0.8}"
	metrics := parseTrainingMetrics(raw, 0)
	if len(metrics) != 2 || metrics[0].Name != "map50" || metrics[1].Name != "precision" {
		t.Fatalf("metrics = %#v", metrics)
	}
}

func TestIncrementalDockerLogLinesPreservesStderrAndDropsReportedTimestamps(t *testing.T) {
	output := dockerLogOutput{
		stdout: "2026-01-01T00:00:00Z old\n2026-01-01T00:00:02Z new\n",
		stderr: "2026-01-01T00:00:01Z traceback\nplain stderr message\n",
	}
	lines, newest := incrementalDockerLogLines(output, "2026-01-01T00:00:00Z")
	if len(lines) != 3 || lines[0].message != "plain stderr message" || !lines[0].stderr ||
		lines[1].message != "traceback" || !lines[1].stderr || lines[2].message != "new" ||
		lines[2].stderr || newest != "2026-01-01T00:00:02Z" {
		t.Fatalf("lines=%#v newest=%q", lines, newest)
	}
}

func TestSplitLogMessageCapsChunkSize(t *testing.T) {
	parts := splitLogMessage("abcdef", 2)
	if len(parts) != 3 || len(parts[0]) > 2 || len(parts[1]) > 2 || len(parts[2]) > 2 {
		t.Fatalf("parts = %#v", parts)
	}
}

func TestTrainingContainerFailureMessageIncludesExitAndErrorSummary(t *testing.T) {
	waitErr := fmt.Errorf("training container exited with code 1")
	message := trainingContainerFailureMessage(waitErr, "error_code=dataset_error: missing path /var/lib/aimodel/training/view/images/val")
	for _, want := range []string{"exited with code 1", "dataset_error", "<view>/images/val"} {
		if !strings.Contains(message, want) {
			t.Errorf("failure message %q does not contain %q", message, want)
		}
	}
	if len([]rune(message)) > 1000 {
		t.Fatalf("failure message has %d runes, want at most 1000", len([]rune(message)))
	}
}

func TestTrainingContainerLogLevelAndErrorSummary(t *testing.T) {
	summary := &trainingContainerLogSummary{}
	for _, item := range []struct {
		line  trainingContainerLogLine
		level string
	}{
		{trainingContainerLogLine{message: `{"error_code":"earlier"}`}, "error"},
		{trainingContainerLogLine{message: `{"error_code":"missing_data","error_message":"images/val not found"}`}, "error"},
		{trainingContainerLogLine{message: "ordinary stderr", stderr: true}, "error"},
		{trainingContainerLogLine{message: `{"epoch":1,"metric_name":"map50","metric_value":0.9}`}, "info"},
	} {
		if level := summary.record(item.line); level != item.level {
			t.Errorf("log %q level = %q, want %q", item.line.message, level, item.level)
		}
	}
	if got := summary.lastError(); got != "error_code=missing_data: images/val not found" {
		t.Errorf("last structured error = %q", got)
	}
}

func TestTrainingStderrProgressDoesNotMaskErrors(t *testing.T) {
	summary := &trainingContainerLogSummary{}
	for _, message := range []string{
		"Traceback (most recent call last):",
		"640: 67%|██ | 2/3\rRuntimeError: CUDA out of memory",
		"ValueError: invalid training target",
		"CUDA error: device-side assert triggered",
		"out of memory while allocating training batch",
		"training failed: unable to load weights",
		"OOM",
	} {
		if got := summary.record(trainingContainerLogLine{stderr: true, message: message}); got != "error" {
			t.Errorf("lost error %q", message)
		}
	}
	for _, message := range []string{
		"\r 36/100 0G 1.2 0.3 0.9 15 640: 67%|████ | 2/3 [00:02<00:01, 1.12it/s]\r 36/100 0G 1.2 0.3 0.9 15 640: 100%|██████| 3/3",
		"Class Images Instances Box(P R mAP50 mAP50-95): 100%|██| 1/1",
		"Class Images Instances Box(P R mAP50 mAP50-95)",
		"all 42 51 0.87 0.76 0.81 0.65",
		"scratch 42 51 0.87 0.76 0.81 0.65",
		"Epoch GPU_mem box_loss cls_loss dfl_loss Instances Size",
		"Epoch GPU_mem box_loss cls_loss dfl_loss Instances Size 37/100 0G 2.488 3.135 1.091 26 640 38/100 0G 2.2 3.1 1.0 26 640",
		"all 42 51 0.87 0.76 0.81 0.65 scratch 12 18 0.71 0.60 0.55 0.21",
		"---------------------",
	} {
		if got := summary.record(trainingContainerLogLine{stderr: true, message: message}); got != "info" {
			t.Errorf("misclassified %q as %s", message, got)
		}
	}
	if got := summary.lastError(); got != "OOM" {
		t.Errorf("progress replaced error summary: %q", got)
	}
}

func TestTrainingStderrHistoricalSpaceJoinedFramesAreProgress(t *testing.T) {
	samples := []struct {
		name    string
		message string
	}{
		{
			name:    "sequence 65 epoch frames",
			message: `  0%|          | 0/3 [00:00<?, ?it/s]      1/100         0G      5.066      8.725       3.29         18        640:   0%|          | 0/3 [00:06<?, ?it/s]      1/100         0G      5.066      8.725       3.29         18        640:  33%|███▎      | 1/3 [00:06<00:12,  6.18s/it]      1/100         0G      4.824      7.864      3.156         17        640:  33%|███▎      | 1/3 [00:11<00:12,  6.18s/it]      1/100         0G      4.824      7.864      3.156         17        640:  67%|██████▋   | 2/3 [00:11<00:05,  5.47s/it]      1/100         0G      4.876      8.057      2.983         26        640:  67%|██████▋   | 2/3 [00:15<00:05,  5.47s/it]      1/100         0G      4.876      8.057      2.983         26        640: 100%|██████████| 3/3 [00:15<00:00,  4.98s/it]      1/100         0G      4.876      8.057      2.983         26        640: 100%|██████████| 3/3 [00:15<00:00,  5.18s/it]`,
		},
		{
			name:    "sequence 346 validation frames",
			message: `                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95):   0%|          | 0/1 [00:00<?, ?it/s]                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95): 100%|██████████| 1/1 [00:01<00:00,  1.73s/it]                 Class     Images  Instances      Box(P          R      mAP50  mAP50-95): 100%|██████████| 1/1 [00:01<00:00,  1.73s/it]`,
		},
		{
			name:    "sequence 353 epoch frames",
			message: `  0%|          | 0/3 [00:00<?, ?it/s]     37/100         0G      2.488      3.135      1.091         26        640:   0%|          | 0/3 [00:02<?, ?it/s]     37/100         0G      2.488      3.135      1.091         26        640:  33%|███▎      | 1/3 [00:02<00:04,  2.02s/it]     37/100         0G       2.42      4.325      1.143          8        640:  33%|███▎      | 1/3 [00:04<00:04,  2.02s/it]     37/100         0G       2.42      4.325      1.143          8        640:  67%|██████▋   | 2/3 [00:04<00:02,  2.29s/it]     37/100         0G      2.285      3.795      1.094         21        640:  67%|██████▋   | 2/3 [00:06<00:02,  2.29s/it]     37/100         0G      2.285      3.795      1.094         21        640: 100%|██████████| 3/3 [00:06<00:00,  2.12s/it]     37/100         0G      2.285      3.795      1.094         21        640: 100%|██████████| 3/3 [00:06<00:00,  2.14s/it]`,
		},
		{
			name:    "carriage-return frames remain supported",
			message: "640: 0%|██| 0/3\r640: 100%|██| 3/3",
		},
	}
	for _, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			if got := (&trainingContainerLogSummary{}).record(trainingContainerLogLine{stderr: true, message: sample.message}); got != "info" {
				t.Fatalf("historical progress level = %q, want info", got)
			}
		})
	}

	for _, message := range []string{
		`train: Scanning /dataset/labels/train...:   0%|          | 0/24 [00:00<?, ?it/s]train: Scanning /dataset/labels/train... 24 images, 1 backgrounds, 0 corrupt: 100%|██████████| 24/24 [00:00<00:00, 1200.00it/s]`,
		`val: Scanning /dataset/labels/val...:   0%|          | 0/7 [00:00<?, ?it/s]val: Scanning /dataset/labels/val... 7 images, 1 backgrounds, 0 corrupt: 100%|██████████| 7/7 [00:00<00:00, 700.00it/s]`,
		`[34m[1mtrain: [0mScanning /dataset/labels/train...   0%|          | 0/24 [00:00<?, ?it/s] [34m[1mtrain: [0mScanning /dataset/labels/train... 24 images, 1 backgrounds, 0 corrupt: 100%|██████████| 24/24 [00:00<00:00, 269.12it/s]`,
		`[34m[1mval: [0mScanning /dataset/labels/val...   0%|          | 0/7 [00:00<?, ?it/s] [34m[1mval: [0mScanning /dataset/labels/val... 7 images, 1 backgrounds, 0 corrupt: 100%|██████████| 7/7 [00:00<00:00, 409.11it/s]`,
		`/usr/local/lib/python3.12/site-packages/ultralytics/utils/plotting.py:954: UserWarning: Glyph 38706 (\N{CJK UNIFIED IDEOGRAPH-9732}) missing from font(s) DejaVu Sans`,
		`  plt.savefig(fname, dpi=200)`,
		`  fig.savefig(save_dir, dpi=250)`,
		`  fig.savefig(plot_fname, dpi=250)`,
		`mkdir -p failed for path /nonexistent/.config/matplotlib: [Errno 13] Permission denied: '/nonexistent'`,
		`Matplotlib created a temporary cache directory at /tmp/matplotlib-nv3flcpb because there was an issue with the default path (/nonexistent/.config/matplotlib); it is highly recommended to set the MPLCONFIGDIR environment variable to a writable directory, in particular to speed up the import of Matplotlib and to better support multiprocessing.`,
	} {
		if got := (&trainingContainerLogSummary{}).record(trainingContainerLogLine{stderr: true, message: message}); got != "info" {
			t.Errorf("known non-fatal stderr %q level = %q, want info", message, got)
		}
	}
}

func TestTrainingStderrPermissionAndIOFailuresRemainErrors(t *testing.T) {
	for _, message := range []string{
		`mkdir -p failed for path /training/output: [Errno 13] Permission denied: '/training/output'`,
		`train: Scanning /dataset/labels/train...: Permission denied while reading dataset labels`,
		`/usr/local/lib/python3.12/site-packages/ultralytics/utils/plotting.py:954: UserWarning: Glyph 38706 (\N{CJK UNIFIED IDEOGRAPH-9732}) missing from font(s) DejaVu Sans; RuntimeError: failed to write results.csv`,
		`plt.savefig(fname, dpi=200) failed to write /training/results.png`,
		`OSError: [Errno 5] I/O error while writing /training/results.csv`,
	} {
		if got := (&trainingContainerLogSummary{}).record(trainingContainerLogLine{stderr: true, message: message}); got != "error" {
			t.Errorf("real failure %q level = %q, want error", message, got)
		}
	}
}

func TestTrainingContainerLogSummaryKeepsErrorAcrossBlankStderr(t *testing.T) {
	summary := &trainingContainerLogSummary{}
	if level := summary.record(trainingContainerLogLine{message: "first container error", stderr: true}); level != "error" {
		t.Fatalf("stderr level = %q, want error", level)
	}
	if level := summary.record(trainingContainerLogLine{message: " \t ", stderr: true}); level != "error" {
		t.Fatalf("blank stderr level = %q, want error", level)
	}
	if got := summary.lastError(); got != "first container error" {
		t.Fatalf("last error = %q, want earlier non-empty stderr", got)
	}
}

func TestClaimUpdateJobKeepsMonotonicVersion(t *testing.T) {
	claim := testClaim()
	claim.updateJob(Job{ID: "job-1", Version: 4})
	claim.updateJob(Job{ID: "job-1", Version: 3, Status: "running"})
	if got := claim.jobSnapshot().Version; got != 4 {
		t.Fatalf("version regressed to %d", got)
	}
}

func TestTrainingRecipeCPUCountUsesTheCPUResourceRequest(t *testing.T) {
	if got := trainingRecipeCPUCount(json.RawMessage(`{"resources":{"device_type":"cpu","cpu_count":6,"gpu_count":0}}`)); got != 6 {
		t.Fatalf("requested CPU count = %d, want 6", got)
	}
	if got := trainingRecipeCPUCount(json.RawMessage(`{"resources":{"device_type":"cpu","gpu_count":0}}`)); got != 4 {
		t.Fatalf("default CPU count = %d, want 4", got)
	}
	if got := trainingRecipeCPUCount(json.RawMessage(`{"resources":{"gpu_count":1}}`)); got != 0 {
		t.Fatalf("GPU recipe CPU quota = %d, want unset", got)
	}
}

func TestWorkerClaimSlotsPauseAtLimitAndAfterUnauthorized(t *testing.T) {
	worker := &Worker{Config: Config{MaxParallelJobs: 1}}
	if !worker.canClaim() {
		t.Fatal("worker should claim while a slot is available")
	}
	worker.reserve("job-1")
	if worker.canClaim() {
		t.Fatal("worker claimed beyond its configured slot limit")
	}
	worker.release("job-1")
	if !worker.canClaim() {
		t.Fatal("worker did not restore its released slot")
	}
	worker.mu.Lock()
	worker.unauthorized = true
	worker.mu.Unlock()
	if worker.canClaim() {
		t.Fatal("worker should pause claims after unauthorized response")
	}
}

func TestCompleteRetryRefreshesVersionAfterConflict(t *testing.T) {
	var mu sync.Mutex
	version := int64(2)
	completeVersions := []int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/training-workers/v1/jobs/job-1/complete":
			var body struct {
				Version int64 `json:"version"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			completeVersions = append(completeVersions, body.Version)
			if body.Version != version {
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"error_code":"version_conflict"}`)
				return
			}
			version++
			job := Job{ID: "job-1", Version: version, Status: "succeeded"}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(job)
		case "/api/training-workers/v1/jobs/job-1/lease":
			mu.Lock()
			version++
			job := Job{ID: "job-1", Version: version, Status: "uploading"}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(job)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	claim := testClaim()
	worker := &Worker{Client: testClient(server.URL)}
	firstErr := worker.Client.Complete(context.Background(), claim, "succeeded", "", "")
	worker.completeWithRetry(context.Background(), claim, "succeeded", "", "", firstErr)
	mu.Lock()
	defer mu.Unlock()
	if len(completeVersions) != 2 || completeVersions[0] != 1 || completeVersions[1] != version-1 {
		t.Fatalf("complete versions=%v final version=%d", completeVersions, version)
	}
	if claim.jobSnapshot().Status != "succeeded" {
		t.Fatalf("claim status after complete = %q", claim.jobSnapshot().Status)
	}
}

type integrationDockerRunner struct {
	output  string
	waitErr error
	mu      sync.Mutex
	starts  int
	stops   int
	removes int
}

func (r *integrationDockerRunner) Start(_ context.Context, _ string, _ []string) (string, error) {
	r.mu.Lock()
	r.starts++
	r.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(r.output, "weights"), 0750); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(r.output, "weights", "best.onnx"), []byte("onnx"), 0640); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(r.output, "TRAINING_REPORT.json"), []byte("{}\n"), 0640); err != nil {
		return "", err
	}
	return "container-1", nil
}

func (r *integrationDockerRunner) Wait(context.Context, string) error { return r.waitErr }
func (r *integrationDockerRunner) Stop(context.Context, string) error {
	r.mu.Lock()
	r.stops++
	r.mu.Unlock()
	return nil
}
func (*integrationDockerRunner) Kill(context.Context, string) error { return nil }
func (r *integrationDockerRunner) Remove(context.Context, string) error {
	r.mu.Lock()
	r.removes++
	r.mu.Unlock()
	return nil
}
func (r *integrationDockerRunner) Logs(context.Context, string, string) (dockerLogOutput, error) {
	if r.waitErr != nil {
		return dockerLogOutput{
			stdout: "2026-01-01T00:00:01Z {\"error_code\":\"missing path '/var/lib/aimodel/training/view/images/val'\"}\n",
			stderr: "2026-01-01T00:00:02Z traceback in /var/lib/private/item\n",
		}, nil
	}
	return dockerLogOutput{stdout: "2026-01-01T00:00:01Z {\"sequence\":1,\"epoch\":35,\"split\":\"val\",\"metric_name\":\"map50\",\"metric_value\":0.7}\n2026-01-01T00:00:02Z {\"sequence\":2,\"epoch\":36,\"split\":\"val\",\"metric_name\":\"map50\",\"metric_value\":0.9}\n2026-01-01T00:00:03Z {\"sequence\":3,\"epoch\":36,\"split\":\"val\",\"metric_name\":\"precision\",\"metric_value\":0.8}\n2026-01-01T00:00:04Z {\"sequence\":4,\"epoch\":35,\"split\":\"val\",\"metric_name\":\"recall\",\"metric_value\":0.8}\n"}, nil
}

func TestWorkerHTTPTrainingPublishEndToEnd(t *testing.T) {
	testWorkerHTTPTraining(t, nil)
}

func TestWorkerHTTPTrainingFailurePropagatesStderrAndExitCode(t *testing.T) {
	testWorkerHTTPTraining(t, fmt.Errorf("training container exited with code 1"))
}

func testWorkerHTTPTraining(t *testing.T, waitErr error) {
	t.Helper()

	dataset := []byte("immutable dataset")
	digest := sha256.Sum256(dataset)
	digestText := hex.EncodeToString(digest[:])
	const partSize = int64(5 << 20)
	var mu sync.Mutex
	version := int64(1)
	status := "queued"
	claimSeen, runningSeen, logSeen, metricSeen, completeSeen := false, false, false, false, false
	var logs []TrainingLog
	var epochUpdates []string
	var errorCode, errorMessage string
	completedUploads := map[string]bool{}
	artifactRoles := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/training-workers/v1/claim" {
			if r.Header.Get("Authorization") != "Bearer node-token" || r.Header.Get("X-Training-Worker-ID") != "worker" || r.Header.Get("X-Training-Worker-Generation") != "1" {
				t.Errorf("claim authentication headers missing")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			claimSeen = true
			currentVersion := version
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Claim{Job: Job{ID: "job-1", Version: currentVersion, Status: "running", Recipe: json.RawMessage(`{"framework":"ultralytics"}`), TotalEpochs: 100, AllocatedGPUIndices: []int32{2}}, ClaimToken: "claim-token", ExecutionToken: "execution-token"})
			return
		}
		if r.URL.Path == "/api/training-workers/v1/jobs/job-1/inputs/manifest" {
			if r.Header.Get("X-Training-Execution-Token") != "execution-token" {
				t.Errorf("manifest execution token missing")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(Manifest{ManifestDigest: "dataset-v1", SplitManifestDigest: strings.Repeat("a", 64), Files: []FileEntry{{FileID: "file-1", RelativePath: "images/train/a.jpg", Size: int64(len(dataset)), SHA256: digestText, Split: "train"}}, DataYAML: "train: images/train\nval: images/val\nnc: 1\nnames: [a]\n"})
			return
		}
		if r.URL.Path == "/api/training-workers/v1/jobs/job-1/inputs/files/file-1" {
			if r.Header.Get("Range") != "" {
				w.WriteHeader(http.StatusPartialContent)
			}
			_, _ = w.Write(dataset)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/training-workers/v1/jobs/job-1/") {
			switch strings.TrimPrefix(r.URL.Path, "/api/training-workers/v1/jobs/job-1/") {
			case "lease", "progress", "logs", "metrics":
				if r.Header.Get("X-Training-Claim-Token") != "claim-token" || r.Header.Get("Authorization") != "Bearer node-token" {
					t.Errorf("worker control authentication missing on %s", r.URL.Path)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				mu.Lock()
				version++
				if strings.HasSuffix(r.URL.Path, "/progress") {
					var progress map[string]any
					_ = json.NewDecoder(r.Body).Decode(&progress)
					if nextStatus, ok := progress["status"].(string); ok {
						status = nextStatus
					}
					if progress["status"] == "running" {
						runningSeen = true
					}
					if status == "running" || status == "uploading" {
						epochUpdates = append(epochUpdates, fmt.Sprintf("%s:%v:%v/%v", progress["progress_stage"], progress["current_epoch"], progress["progress_current"], progress["progress_total"]))
					}
					if progress["status"] == "uploading" {
						status = "uploading"
					}
				}
				if strings.HasSuffix(r.URL.Path, "/logs") {
					logSeen = true
					var items []TrainingLog
					if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
						t.Errorf("decode worker logs: %v", err)
					}
					logs = append(logs, items...)
				}
				if strings.HasSuffix(r.URL.Path, "/metrics") {
					metricSeen = true
				}
				job := Job{ID: "job-1", Version: version, Status: status, TotalEpochs: 100}
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(job)
				return
			case "outputs/sessions":
				if r.Header.Get("X-Training-Execution-Token") != "execution-token" {
					t.Errorf("upload session execution token missing")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				var artifact Artifact
				_ = json.NewDecoder(r.Body).Decode(&artifact)
				mu.Lock()
				artifactRoles[artifact.RelativePath] = artifact.Role
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(UploadSession{ID: artifact.RelativePath, RelativePath: artifact.RelativePath, PartSize: partSize, PartCount: 1})
				return
			case "outputs/parts":
				body, _ := io.ReadAll(r.Body)
				actual := sha256.Sum256(body)
				if r.Header.Get("X-Training-Part-SHA256") != hex.EncodeToString(actual[:]) || r.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-%d/%d", len(body)-1, len(body)) {
					t.Errorf("invalid uploaded part integrity headers")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			case "outputs/complete":
				var body struct {
					UploadID string `json:"upload_id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				completedUploads[body.UploadID] = true
				version++
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
				return
			case "complete":
				var request struct {
					Status  string `json:"status"`
					Version int64  `json:"version"`
					Code    string `json:"error_code"`
					Message string `json:"error_message"`
				}
				_ = json.NewDecoder(r.Body).Decode(&request)
				mu.Lock()
				if request.Version != version {
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusConflict)
					_, _ = io.WriteString(w, `{"error_code":"version_conflict"}`)
					return
				}
				completeSeen = true
				errorCode, errorMessage = request.Code, request.Message
				version++
				status = request.Status
				job := Job{ID: "job-1", Version: version, Status: status}
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(job)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	root := t.TempDir()
	dataRoot := filepath.Join(root, "worker-data")
	hostRoot := filepath.Join(root, "host-data")
	pretrained := filepath.Join(dataRoot, "pretrained")
	if err := os.MkdirAll(pretrained, 0750); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dataRoot, "jobs", "job-1", "output")
	docker := &integrationDockerRunner{output: output, waitErr: waitErr}
	client := testClient(server.URL)
	claim, err := client.Claim(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	worker := &Worker{
		Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", RuntimeImage: "training@sha256:test", HostDataDir: hostRoot, PretrainedDir: pretrained, LeaseInterval: 3600, JobTimeoutSeconds: 20},
		Client: client, Docker: docker, Cache: NewCacheManager(filepath.Join(dataRoot, "cache"), 1<<20, 2), DataRoot: dataRoot,
	}
	worker.execute(context.Background(), claim)

	mu.Lock()
	defer mu.Unlock()
	if !claimSeen || !runningSeen || !logSeen || !completeSeen {
		t.Fatalf("incomplete training flow: claim=%v running=%v logs=%v metrics=%v complete=%v", claimSeen, runningSeen, logSeen, metricSeen, completeSeen)
	}
	if waitErr != nil {
		if status != "failed" || errorCode != "training_failed" ||
			!strings.Contains(errorMessage, "exited with code 1") ||
			!strings.Contains(errorMessage, "error_code=missing path '<view>/images/val'") ||
			strings.Contains(errorMessage, "/var/lib/") || len(completedUploads) != 0 {
			t.Fatalf("failure result status=%q code=%q message=%q uploads=%v", status, errorCode, errorMessage, completedUploads)
		}
		if len(logs) != 2 || logs[0].Level != "error" || logs[1].Level != "error" ||
			!strings.Contains(logs[1].Message, "traceback") || strings.Contains(logs[1].Message, "/var/lib/") {
			t.Fatalf("worker failure logs = %+v", logs)
		}
	} else {
		if got := strings.Join(epochUpdates, ","); got != "training:0:0/100,training:35:35/100,training:36:36/100,publishing:36:36/100" {
			t.Errorf("epoch progress = %s", got)
		}
		if status != "succeeded" || !metricSeen {
			t.Fatalf("training status=%q metrics=%v", status, metricSeen)
		}
		if len(completedUploads) != 2 || !completedUploads["weights/best.onnx"] || !completedUploads["TRAINING_REPORT.json"] {
			t.Fatalf("completed artifact uploads = %#v", completedUploads)
		}
		if artifactRoles["weights/best.onnx"] != "weights" || artifactRoles["TRAINING_REPORT.json"] != "report" {
			t.Fatalf("artifact roles = %#v", artifactRoles)
		}
	}

	if docker.starts != 1 || docker.stops == 0 || docker.removes == 0 {
		t.Fatalf("container lifecycle starts=%d stops=%d removes=%d", docker.starts, docker.stops, docker.removes)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "jobs", "job-1")); !os.IsNotExist(err) {
		t.Fatalf("job workspace was not cleaned: %v", err)
	}
}

func TestWorkerCancellationDuringPreparationDoesNotStartContainer(t *testing.T) {
	dataset := []byte("cancelled dataset")
	digest := sha256.Sum256(dataset)
	var mu sync.Mutex
	version := int64(1)
	completedAs := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/training-workers/v1/jobs/job-1/inputs/manifest":
			_ = json.NewEncoder(w).Encode(Manifest{ManifestDigest: "dataset-v1", Files: []FileEntry{{FileID: "file-1", RelativePath: "images/train/a.jpg", Size: int64(len(dataset)), SHA256: hex.EncodeToString(digest[:]), Split: "train"}}})
		case "/api/training-workers/v1/jobs/job-1/inputs/files/file-1":
			_, _ = w.Write(dataset)
		case "/api/training-workers/v1/jobs/job-1/progress":
			var progress map[string]any
			_ = json.NewDecoder(r.Body).Decode(&progress)
			if progress["status"] != "preparing" {
				t.Errorf("unexpected progress status %v", progress["status"])
			}
			mu.Lock()
			version++
			current := version
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(Job{ID: "job-1", Version: current, Status: "cancelling"})
		case "/api/training-workers/v1/jobs/job-1/complete":
			var request struct {
				Status  string `json:"status"`
				Version int64  `json:"version"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			mu.Lock()
			defer mu.Unlock()
			if request.Version != version {
				t.Errorf("complete version %d, expected %d", request.Version, version)
			}
			completedAs = request.Status
			version++
			_ = json.NewEncoder(w).Encode(Job{ID: "job-1", Version: version, Status: request.Status})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	root := t.TempDir()
	dataRoot := filepath.Join(root, "worker-data")
	pretrained := filepath.Join(dataRoot, "pretrained")
	if err := os.MkdirAll(pretrained, 0750); err != nil {
		t.Fatal(err)
	}
	docker := &integrationDockerRunner{output: filepath.Join(dataRoot, "jobs", "job-1", "output")}
	worker := &Worker{
		Config: Config{BaseURL: server.URL, WorkerID: "worker", Generation: 1, Token: "node-token", RuntimeImage: "training@sha256:test", HostDataDir: filepath.Join(root, "host-data"), PretrainedDir: pretrained, LeaseInterval: 3600, JobTimeoutSeconds: 20},
		Client: testClient(server.URL), Docker: docker, Cache: NewCacheManager(filepath.Join(dataRoot, "cache"), 1<<20, 2), DataRoot: dataRoot,
	}
	claim := testClaim()
	claim.updateJob(Job{ID: "job-1", Version: 1, Status: "running", Recipe: json.RawMessage(`{"framework":"ultralytics"}`)})
	worker.execute(context.Background(), claim)

	docker.mu.Lock()
	starts := docker.starts
	docker.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if starts != 0 || completedAs != "cancelled" {
		t.Fatalf("cancellation start_count=%d completed_as=%q", starts, completedAs)
	}
}
