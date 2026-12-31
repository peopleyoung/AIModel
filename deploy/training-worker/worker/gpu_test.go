package main

import (
	"context"
	"errors"
	"testing"
)

type failingCommandRunner struct{}

func (failingCommandRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("command unavailable")
}

func TestParseNvidiaSMI(t *testing.T) {
	gpus, err := parseNvidiaSMI("0, GPU-a, 16384, 8192, 0000:01:00.0\n1, GPU-b, 16384, 4096, 0000:02:00.0\n")
	if err != nil || len(gpus) != 2 || gpus[0].MemoryBytes != 16384*1024*1024 {
		t.Fatalf("unexpected GPUs: %+v, %v", gpus, err)
	}
}

func TestParseTopologyKeepsSelfAndPHB(t *testing.T) {
	raw := "        GPU0 GPU1 CPU Affinity NUMA Affinity GPU NUMA ID\nGPU0    X    PHB  0-31       N/A           0\nGPU1    PHB  X    0-31       N/A           0\n"
	matrix := parseTopology(raw, 2)
	if !matrix[0][0] || !matrix[1][1] || !matrix[0][1] || !matrix[1][0] {
		t.Fatalf("unexpected topology: %#v", matrix)
	}
}

func TestGPUDiscoveryFallsBackToCPUWhenNvidiaIsUnavailable(t *testing.T) {
	hardware, err := (GPUDiscovery{Runner: failingCommandRunner{}}).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if hardware.ComputeType != "cpu" || hardware.CPUCount < 1 || len(hardware.GPUs) != 0 {
		t.Fatalf("unexpected CPU fallback hardware: %+v", hardware)
	}
}
