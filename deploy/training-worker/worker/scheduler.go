package main

import (
	"context"
	"fmt"
	"strings"
)

type ContainerRunner interface {
	Start(context.Context, string, []string) (string, error)
	Wait(context.Context, string) error
	Stop(context.Context, string) error
	Kill(context.Context, string) error
	Remove(context.Context, string) error
}

type DockerRunner struct{ Runner CommandRunner }

func (d DockerRunner) command(ctx context.Context, args ...string) error {
	runner := d.Runner
	if runner == nil {
		runner = execRunner{}
	}
	_, err := runner.Run(ctx, "docker", args...)
	return err
}

func (d DockerRunner) Start(ctx context.Context, name string, args []string) (string, error) {
	runner := d.Runner
	if runner == nil {
		runner = execRunner{}
	}
	output, err := runner.Run(ctx, "docker", append([]string{"run", "-d", "--name", name}, args...)...)
	return strings.TrimSpace(string(output)), err
}

func (d DockerRunner) Stop(ctx context.Context, name string) error {
	return d.command(ctx, "stop", "--time", "30", name)
}

func (d DockerRunner) Wait(ctx context.Context, name string) error {
	runner := d.Runner
	if runner == nil {
		runner = execRunner{}
	}
	output, err := runner.Run(ctx, "docker", "wait", name)
	if err != nil {
		if detail := strings.TrimSpace(string(output)); detail != "" {
			return fmt.Errorf("docker wait failed: %s: %w", detail, err)
		}
		return fmt.Errorf("docker wait failed: %w", err)
	}
	exitCode := strings.TrimSpace(string(output))
	if exitCode != "0" {
		if exitCode == "" {
			exitCode = "unknown"
		}
		return fmt.Errorf("training container exited with code %s", exitCode)
	}
	return nil
}

func (d DockerRunner) Kill(ctx context.Context, name string) error {
	return d.command(ctx, "kill", name)
}

func (d DockerRunner) Remove(ctx context.Context, name string) error {
	return d.command(ctx, "rm", "--force", name)
}

func trainingContainerArgsForPaths(image, name, hostCache, cacheMount, hostPretrained, pretrainedMount, hostView, viewMount, hostOutput, outputMount string, indices []int32, uuids []string, env map[string]string, command []string) []string {
	visible := strings.Join(uuids, ",")
	if visible == "" {
		parts := make([]string, len(indices))
		for i, index := range indices {
			parts[i] = fmt.Sprintf("%d", index)
		}
		visible = strings.Join(parts, ",")
	}
	args := []string{"--label", "aimodel.training=true", "--label", "aimodel.training.job=" + name, "--ipc", "host", "--env", "TRAINING_ALLOW_NETWORK=false"}
	if visible != "" {
		args = append(args, "--gpus", fmt.Sprintf("\"device=%s\"", visible), "--env", "NVIDIA_VISIBLE_DEVICES="+visible)
	} else if cpuCount := strings.TrimSpace(env["TRAINING_CPU_COUNT"]); cpuCount != "" {
		args = append(args, "--cpus", cpuCount)
	}
	for key, value := range env {
		args = append(args, "--env", key+"="+value)
	}
	for _, mount := range []string{
		hostCache + ":" + cacheMount + ":ro",
		hostPretrained + ":" + pretrainedMount + ":ro",
		hostView + ":" + viewMount + ":ro",
		hostOutput + ":" + outputMount + ":rw",
	} {
		if strings.HasPrefix(mount, ":") {
			continue
		}
		args = append(args, "--volume", mount)
	}
	args = append(args, "--network", "none", image)
	return append(args, command...)
}
