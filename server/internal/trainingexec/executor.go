// Package trainingexec implements an operator-provisioned persistent job
// protocol. An adapter must deduplicate ensure by run ID and preserve terminal
// cancellation tombstones. It never receives Multica or storage credentials.
package trainingexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var ErrUnavailable = errors.New("training executor unavailable")
var ErrProtocol = errors.New("training executor protocol violation")

type Descriptor struct {
	ID                string `json:"id"`
	CodeSHA256        string `json:"code_sha256"`
	EnvironmentSHA256 string `json:"environment_sha256"`
}
type Resources struct {
	CPUs      int `json:"cpus"`
	MemoryMiB int `json:"memory_mib"`
	GPUs      int `json:"gpus"`
}

func (limit Resources) Allows(budget Resources) bool {
	return budget.CPUs > 0 && budget.CPUs <= limit.CPUs &&
		budget.MemoryMiB > 0 && budget.MemoryMiB <= limit.MemoryMiB &&
		budget.GPUs >= 0 && budget.GPUs <= limit.GPUs
}

type Input struct {
	Role           string `json:"role"`
	Directory      string `json:"directory"`
	ManifestDigest string `json:"manifest_digest"`
}
type Request struct {
	Version         int             `json:"version"`
	Operation       string          `json:"operation"`
	RunID           string          `json:"run_id"`
	SpecDigest      string          `json:"spec_digest"`
	JobID           string          `json:"job_id"`
	WorkDirectory   string          `json:"work_directory"`
	OutputDirectory string          `json:"output_directory"`
	Spec            json.RawMessage `json:"spec"`
	Inputs          []Input         `json:"inputs"`
	Resources       *Resources      `json:"resources,omitempty"`
	StopConditions  string          `json:"stop_conditions,omitempty"`
	PlanDigest      string          `json:"plan_digest,omitempty"`
}
type Output struct {
	Path string `json:"path"`
	Role string `json:"role"`
}
type Evaluation struct {
	Device  string             `json:"device"`
	Metrics map[string]float64 `json:"metrics"`
}
type Response struct {
	Version    int         `json:"version"`
	JobID      string      `json:"job_id"`
	State      string      `json:"state"`
	Outputs    []Output    `json:"outputs,omitempty"`
	Evaluation *Evaluation `json:"evaluation,omitempty"`
}
type Executor interface {
	Descriptor() Descriptor
	Call(context.Context, Request) (Response, error)
}
type CommandConfig struct {
	Descriptor
	Executable       string `json:"executable"`
	ExecutableSHA256 string `json:"executable_sha256"`
}
type Command struct{ config CommandConfig }

func DigestValid(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func NewCommand(config CommandConfig) (*Command, error) {
	if config.ID == "" || len(config.ID) > 100 || strings.ContainsAny(config.ID, "/\\:\x00\r\n") || !DigestValid(config.CodeSHA256) || !DigestValid(config.EnvironmentSHA256) || !DigestValid(config.ExecutableSHA256) || !filepath.IsAbs(config.Executable) {
		return nil, ErrProtocol
	}
	c := &Command{config: config}
	if err := c.checkExecutable(); err != nil {
		return nil, err
	}
	return c, nil
}
func (c *Command) Descriptor() Descriptor { return c.config.Descriptor }
func (c *Command) checkExecutable() error {
	info, err := os.Lstat(c.config.Executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0022 != 0 || info.Size() > 64<<20 {
		return ErrUnavailable
	}
	f, err := os.Open(c.config.Executable)
	if err != nil {
		return ErrUnavailable
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, io.LimitReader(f, 64<<20+1)); err != nil || hex.EncodeToString(h.Sum(nil)) != c.config.ExecutableSHA256 {
		return ErrUnavailable
	}
	return nil
}
func ValidateResponse(response Response) error {
	if response.Version != 1 || len(response.JobID) > 200 || strings.ContainsAny(response.JobID, "\x00\r\n") || len(response.Outputs) > 1000 {
		return ErrProtocol
	}
	switch response.State {
	case "queued", "running", "succeeded", "failed", "cancelled":
	default:
		return ErrProtocol
	}
	if response.State != "cancelled" && response.JobID == "" {
		return ErrProtocol
	}
	if response.Evaluation != nil {
		if response.State != "succeeded" || response.Evaluation.Device == "" || len(response.Evaluation.Device) > 2000 || len(response.Evaluation.Metrics) == 0 || len(response.Evaluation.Metrics) > 30 {
			return ErrProtocol
		}
		for key, value := range response.Evaluation.Metrics {
			if key == "" || len(key) > 100 || math.IsNaN(value) || math.IsInf(value, 0) {
				return ErrProtocol
			}
		}
	}
	return nil
}

// StatusAbsent is an authoritative lookup by run ID before a job ID is known.
// Adapters must return an error if they cannot establish absence.
func StatusAbsent(request Request, response Response) bool {
	return request.Operation == "status" && request.JobID == "" && response.Version == 1 &&
		response.State == "not_found" && response.JobID == "" && len(response.Outputs) == 0 && response.Evaluation == nil
}

type boundedOutput struct {
	data     []byte
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	limit := (1 << 20) - len(b.data)
	if len(p) > limit {
		b.overflow = true
		p = p[:max(0, limit)]
	}
	b.data = append(b.data, p...)
	return n, nil
}
func (c *Command) Call(ctx context.Context, request Request) (Response, error) {
	var response Response
	if request.Version != 1 || (request.Operation != "ensure" && request.Operation != "status" && request.Operation != "cancel") {
		return response, ErrProtocol
	}
	if err := c.checkExecutable(); err != nil {
		return response, err
	}
	raw, err := json.Marshal(request)
	if err != nil || len(raw) > 1<<20 {
		return response, ErrProtocol
	}
	operation, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(operation, c.config.Executable)
	command.WaitDelay = time.Second
	command.Stdin = bytes.NewReader(raw)
	// Deliberately do not inherit the server environment. The installed adapter
	// can use an operator-managed credential file for its job platform.
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TZ=UTC"}
	var out boundedOutput
	command.Stdout = &out
	command.Stderr = io.Discard
	if err = command.Run(); err != nil {
		return response, ErrUnavailable
	}
	if out.overflow {
		return response, ErrProtocol
	}
	decoder := json.NewDecoder(bytes.NewReader(out.data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&response); err != nil {
		return response, ErrProtocol
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return response, ErrProtocol
	}
	if err = ValidateResponse(response); err != nil && !StatusAbsent(request, response) {
		return response, err
	}
	return response, nil
}
