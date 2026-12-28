package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	config, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := NewClient(config)
	discovery := GPUDiscovery{}
	hardware, err := discovery.Discover(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if err := client.Register(ctx, hardware); err != nil {
		log.Fatal(err)
	}
	worker := &Worker{Config: config, Client: client, Discovery: discovery, Docker: DockerRunner{}, Cache: NewCacheManager(config.CacheDir, config.CacheMaxBytes, config.DownloadConcurrency)}
	if err := worker.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

type Worker struct {
	Config       Config
	Client       *Client
	Discovery    GPUDiscovery
	Docker       ContainerRunner
	Cache        *CacheManager
	DataRoot     string
	mu           sync.Mutex
	pretrainedMu sync.Mutex
	active       int
	claims       map[string]struct{}
	unauthorized bool
}

func (w *Worker) Run(ctx context.Context) error {
	heartbeat := time.NewTicker(time.Duration(w.Config.HeartbeatInterval) * time.Second)
	defer heartbeat.Stop()
	claimTicker := time.NewTicker(2 * time.Second)
	defer claimTicker.Stop()
	w.mu.Lock()
	if w.claims == nil {
		w.claims = make(map[string]struct{})
	}
	w.mu.Unlock()
	var running sync.WaitGroup
	defer running.Wait()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			hardware, err := w.Discovery.Discover(ctx)
			if err != nil {
				log.Printf("training heartbeat discovery failed: %v", redactWorkerText(err.Error()))
				continue
			}
			if err := w.Client.Heartbeat(ctx, hardware); err != nil {
				if apiErr, ok := err.(*APIError); ok && apiErr.StatusCode == 401 {
					w.mu.Lock()
					w.unauthorized = true
					w.mu.Unlock()
					log.Printf("training heartbeat unauthorized, claiming is paused")
				} else {
					log.Printf("training heartbeat failed: %v", redactWorkerText(err.Error()))
				}
			}
		case <-claimTicker.C:
			if !w.canClaim() {
				continue
			}
			claim, err := w.Client.Claim(ctx)
			if err != nil {
				if apiErr, ok := err.(*APIError); ok && apiErr.StatusCode == 401 {
					w.mu.Lock()
					w.unauthorized = true
					w.mu.Unlock()
					log.Printf("training claim unauthorized, claiming is paused")
				}
				continue
			}
			if claim != nil {
				id := claim.jobID()
				w.reserve(id)
				running.Add(1)
				go func() { defer running.Done(); defer w.release(id); w.execute(ctx, claim) }()
			}
		}
	}
}

func localGPUDeviceList(indices []int32) string {
	devices := make([]string, len(indices))
	for index := range indices {
		devices[index] = fmt.Sprintf("%d", index)
	}
	return strings.Join(devices, ",")
}

func (w *Worker) canClaim() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.unauthorized && w.active < w.Config.MaxParallelJobs
}
func (w *Worker) reserve(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.active++
	if w.claims == nil {
		w.claims = make(map[string]struct{})
	}
	w.claims[id] = struct{}{}
}
func (w *Worker) release(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active > 0 {
		w.active--
	}
	delete(w.claims, id)
}

func containerToHostPath(config Config, containerPath string) (string, error) {
	root := filepath.Clean(trainingContainerRoot)
	clean := filepath.Clean(containerPath)
	relative, err := filepath.Rel(root, clean)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("path is outside training container root")
	}
	return filepath.Join(config.HostDataDir, relative), nil
}

func (w *Worker) dataRoot() string {
	if w.DataRoot != "" {
		return filepath.Clean(w.DataRoot)
	}
	return trainingContainerRoot
}

func (w *Worker) hostDataPath(containerPath string) (string, error) {
	if w.DataRoot == "" {
		return containerToHostPath(w.Config, containerPath)
	}
	relative, err := filepath.Rel(w.dataRoot(), filepath.Clean(containerPath))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("path is outside training container root")
	}
	return filepath.Join(w.Config.HostDataDir, relative), nil
}

func (w *Worker) execute(parent context.Context, claim *Claim) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(w.Config.JobTimeoutSeconds)*time.Second)
	defer cancel()
	workCtx, workCancel := context.WithCancel(ctx)
	defer workCancel()
	leaseCtx, leaseCancel := context.WithCancel(ctx)
	lost := make(chan error, 1)
	var leaseWG sync.WaitGroup
	leaseWG.Add(1)
	go func() { defer leaseWG.Done(); w.renewLease(leaseCtx, claim, lost, workCancel) }()
	var stopLeaseOnce sync.Once
	stopLease := func() { stopLeaseOnce.Do(func() { leaseCancel(); leaseWG.Wait() }) }
	defer stopLease()
	finish := func(status, code, message string) {
		stopLease()
		terminalCtx, terminalCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer terminalCancel()
		w.finish(terminalCtx, claim, status, code, message)
	}
	finishCancellation := func() { stopLease(); w.finishLeaseCancellation(claim) }
	job := claim.jobSnapshot()
	manifest, err := w.Client.Manifest(workCtx, claim)
	if err != nil {
		if workCtx.Err() == nil {
			finish("failed", "dataset_manifest_failed", "dataset manifest unavailable")
		} else {
			finishCancellation()
		}
		return
	}
	cacheKey := manifest.ManifestDigest
	if cacheKey == "" {
		finish("failed", "dataset_manifest_invalid", "dataset manifest digest is missing")
		return
	}
	cachePath, releaseCache, err := w.Cache.Ensure(workCtx, cacheKey, manifest, func(downloadCtx context.Context, file FileEntry, destination *os.File, offset int64) error {
		return w.Client.DownloadFile(downloadCtx, claim, file, destination, offset)
	})
	if err != nil {
		if workCtx.Err() == nil {
			finish("failed", "dataset_download_failed", "dataset download failed")
		} else {
			finishCancellation()
		}
		return
	}
	defer releaseCache()
	job = claim.jobSnapshot()
	jobRoot := filepath.Join(w.dataRoot(), "jobs", job.ID)
	viewPath := filepath.Join(jobRoot, "view")
	outputPath := filepath.Join(jobRoot, "output")
	if err := os.RemoveAll(jobRoot); err != nil {
		finish("failed", "job_directory_prepare_failed", "job directory could not be prepared")
		return
	}
	if err := os.MkdirAll(viewPath, 0750); err != nil {
		finish("failed", "job_directory_prepare_failed", "job directory could not be prepared")
		return
	}
	if err := os.MkdirAll(outputPath, 0750); err != nil {
		finish("failed", "job_directory_prepare_failed", "job directory could not be prepared")
		return
	}
	defer os.RemoveAll(jobRoot)
	if err := os.WriteFile(filepath.Join(jobRoot, "recipe.json"), job.Recipe, 0640); err != nil {
		finish("failed", "recipe_prepare_failed", "training recipe could not be prepared")
		return
	}
	if err := os.WriteFile(filepath.Join(viewPath, "recipe.json"), job.Recipe, 0640); err != nil {
		finish("failed", "recipe_prepare_failed", "training recipe could not be prepared")
		return
	}
	if err := BuildReadOnlyView(cachePath, manifest, viewPath, "/var/lib/aimodel/training/view", "/var/lib/aimodel/training/cache"); err != nil {
		if workCtx.Err() == nil {
			finish("failed", "dataset_view_failed", "training read-only view failed")
		} else {
			finishCancellation()
		}
		return
	}
	if err := w.Client.Progress(workCtx, claim, map[string]any{"status": "preparing", "progress_current": 0, "progress_total": 1, "progress_stage": "dataset_ready", "current_epoch": 0}); err != nil {
		w.stopContainer(context.Background(), claim)
		if errors.Is(err, errCancellationRequested) || claim.jobSnapshot().Status == "cancelling" {
			finishCancellation()
		} else if !isLeaseLost(err) {
			finish("failed", "training_progress_failed", "training progress update failed")
		}
		return
	}
	job = claim.jobSnapshot()
	if err := w.ensurePretrained(workCtx, claim, job.Recipe); err != nil {
		if workCtx.Err() == nil {
			finish("failed", "pretrained_sync_failed", "pretrained weights could not be synchronized")
		} else {
			finishCancellation()
		}
		return
	}
	job = claim.jobSnapshot()
	if job.Status == "cancelling" {
		finishCancellation()
		return
	}
	if err := w.Client.Progress(workCtx, claim, map[string]any{"status": "running", "progress_current": 0, "progress_total": job.TotalEpochs, "progress_stage": "training", "current_epoch": 0}); err != nil {
		w.stopContainer(context.Background(), claim)
		if errors.Is(err, errCancellationRequested) || claim.jobSnapshot().Status == "cancelling" {
			finishCancellation()
		} else if !isLeaseLost(err) {
			finish("failed", "training_progress_failed", "training progress update failed")
		}
		return
	}
	job = claim.jobSnapshot()
	if workCtx.Err() != nil || job.Status == "cancelling" {
		finishCancellation()
		return
	}
	hostCache, err := w.hostDataPath(cachePath)
	if err != nil {
		finish("failed", "cache_path_invalid", "training cache path is invalid")
		return
	}
	hostPretrained, err := w.hostDataPath(w.Config.PretrainedDir)
	if err != nil {
		finish("failed", "pretrained_path_invalid", "pretrained path is invalid")
		return
	}
	hostView, err := w.hostDataPath(viewPath)
	if err != nil {
		finish("failed", "view_path_invalid", "job view path is invalid")
		return
	}
	hostOutput, err := w.hostDataPath(outputPath)
	if err != nil {
		finish("failed", "output_path_invalid", "job output path is invalid")
		return
	}
	containerName := "aimodel-training-" + shortID(job.ID)
	device := localGPUDeviceList(job.AllocatedGPUIndices)
	trainingDevice := strings.Join(job.AllocatedGPUUUIDs, ",")
	if len(job.AllocatedGPUIndices) == 0 {
		device = "cpu"
		trainingDevice = "cpu"
	}
	trainingEnv := map[string]string{"TRAINING_JOB_ID": job.ID, "RECIPE_DIGEST": job.RecipeDigest, "DATASET_MANIFEST_DIGEST": job.DatasetManifestDigest, "TRAINING_DEVICE": trainingDevice}
	if cpuCount := trainingRecipeCPUCount(job.Recipe); cpuCount > 0 {
		trainingEnv["TRAINING_CPU_COUNT"] = fmt.Sprintf("%d", cpuCount)
	}
	command := []string{"--recipe", "/var/lib/aimodel/training/view/recipe.json", "--split-manifest", "/var/lib/aimodel/training/view/split_manifest.json", "--data-yaml", "/var/lib/aimodel/training/view/data.yaml", "--output-dir", "/var/lib/aimodel/training/output", "--device", device}
	args := trainingContainerArgsForPaths(w.Config.RuntimeImage, containerName, hostCache, "/var/lib/aimodel/training/cache", hostPretrained, "/var/lib/aimodel/training/pretrained", hostView, "/var/lib/aimodel/training/view", hostOutput, "/var/lib/aimodel/training/output", job.AllocatedGPUIndices, job.AllocatedGPUUUIDs, trainingEnv, command)
	if claim.jobSnapshot().Status == "cancelling" || workCtx.Err() != nil {
		finishCancellation()
		return
	}
	containerID, err := w.Docker.Start(workCtx, containerName, args)
	if err != nil || containerID == "" {
		if workCtx.Err() == nil {
			finish("failed", "training_container_start_failed", "training container did not start")
		} else {
			finishCancellation()
		}
		return
	}
	defer w.stopContainer(context.Background(), claim)
	logCancel, logWG := w.streamContainerOutput(ctx, claim, containerName)
	wait := make(chan error, 1)
	go func() { wait <- w.Docker.Wait(workCtx, containerName) }()
	select {
	case <-ctx.Done():
		logCancel()
		logWG.Wait()
		w.stopContainer(context.Background(), claim)
		finish("failed", "worker_timeout", "training timeout")
	case err := <-lost:
		logCancel()
		logWG.Wait()
		w.stopContainer(context.Background(), claim)
		if errors.Is(err, errCancellationRequested) {
			finish("cancelled", "", "")
		}
	case err := <-wait:
		logCancel()
		logWG.Wait()
		if err != nil {
			select {
			case lostErr := <-lost:
				if errors.Is(lostErr, errCancellationRequested) {
					finish("cancelled", "", "")
				}
				return
			default:
			}
			if claim.jobSnapshot().Status == "cancelling" {
				finishCancellation()
				return
			}
			finish("failed", "training_failed", "training container failed")
			return
		}
		if err := w.Client.Progress(workCtx, claim, map[string]any{"status": "uploading", "progress_stage": "publishing"}); err != nil {
			if errors.Is(err, errCancellationRequested) || claim.jobSnapshot().Status == "cancelling" {
				finishCancellation()
			} else if !isLeaseLost(err) {
				finish("failed", "artifact_upload_failed", "training artifact upload could not start")
			}
			return
		}
		if workCtx.Err() != nil || claim.jobSnapshot().Status == "cancelling" {
			finishCancellation()
			return
		}
		if err := uploadArtifacts(workCtx, w.Client, claim, outputPath); err != nil {
			select {
			case lostErr := <-lost:
				if errors.Is(lostErr, errCancellationRequested) {
					finish("cancelled", "", "")
				}
				return
			default:
			}
			if claim.jobSnapshot().Status == "cancelling" {
				finishCancellation()
				return
			}
			finish("failed", "artifact_upload_failed", "training artifact upload failed")
			return
		}
		stopLease()
		if err := w.Client.Lease(ctx, claim); err != nil {
			if errors.Is(err, errCancellationRequested) {
				w.finishLeaseCancellation(claim)
			} else if !isLeaseLost(err) {
				log.Printf("training final lease refresh failed: %v", redactWorkerText(err.Error()))
			}
			return
		}
		if err := w.Client.Complete(ctx, claim, "succeeded", "", ""); err != nil {
			w.completeWithRetry(ctx, claim, "succeeded", "", "", err)
		}
	}
}

func trainingRecipeCPUCount(raw json.RawMessage) int32 {
	var recipe struct {
		Resources struct {
			DeviceType string `json:"device_type"`
			CPUCount   int32  `json:"cpu_count"`
		} `json:"resources"`
	}
	if json.Unmarshal(raw, &recipe) != nil || recipe.Resources.DeviceType != "cpu" {
		return 0
	}
	if recipe.Resources.CPUCount < 1 {
		return 4
	}
	return recipe.Resources.CPUCount
}

func (w *Worker) streamContainerOutput(ctx context.Context, claim *Claim, name string) (context.CancelFunc, *sync.WaitGroup) {
	runner, ok := w.Docker.(interface {
		Logs(context.Context, string, string) (string, error)
	})
	if !ok {
		return func() {}, &sync.WaitGroup{}
	}
	logCtx, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		sequence, metricSequence := int64(0), int64(0)
		lastTimestamp := ""
		flush := func(flushCtx context.Context) {
			logs, err := runner.Logs(flushCtx, name, lastTimestamp)
			if err != nil {
				return
			}
			lines, newest := incrementalDockerLogLines(logs, lastTimestamp)
			if newest != "" {
				lastTimestamp = newest
			}
			for _, line := range lines {
				for _, part := range splitLogMessage(line, 16<<10) {
					sequence++
					_ = w.Client.Logs(flushCtx, claim, []TrainingLog{{Sequence: sequence, Level: "info", Stage: "training", Message: redactWorkerText(part)}})
				}
				for _, metric := range parseTrainingMetrics(line, metricSequence) {
					metricSequence = metric.Sequence
					_ = w.Client.Metrics(flushCtx, claim, []TrainingMetric{metric})
				}
			}
		}
		for {
			select {
			case <-logCtx.Done():
				flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
				flush(flushCtx)
				flushCancel()
				return
			case <-ticker.C:
				flush(logCtx)
			}
		}
	}()
	return cancel, &group
}

func parseTrainingMetrics(raw string, lastSequence int64) []TrainingMetric {
	metrics := make([]TrainingMetric, 0)
	sequence := lastSequence
	var value struct {
		Sequence int64   `json:"sequence"`
		Epoch    int32   `json:"epoch"`
		Step     int32   `json:"step"`
		Split    string  `json:"split"`
		Name     string  `json:"metric_name"`
		Value    float64 `json:"metric_value"`
		Unit     string  `json:"unit"`
	}
	for _, line := range strings.Split(raw, "\n") {
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &value) == nil && value.Name != "" {
			if value.Sequence <= sequence {
				value.Sequence = sequence + 1
			}
			if value.Split == "" {
				value.Split = "train"
			}
			sequence = value.Sequence
			metrics = append(metrics, TrainingMetric{Sequence: value.Sequence, Epoch: value.Epoch, Step: value.Step, Split: value.Split, Name: value.Name, Value: value.Value, Unit: value.Unit})
		}
	}
	return metrics
}

func incrementalDockerLogLines(raw, since string) ([]string, string) {
	lines := make([]string, 0)
	newest := since
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		stamp, message, ok := strings.Cut(line, " ")
		if !ok {
			message = line
			stamp = ""
		}
		if stamp != "" {
			parsed, err := time.Parse(time.RFC3339Nano, stamp)
			if err == nil {
				if since != "" {
					prior, priorErr := time.Parse(time.RFC3339Nano, since)
					if priorErr == nil && !parsed.After(prior) {
						continue
					}
				}
				if newest == "" {
					newest = stamp
				} else if current, err := time.Parse(time.RFC3339Nano, newest); err == nil && parsed.After(current) {
					newest = stamp
				}
			}
		}
		lines = append(lines, message)
	}
	return lines, newest
}

func splitLogMessage(message string, limit int) []string {
	if limit < 1 {
		limit = 16 << 10
	}
	parts := make([]string, 0, 1)
	for len(message) > limit {
		end := limit
		for end > 0 && end < len(message) && (message[end]&0xc0) == 0x80 {
			end--
		}
		if end == 0 {
			end = limit
		}
		parts = append(parts, message[:end])
		message = message[end:]
	}
	if message != "" {
		parts = append(parts, message)
	}
	return parts
}

func (w *Worker) renewLease(ctx context.Context, claim *Claim, lost chan<- error, cancelWork context.CancelFunc) {
	ticker := time.NewTicker(time.Duration(w.Config.LeaseInterval) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.Client.Lease(ctx, claim); err != nil {
				cancelWork()
				select {
				case lost <- err:
				default:
				}
				return
			}
		}
	}
}

func (w *Worker) stopContainer(ctx context.Context, claim *Claim) {
	name := "aimodel-training-" + shortID(claim.jobID())
	if w.Docker == nil {
		return
	}
	if err := w.Docker.Stop(ctx, name); err != nil {
		_ = w.Docker.Kill(ctx, name)
	}
	_ = w.Docker.Remove(ctx, name)
}
func (w *Worker) finish(ctx context.Context, claim *Claim, status, code, message string) {
	w.completeWithRetry(ctx, claim, status, code, message, nil)
}
func isLeaseLost(err error) bool {
	apiErr, ok := err.(*APIError)
	return ok && apiErr.StatusCode == 409 && (apiErr.Code == "lease_lost" || strings.Contains(apiErr.Code, "lease"))
}
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return fmt.Sprintf("%s", id)
}
func (d DockerRunner) Logs(ctx context.Context, name, since string) (string, error) {
	runner := d.Runner
	if runner == nil {
		runner = execRunner{}
	}
	args := []string{"logs", "--timestamps"}
	if since != "" {
		args = append(args, "--since", since)
	}
	args = append(args, name)
	output, err := runner.Run(ctx, "docker", args...)
	return string(output), err
}

func (w *Worker) finishLeaseCancellation(claim *Claim) {
	job := claim.jobSnapshot()
	if job.Status != "cancelling" {
		return
	}
	w.stopContainer(context.Background(), claim)
	w.finish(context.Background(), claim, "cancelled", "", "")
}

func (w *Worker) completeWithRetry(ctx context.Context, claim *Claim, status, code, message string, firstErr error) {
	err := firstErr
	if err == nil {
		err = w.Client.Complete(ctx, claim, status, code, message)
	}
	if err == nil {
		return
	}
	if apiErr, ok := err.(*APIError); ok && apiErr.StatusCode == 422 && apiErr.Code == "artifact_validation_failed" {
		log.Printf("training artifact validation failed for job %s", redactWorkerText(claim.jobID()))
		return
	}
	if apiErr, ok := err.(*APIError); ok && apiErr.StatusCode == http.StatusConflict && apiErr.Code != "lease_lost" {
		if leaseErr := w.Client.Lease(ctx, claim); leaseErr == nil {
			if retryErr := w.Client.Complete(ctx, claim, status, code, message); retryErr == nil {
				return
			} else {
				err = retryErr
			}
		} else {
			err = leaseErr
		}
	}
	log.Printf("training complete failed for job %s: %v", redactWorkerText(claim.jobID()), redactWorkerText(err.Error()))
}
