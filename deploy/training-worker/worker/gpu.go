package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

type CommandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

type GPUDiscovery struct{ Runner CommandRunner }

func (d GPUDiscovery) Discover(ctx context.Context) (Hardware, error) {
	runner := d.Runner
	if runner == nil {
		runner = execRunner{}
	}
	output, err := runner.Run(ctx, "nvidia-smi", "--query-gpu=index,uuid,memory.total,memory.free,pci.bus_id", "--format=csv,noheader,nounits")
	if err != nil {
		return cpuHardware(), nil
	}
	gpus, err := parseNvidiaSMI(string(output))
	if err != nil {
		return cpuHardware(), nil
	}
	indices := make([]int32, len(gpus))
	for i := range gpus {
		indices[i] = gpus[i].Index
	}
	p2p := make([][]bool, len(gpus))
	for i := range p2p {
		p2p[i] = make([]bool, len(gpus))
		p2p[i][i] = true
	}
	if topology, topoErr := runner.Run(ctx, "nvidia-smi", "topo", "-m"); topoErr == nil {
		p2p = parseTopology(string(topology), len(gpus))
	}
	return Hardware{ComputeType: "gpu", CPUCount: int32(runtime.NumCPU()), OrderedIndices: indices, AvailableIndices: append([]int32(nil), indices...), GPUs: gpus, P2PMatrix: p2p}, nil
}

func cpuHardware() Hardware {
	count := runtime.NumCPU()
	if count < 1 {
		count = 1
	}
	return Hardware{ComputeType: "cpu", CPUCount: int32(count), OrderedIndices: []int32{}, AvailableIndices: []int32{}, GPUs: []GPU{}, P2PMatrix: [][]bool{}}
}

func parseNvidiaSMI(raw string) ([]GPU, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	result := make([]GPU, 0, len(lines))
	for _, line := range lines {
		fields := strings.Split(line, ",")
		if len(fields) < 5 {
			continue
		}
		index, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil || strings.TrimSpace(fields[1]) == "" {
			return nil, fmt.Errorf("invalid nvidia-smi GPU row")
		}
		total, err1 := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		free, err2 := strconv.ParseInt(strings.TrimSpace(fields[3]), 10, 64)
		if err1 != nil || err2 != nil || total < 0 || free < 0 || free > total {
			return nil, fmt.Errorf("invalid nvidia-smi memory values")
		}
		result = append(result, GPU{Index: int32(index), UUID: strings.TrimSpace(fields[1]), PCIBusID: strings.TrimSpace(fields[4]), MemoryBytes: total * 1024 * 1024, FreeMemoryBytes: free * 1024 * 1024})
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("nvidia-smi returned no GPUs")
	}
	return result, nil
}

func parseTopology(raw string, count int) [][]bool {
	matrix := make([][]bool, count)
	for i := range matrix {
		matrix[i] = make([]bool, count)
		matrix[i][i] = true
	}
	lines := strings.Split(raw, "\n")
	gpuRow := 0
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < count+1 || !strings.HasPrefix(fields[0], "GPU") {
			continue
		}
		if gpuRow >= count {
			break
		}
		for column := 0; column < count; column++ {
			value := fields[column+1]
			if column == gpuRow || value == "X" {
				matrix[gpuRow][column] = true
				continue
			}
			// PHB is a valid host-bridge path on common single-socket multi-GPU
			// systems. It is slower than NVLink, but remains usable for DDP.
			matrix[gpuRow][column] = value != "SYS" && value != "NODE" && value != "SOC"
		}
		gpuRow++
	}
	return matrix
}
