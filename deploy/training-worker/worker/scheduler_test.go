package main

import (
	"strings"
	"testing"
)

func TestTrainingContainerArgsQuoteMultiGPUAndUseNarrowMounts(t *testing.T) {
	args := trainingContainerArgsForPaths("image", "job", "/host/cache", "/var/lib/aimodel/training/cache", "/host/pretrained", "/var/lib/aimodel/training/pretrained", "/host/view", "/var/lib/aimodel/training/view", "/host/output", "/var/lib/aimodel/training/output", []int32{0, 1}, []string{"GPU-a", "GPU-b"}, nil, []string{"--recipe", "recipe.json"})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, `"device=GPU-a,GPU-b"`) || strings.Contains(joined, "/var/run/docker.sock") || strings.Contains(joined, "/host/data:/var/lib/aimodel/training:rw") {
		t.Fatalf("unsafe container args: %s", joined)
	}
}

func TestTrainingContainerArgsUseCPUWithoutNVIDIAFlags(t *testing.T) {
	args := trainingContainerArgsForPaths("image", "job", "/host/cache", "/var/lib/aimodel/training/cache", "/host/pretrained", "/var/lib/aimodel/training/pretrained", "/host/view", "/var/lib/aimodel/training/view", "/host/output", "/var/lib/aimodel/training/output", nil, nil, map[string]string{"TRAINING_CPU_COUNT": "6"}, []string{"--device", "cpu"})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--gpus") || strings.Contains(joined, "NVIDIA_VISIBLE_DEVICES") {
		t.Fatalf("CPU container received NVIDIA flags: %s", joined)
	}
	if !strings.Contains(joined, "--cpus 6") {
		t.Fatalf("CPU container did not receive the requested CPU quota: %s", joined)
	}
}

func TestContainerToHostPath(t *testing.T) {
	config := Config{HostDataDir: "/srv/training"}
	path, err := containerToHostPath(config, "/var/lib/aimodel/training/jobs/j/view")
	if err != nil || path != "/srv/training/jobs/j/view" {
		t.Fatalf("mapped path = %q, err = %v", path, err)
	}
	if _, err := containerToHostPath(config, "/etc/passwd"); err == nil {
		t.Fatal("expected root escape rejection")
	}
}

func TestLocalGPUDeviceListDoesNotExposeHostIndices(t *testing.T) {
	if got := localGPUDeviceList([]int32{1}); got != "0" {
		t.Fatalf("single device = %q", got)
	}
	if got := localGPUDeviceList([]int32{2, 3}); got != "0,1" {
		t.Fatalf("two devices = %q", got)
	}
}
