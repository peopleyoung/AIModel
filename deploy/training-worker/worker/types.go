package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

const trainingContainerRoot = "/var/lib/aimodel/training"

type Config struct {
	BaseURL             string
	WorkerID            string
	Generation          int
	Token               string
	NodeName            string
	Labels              map[string]string
	RuntimeImage        string
	CacheDir            string
	PretrainedDir       string
	HostDataDir         string
	CacheMaxBytes       int64
	MaxParallelJobs     int
	JobTimeoutSeconds   int
	AllowNetwork        bool
	HeartbeatInterval   int
	LeaseInterval       int
	DownloadConcurrency int
}

func loadConfig() (Config, error) {
	generation, err := strconv.Atoi(strings.TrimSpace(os.Getenv("TRAINING_WORKER_GENERATION")))
	if err != nil || generation < 1 {
		return Config{}, fmt.Errorf("TRAINING_WORKER_GENERATION must be a positive integer")
	}
	maxJobs := envInt("TRAINING_MAX_PARALLEL_JOBS", 1)
	if maxJobs < 1 || maxJobs > 16 {
		return Config{}, fmt.Errorf("TRAINING_MAX_PARALLEL_JOBS is out of range")
	}
	labels := map[string]string{}
	for _, part := range strings.Split(os.Getenv("TRAINING_WORKER_LABELS"), ",") {
		key, value, ok := strings.Cut(part, "=")
		if ok && strings.TrimSpace(key) != "" {
			labels[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	allowNetwork := strings.EqualFold(os.Getenv("TRAINING_ALLOW_NETWORK"), "true")
	if allowNetwork {
		return Config{}, fmt.Errorf("TRAINING_ALLOW_NETWORK must remain false")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("PLATFORM_BASE_URL")), "/")
	if baseURL == "" || os.Getenv("TRAINING_WORKER_ID") == "" || os.Getenv("TRAINING_WORKER_TOKEN") == "" || os.Getenv("TRAINING_RUNTIME_IMAGE") == "" || os.Getenv("TRAINING_HOST_DATA_DIR") == "" {
		return Config{}, fmt.Errorf("required worker configuration is missing")
	}
	return Config{
		BaseURL: baseURL, WorkerID: os.Getenv("TRAINING_WORKER_ID"), Generation: generation, Token: os.Getenv("TRAINING_WORKER_TOKEN"),
		NodeName: os.Getenv("TRAINING_WORKER_NODE_NAME"), Labels: labels, RuntimeImage: os.Getenv("TRAINING_RUNTIME_IMAGE"),
		CacheDir: envString("TRAINING_CACHE_DIR", "/var/lib/aimodel/training/cache"), PretrainedDir: envString("TRAINING_PRETRAINED_DIR", "/var/lib/aimodel/training/pretrained"),
		HostDataDir: os.Getenv("TRAINING_HOST_DATA_DIR"), CacheMaxBytes: envInt64("TRAINING_CACHE_MAX_BYTES", 512<<30), MaxParallelJobs: maxJobs,
		JobTimeoutSeconds: envInt("TRAINING_JOB_TIMEOUT_SECONDS", 604800), HeartbeatInterval: envInt("TRAINING_HEARTBEAT_SECONDS", 15),
		LeaseInterval: envInt("TRAINING_LEASE_SECONDS", 20), DownloadConcurrency: envInt("TRAINING_DOWNLOAD_CONCURRENCY", 4),
	}, nil
}

func envString(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value < 1 {
		return fallback
	}
	return value
}

func envInt64(name string, fallback int64) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
	if err != nil || value < 1 {
		return fallback
	}
	return value
}

type GPU struct {
	Index           int32  `json:"index"`
	UUID            string `json:"uuid"`
	PCIBusID        string `json:"pci_bus_id,omitempty"`
	MemoryBytes     int64  `json:"memory_bytes"`
	FreeMemoryBytes int64  `json:"free_memory_bytes"`
}

type Hardware struct {
	ComputeType      string   `json:"compute_type,omitempty"`
	CPUCount         int32    `json:"cpu_count,omitempty"`
	OrderedIndices   []int32  `json:"ordered_indices"`
	AvailableIndices []int32  `json:"available_indices,omitempty"`
	GPUs             []GPU    `json:"gpus"`
	P2PMatrix        [][]bool `json:"p2p_matrix"`
	HostMemoryBytes  int64    `json:"host_memory_bytes"`
	DiskFreeBytes    int64    `json:"disk_free_bytes"`
}

type Registration struct {
	NodeName        string            `json:"node_name"`
	Hostname        string            `json:"hostname"`
	Labels          map[string]string `json:"labels"`
	Hardware        Hardware          `json:"hardware"`
	WorkerVersion   string            `json:"worker_version"`
	MaxParallelJobs int               `json:"max_parallel_jobs"`
}

type Job struct {
	ID                    string          `json:"id"`
	Version               int64           `json:"version"`
	Status                string          `json:"status"`
	Recipe                json.RawMessage `json:"recipe"`
	RecipeDigest          string          `json:"recipe_digest"`
	DatasetManifestDigest string          `json:"dataset_manifest_digest"`
	AllocatedGPUIndices   []int32         `json:"allocated_gpu_indices"`
	AllocatedGPUUUIDs     []string        `json:"allocated_gpu_uuids"`
	ProgressCurrent       int32           `json:"progress_current"`
	ProgressTotal         int32           `json:"progress_total"`
	TotalEpochs           int32           `json:"total_epochs"`
	Result                json.RawMessage `json:"result"`
}

type Claim struct {
	Job            Job    `json:"job"`
	ClaimToken     string `json:"claim_token"`
	ExecutionToken string `json:"execution_token"`
	mu             sync.RWMutex
}

func (c *Claim) jobSnapshot() Job {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Job
}

func (c *Claim) updateJob(job Job) {
	c.mu.Lock()
	if job.Version >= c.Job.Version {
		c.Job = job
	}
	c.mu.Unlock()
}

func (c *Claim) jobID() string { return c.jobSnapshot().ID }

type FileEntry struct {
	FileID       string `json:"file_id"`
	RelativePath string `json:"rel_path"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	Role         string `json:"role"`
	Split        string `json:"split,omitempty"`
}

type Manifest struct {
	ManifestDigest      string      `json:"manifest_digest"`
	SplitManifestDigest string      `json:"split_manifest_digest"`
	Classes             []string    `json:"classes"`
	Files               []FileEntry `json:"files"`
	SplitManifest       []FileEntry `json:"split_manifest,omitempty"`
	DataYAML            string      `json:"data_yaml,omitempty"`
}

type Artifact struct {
	RelativePath string `json:"relative_path"`
	Role         string `json:"role"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

type errorResponse struct {
	ErrorCode string `json:"error_code"`
}
