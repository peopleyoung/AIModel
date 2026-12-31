package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

func TestTrainingGPUClaimSelectsAFreeContiguousRange(t *testing.T) {
	hw := TrainingHardware{OrderedIndices: []int32{2, 4, 7, 9}, GPUs: []TrainingGPU{{Index: 2, UUID: "gpu-a", FreeMemoryBytes: 32 << 30}, {Index: 4, UUID: "gpu-b", FreeMemoryBytes: 32 << 30}, {Index: 7, UUID: "gpu-c", FreeMemoryBytes: 32 << 30}, {Index: 9, UUID: "gpu-d", FreeMemoryBytes: 32 << 30}}, P2PMatrix: [][]bool{{true, true, false, false}, {true, true, false, false}, {false, false, true, true}, {false, false, true, true}}}
	r := trainingrecipe.Recipe{TaskType: "yolo_detect", ModelSpec: "yolo11n", Resources: trainingrecipe.Resources{GPUCount: 2, NodeSelector: map[string]string{"zone": "a"}}}
	indices, ids, ok := allocateTrainingGPUs(hw, []int32{2}, r, map[string]string{"zone": "a"})
	if !ok || len(indices) != 2 || indices[0] != 7 || indices[1] != 9 || ids[0] != "gpu-c" || ids[1] != "gpu-d" {
		t.Fatalf("selected %v %v %t", indices, ids, ok)
	}
	if _, _, ok = allocateTrainingGPUs(hw, []int32{2, 4, 7}, r, map[string]string{"zone": "a"}); ok {
		t.Fatal("selected a non-contiguous GPU slot")
	}
	if _, _, ok = allocateTrainingGPUs(hw, nil, r, map[string]string{"zone": "b"}); ok {
		t.Fatal("ignored node selector")
	}
}

func TestTrainingCPUClaimUsesCPUWorkerWithoutGPUSlots(t *testing.T) {
	hw := TrainingHardware{ComputeType: "cpu", CPUCount: 8}
	r := trainingrecipe.Recipe{TaskType: "yolo_detect", ModelSpec: "yolo11n", Resources: trainingrecipe.Resources{DeviceType: "cpu", GPUCount: 0, CPUCount: 4}}
	indices, ids, ok := allocateTrainingResources(hw, nil, 0, r, nil)
	if !ok || len(indices) != 0 || len(ids) != 0 {
		t.Fatalf("CPU allocation = %v %v %t", indices, ids, ok)
	}
	gpu := TrainingHardware{ComputeType: "gpu", OrderedIndices: []int32{0}, GPUs: []TrainingGPU{{Index: 0, UUID: "gpu-a", FreeMemoryBytes: 32 << 30}}, P2PMatrix: [][]bool{{true}}}
	if _, _, ok := allocateTrainingResources(gpu, nil, 0, r, nil); ok {
		t.Fatal("CPU recipe was assigned to a GPU worker")
	}
	if _, _, ok := allocateTrainingResources(TrainingHardware{ComputeType: "cpu", CPUCount: 2}, nil, 0, r, nil); ok {
		t.Fatal("CPU recipe exceeded the worker CPU capacity")
	}
	if _, _, ok := allocateTrainingResources(hw, nil, 6, r, nil); ok {
		t.Fatal("CPU recipe exceeded remaining worker CPU capacity")
	}
	second := r
	second.Resources.CPUCount = 2
	if _, _, ok := allocateTrainingResources(hw, nil, 7, second, nil); ok {
		t.Fatal("CPU recipe was allocated after all worker CPU capacity was reserved")
	}
}

func TestTrainingHardwareAcceptsCPURegistration(t *testing.T) {
	if !validTrainingWorkerInput(TrainingWorkerRegistration{NodeName: "cpu-node", Labels: map[string]string{}, MaxParallelJobs: 1, Hardware: TrainingHardware{ComputeType: "cpu", CPUCount: 8}}) {
		t.Fatal("rejected CPU worker registration")
	}
}

func TestTrainingHardwareRejectsDuplicateGPUIdentity(t *testing.T) {
	if validTrainingWorkerInput(TrainingWorkerRegistration{NodeName: "node", Labels: map[string]string{}, MaxParallelJobs: 1, Hardware: TrainingHardware{OrderedIndices: []int32{0, 1}, GPUs: []TrainingGPU{{Index: 0, UUID: "same"}, {Index: 1, UUID: "same"}}}}) {
		t.Fatal("accepted duplicate physical GPU identity")
	}
}

func TestTrainingWorkerAvailabilityHidesAllocatedSlots(t *testing.T) {
	raw, err := json.Marshal(TrainingHardware{
		OrderedIndices: []int32{2, 4, 7},
		GPUs: []TrainingGPU{
			{Index: 2, UUID: "gpu-a", MemoryBytes: 24 << 30, FreeMemoryBytes: 20 << 30},
			{Index: 4, UUID: "gpu-b", MemoryBytes: 24 << 30, FreeMemoryBytes: 18 << 30},
			{Index: 7, UUID: "gpu-c", MemoryBytes: 24 << 30, FreeMemoryBytes: 16 << 30},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	available := trainingHardwareAvailability(raw, map[int32]bool{4: true})
	redacted := redactTrainingHardware(available)
	var got TrainingHardware
	if err = json.Unmarshal(redacted, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.AvailableIndices) != 2 || got.AvailableIndices[0] != 2 || got.AvailableIndices[1] != 7 {
		t.Fatalf("available indices = %v", got.AvailableIndices)
	}
	for _, gpu := range got.GPUs {
		if gpu.UUID != "" {
			t.Fatalf("physical GPU UUID was exposed: %q", gpu.UUID)
		}
	}
}

func TestTrainingArtifactPartRangeContract(t *testing.T) {
	cases := []struct {
		total     int64
		partSize  int64
		partCount int32
		number    int32
		size      int64
		rangeText string
		valid     bool
	}{
		{total: 13, partSize: 5, partCount: 3, number: 1, size: 5, rangeText: "bytes 0-4/13", valid: true},
		{total: 13, partSize: 5, partCount: 3, number: 2, size: 5, rangeText: "bytes 5-9/13", valid: true},
		{total: 13, partSize: 5, partCount: 3, number: 3, size: 3, rangeText: "bytes 10-12/13", valid: true},
		{total: 0, partSize: 5, partCount: 1, number: 1, size: 0, rangeText: "bytes */0", valid: true},
		{total: 13, partSize: 5, partCount: 3, number: 4, size: 3, rangeText: "bytes 15-17/13", valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.rangeText, func(t *testing.T) {
			size, contentRange, valid := trainingArtifactPartRange(tc.total, tc.partSize, tc.partCount, tc.number)
			if valid != tc.valid {
				t.Fatalf("valid = %t, want %t", valid, tc.valid)
			}
			if tc.valid && (size != tc.size || contentRange != tc.rangeText) {
				t.Fatalf("got size %d range %q, want %d %q", size, contentRange, tc.size, tc.rangeText)
			}
		})
	}
}

func TestTrainingDatasetSupportsStandardSingleByteRanges(t *testing.T) {
	cases := []struct {
		header string
		offset int64
		length int64
		valid  bool
	}{
		{header: "bytes=2-4", offset: 2, length: 3, valid: true},
		{header: "bytes=5-", offset: 5, length: 5, valid: true},
		{header: "bytes=-4", offset: 6, length: 4, valid: true},
		{header: "bytes=-99", offset: 0, length: 10, valid: true},
		{header: "bytes=10-", valid: false},
		{header: "bytes=4-2", valid: false},
		{header: "bytes=0-1,4-5", valid: false},
		{header: "bytes=-0", valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.header, func(t *testing.T) {
			got, valid := ParseTrainingByteRange(tc.header, 10)
			if valid != tc.valid {
				t.Fatalf("valid = %t, want %t", valid, tc.valid)
			}
			if tc.valid && (got.Offset != tc.offset || got.Length != tc.length) {
				t.Fatalf("range = %+v, want offset=%d length=%d", got, tc.offset, tc.length)
			}
		})
	}
	if _, valid := ParseTrainingByteRange("bytes=0-", 0); valid {
		t.Fatal("accepted range for empty object")
	}
}

func TestTrainingGPUClaimRequiresFullyConnectedP2PTopology(t *testing.T) {
	hw := TrainingHardware{
		OrderedIndices: []int32{0, 1, 2},
		GPUs: []TrainingGPU{
			{Index: 0, UUID: "gpu-a", FreeMemoryBytes: 32 << 30},
			{Index: 1, UUID: "gpu-b", FreeMemoryBytes: 32 << 30},
			{Index: 2, UUID: "gpu-c", FreeMemoryBytes: 32 << 30},
		},
		P2PMatrix: [][]bool{{true, true, false}, {true, true, true}, {false, true, true}},
	}
	recipe := trainingrecipe.Recipe{TaskType: "yolo_detect", ModelSpec: "yolo11n", Resources: trainingrecipe.Resources{GPUCount: 3}}
	if _, _, ok := allocateTrainingGPUs(hw, nil, recipe, nil); ok {
		t.Fatal("accepted a multi-GPU set with an incomplete P2P mesh")
	}
	hw.OrderedIndices = []int32{0, 1, 1}
	if validTrainingWorkerInput(TrainingWorkerRegistration{NodeName: "node", Labels: map[string]string{}, MaxParallelJobs: 1, Hardware: hw}) {
		t.Fatal("accepted duplicate ordered GPU indices")
	}
}

func TestTrainingCancellationAndRedaction(t *testing.T) {
	j := db.TrainingJob{Status: "running"}
	if err := requestTrainingCancel(&j, "worker token abc", nowForTrainingTest()); err != nil || j.Status != "cancelling" {
		t.Fatalf("cancel state %s %v", j.Status, err)
	}
	if got := RedactTrainingText("Authorization: Bearer secret"); got != "Authorization: [redacted]" {
		t.Fatalf("secret was not redacted: %q", got)
	}
	for _, safe := range []string{
		"training tokenizer loaded from https://docs.example.invalid/guide with sha256 " + strings.Repeat("a", 64),
		"temporary file /tmp/train/checkpoint.pt",
	} {
		if got := RedactTrainingText(safe); got != safe {
			t.Fatalf("safe training text changed: got %q want %q", got, safe)
		}
	}
	for _, sensitive := range []struct{ input, want string }{
		{"request token=abc123 failed", "request token=[redacted] failed"},
		{"training token: private-value loaded", "training token: [redacted] loaded"},
		{"auth node_token = abc access_key='private value' complete", "auth node_token = [redacted] access_key=[redacted] complete"},
		{"Authorization: Basic c2VjcmV0 finished", "Authorization: [redacted] finished"},
		{"connect postgres://trainer:secret@db.internal/train", "connect postgres://trainer:[redacted]@db.internal/train"},
		{"read /home/alice/.config/secret.yaml failed", "read [redacted_path] failed"},
	} {
		if got := RedactTrainingText(sensitive.input); got != sensitive.want {
			t.Fatalf("redaction for %q = %q, want %q", sensitive.input, got, sensitive.want)
		}
	}
	if got := RedactTrainingText("token=private-value " + strings.Repeat("x", 2100)); strings.Contains(got, "private-value") {
		t.Fatal("long log bypassed credential redaction")
	}
	now := nowForTrainingTest()
	worker := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	jobID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	claimID := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	job := db.TrainingJob{ID: jobID, WorkerID: worker, ClaimToken: claimID, LeaseUntil: pgtype.Timestamptz{Time: now.Add(-time.Second), Valid: true}, Status: "running"}
	service := TrainingService{Now: func() time.Time { return now }}
	if err := service.validateClaim(job, TrainingClaim{WorkerID: worker, JobID: jobID, ClaimToken: claimID}); !errors.Is(err, ErrTrainingLeaseLost) {
		t.Fatalf("expired lease error = %v", err)
	}
}

func nowForTrainingTest() time.Time { return time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC) }

func TestReleaseTrainingJobProgress(t *testing.T) {
	for _, tc := range []struct {
		status      string
		epoch, want int32
		stage       string
	}{
		{"succeeded", 0, 100, "succeeded"},
		{"succeeded", 36, 36, "succeeded"},
		{"failed", 36, 36, "publishing"},
	} {
		j := db.TrainingJob{Status: tc.status, TotalEpochs: 100, CurrentEpoch: tc.epoch, ProgressCurrent: tc.epoch, ProgressStage: "publishing"}
		releaseTrainingJob(&j, time.Now())
		if j.ProgressStage != tc.stage || j.CurrentEpoch != tc.want || j.ProgressCurrent != tc.want || (tc.status == "succeeded" && j.ProgressTotal != 100) {
			t.Errorf("%s at %d: got %s epoch %d progress %d/%d", tc.status, tc.epoch, j.ProgressStage, j.CurrentEpoch, j.ProgressCurrent, j.ProgressTotal)
		}
	}
}
