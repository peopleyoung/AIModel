// Package nuwa hosts a pinned, synthetic-only Nuwa process, without model access.
package nuwa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

const ToolName = "multica_ontology_probe"

const Description = "Run the managed Nuwa synthetic text compatibility probe. Start with synthetic=true, retrieve semantic task cards, answer using each card's expect schema and reason, then build nine declarative ontology files. No customer materials, real embedding, implementation execution, human approval or publication. Runtime, task and workspace identity are supplied by the host."

var Parameters = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["start","tasks","answer","build","report"]},"synthetic":{"type":"boolean"},"card_id":{"type":"string","maxLength":200},"answer":{"type":"object","additionalProperties":true},"reason":{"type":"string","maxLength":1000}},"required":["action"],"additionalProperties":false}`)

// Session owns an isolated temporary working directory for one task attempt.
// The runtime root must come from the daemon owner, never agent arguments.
type Session struct {
	mu                              sync.Mutex
	root, workspaceID, taskID, work string
	closed                          bool
	lifetime                        context.Context
	cancel                          context.CancelFunc
}

func NewSession(root, workspaceID, taskID string) *Session {
	lifetime, cancel := context.WithCancel(context.Background())
	return &Session{root: root, workspaceID: workspaceID, taskID: taskID, lifetime: lifetime, cancel: cancel}
}

type request struct {
	Action    string          `json:"action"`
	Synthetic *bool           `json:"synthetic,omitempty"`
	CardID    string          `json:"card_id,omitempty"`
	Answer    json.RawMessage `json:"answer,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

func failure(code string) json.RawMessage {
	next := "Build the managed component explicitly and set the daemon-owned absolute MULTICA_NUWA_DIR. Real embedding and source-text egress require separate configuration and review."
	switch code {
	case "invalid_probe_request":
		next = "Use only action, synthetic, card_id, answer and reason. Paths, commands, runtime selection and identity are host-owned."
	case "probe_session_closed":
		next = "Start a new task; probe sessions expire with their owning run."
	case "invalid_host_identity":
		next = "The host must supply a valid workspace UUID and task identity."
	case "managed_probe_process_failed":
		next = "The bounded worker stopped or failed. Inspect the managed component and start a fresh synthetic task; process error bodies are not exposed."
	}
	raw, _ := json.Marshal(map[string]any{"status": "blocked", "error": code, "production_enabled": false,
		"validation_scope": "synthetic_text_probe", "next": next})
	return raw
}

func (s *Session) Call(ctx context.Context, raw json.RawMessage) json.RawMessage {
	var input request
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 256<<10 || decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		return failure("invalid_probe_request")
	}
	switch input.Action {
	case "start", "tasks", "answer", "build", "report":
	default:
		return failure("invalid_probe_request")
	}
	if (input.Action != "answer" && (input.CardID != "" || len(input.Answer) > 0 || input.Reason != "")) ||
		(input.Action != "start" && input.Synthetic != nil) {
		return failure("invalid_probe_request")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return failure("probe_session_closed")
	}
	if s.root == "" {
		return failure("managed_component_not_configured")
	}
	if _, err := uuid.Parse(s.workspaceID); err != nil || s.taskID == "" {
		return failure("invalid_host_identity")
	}
	if s.work == "" {
		if err := validateDistribution(s.root); err != nil {
			return failure("managed_component_incompatible")
		}
		var err error
		s.work, err = os.MkdirTemp("", "multica-nuwa-")
		if err != nil {
			return failure("probe_workspace_unavailable")
		}
	}
	payload, _ := json.Marshal(struct {
		request
		WorkspaceID string `json:"workspace_id"`
		TaskID      string `json:"task_id"`
	}{input, s.workspaceID, s.taskID})
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.lifetime, cancel)
	defer stop()
	// No PATH discovery, business tokens, model tokens, or agent custom env.
	cmd := exec.CommandContext(callCtx, filepath.Join(s.root, ".venv", "bin", "python"), "-I", "-B", filepath.Join(s.root, "worker.py"), s.work)
	cmd.Dir = s.work
	cmd.Env = []string{"HOME=" + s.work, "TMPDIR=" + s.work, "LANG=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(payload)
	output := &boundedOutput{remaining: 2 << 20}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return failure("managed_probe_process_failed")
	}
	var result map[string]any
	if json.Unmarshal(output.buffer.Bytes(), &result) != nil || result["production_enabled"] != false || result["status"] == nil {
		return failure("invalid_probe_response")
	}
	return append(json.RawMessage(nil), output.buffer.Bytes()...)
}

func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.work != "" {
		_ = os.RemoveAll(s.work)
		s.work = ""
	}
}

type boundedOutput struct {
	buffer    bytes.Buffer
	remaining int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.remaining {
		return 0, errors.New("probe output exceeds limit")
	}
	b.remaining -= len(p)
	return b.buffer.Write(p)
}

func validateDistribution(root string) error {
	invalid := errors.New("invalid managed Nuwa distribution")
	if !filepath.IsAbs(root) {
		return invalid
	}
	var manifest struct {
		Protocol     int               `json:"protocol"`
		Version      string            `json:"nuwa_version"`
		Python       string            `json:"python_version"`
		Source       string            `json:"source_sha256"`
		Dependencies string            `json:"dependencies_sha256"`
		Files        map[string]string `json:"files"`
	}
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.Protocol != 1 || manifest.Version != "0.9.8.4" || manifest.Python != "3.12.13" ||
		manifest.Source != "906576f1d803958c5242b4a36a2a10c0ad9e7cd73b839b638ec5e53b5f66e019" {
		return invalid
	}
	for _, name := range []string{"worker.py", "probe.py", "extraction_worker.py", "schema.py", "fixture.txt", "source.lock.json", "requirements.lock"} {
		if len(manifest.Files[name]) != 64 {
			return invalid
		}
	}
	for name, want := range manifest.Files {
		if !filepath.IsLocal(name) {
			return invalid
		}
		data, err := os.ReadFile(filepath.Join(root, name))
		got := sha256.Sum256(data)
		if err != nil || hex.EncodeToString(got[:]) != want {
			return invalid
		}
	}
	if manifest.Files["requirements.lock"] != manifest.Dependencies {
		return invalid
	}
	info, err := os.Stat(filepath.Join(root, ".venv", "bin", "python"))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return invalid
	}
	return nil
}
