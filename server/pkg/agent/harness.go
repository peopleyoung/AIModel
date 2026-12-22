package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"github.com/multica-ai/multica/server/pkg/harness"
)

// HarnessOptions contains only managed process and official profile inputs.
type HarnessOptions struct {
	Diagnostics  io.Writer
	OnFailure    func(error)
	Distribution harness.Distribution
	Profile      harness.Profile
	Env          []string
	InputBlocks  []map[string]any
}

// HarnessStageError adds lifecycle context while preserving the underlying error.
type HarnessStageError struct {
	Stage  string
	Method string
	Err    error
}

func (e *HarnessStageError) Error() string {
	return "AIModel 智能引擎执行失败"
}

func (e *HarnessStageError) Unwrap() error { return e.Err }

func harnessStageError(stage, method string, err error) error {
	if err == nil {
		return nil
	}
	var existing *HarnessStageError
	if errors.As(err, &existing) {
		return err
	}
	return &HarnessStageError{Stage: stage, Method: method, Err: err}
}

type harnessBackend struct{ options HarnessOptions }

func NewHarness(options HarnessOptions) Backend { return &harnessBackend{options: options} }

func (b *harnessBackend) setupFailure(stage, method string, err error) error {
	err = harnessStageError(stage, method, err)
	if b.options.OnFailure != nil {
		b.options.OnFailure(err)
	}
	return err
}

func (b *harnessBackend) Execute(parent context.Context, prompt string, opts ExecOptions) (*Session, error) {
	p := b.options.Profile
	p.WorkDir = opts.Cwd
	if err := os.MkdirAll(p.Home, 0700); err != nil {
		return nil, b.setupFailure("initialize", "", err)
	}
	runDir, err := os.MkdirTemp(p.Home, "run-")
	if err != nil {
		return nil, b.setupFailure("initialize", "", err)
	}
	p.LaunchHome = runDir
	patch, err := p.Patch(b.options.Distribution)
	if err != nil {
		os.RemoveAll(runDir)
		return nil, b.setupFailure("initialize", "", err)
	}
	patchPath := filepath.Join(runDir, "cordis.patch.json")
	if err = os.WriteFile(patchPath, patch, 0600); err != nil {
		os.RemoveAll(runDir)
		return nil, b.setupFailure("initialize", "", err)
	}
	ctx, cancel := context.WithCancel(parent)
	if opts.Timeout > 0 {
		cancel()
		ctx, cancel = context.WithTimeout(parent, opts.Timeout)
	}
	cmd := exec.Command(b.options.Distribution.Node, b.options.Distribution.Entry, "--profile", "sdk", "--patch", patchPath)
	cmd.Dir = p.WorkDir
	cmd.Env = append(append([]string{}, b.options.Env...), "DSH_HOME="+runDir)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		os.RemoveAll(runDir)
		return nil, b.setupFailure("initialize", "", err)
	}
	out, outputWriter, err := os.Pipe()
	if err != nil {
		in.Close()
		cancel()
		os.RemoveAll(runDir)
		return nil, b.setupFailure("initialize", "", err)
	}
	cmd.Stdout = outputWriter
	// Diagnostics are local and bounded by the OS pipe, never copied to product
	// results where provider errors could contain request credentials.
	cmd.Stderr = b.options.Diagnostics
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	process, err := processtree.Start(cmd)
	outputWriter.Close()
	if err != nil {
		out.Close()
		in.Close()
		cancel()
		os.RemoveAll(runDir)
		return nil, b.setupFailure("initialize", "", err)
	}
	peer := newHarnessPeer(in, out)
	exited := make(chan error, 1)
	go func() { exited <- process.Wait() }()
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			select {
			case <-time.After(4 * time.Second):
				_ = process.Stop()
			case <-stopWatch:
			}
		case <-stopWatch:
		}
	}()
	messages := make(chan Message, 128)
	results := make(chan Result, 1)
	var terminal, ready atomic.Bool
	var delivery sync.Mutex
	var supplementMu sync.Mutex
	var supplementErr error
	accepting := true
	generation := uint64(0)
	sessionID := opts.ResumeSessionID
	if sessionID == "" {
		sessionID = uuid.NewString()
	}
	session := &Session{Messages: messages, Result: results, TerminalObserved: terminal.Load, SupplementReady: ready.Load}
	session.Supplement = func(c context.Context, text string) error {
		delivery.Lock()
		defer delivery.Unlock()
		if !accepting || !ready.Load() {
			return errors.New("Harness run is no longer accepting input")
		}
		c, done := context.WithTimeout(c, 15*time.Second)
		defer done()
		var receipt struct {
			MessageID string `json:"messageId"`
		}
		err := peer.call(c, "session/prompt", map[string]any{"sessionId": sessionID, "contentBlocks": []any{map[string]any{"type": "text", "text": text}}}, &receipt)
		if err == nil && receipt.MessageID == "" {
			err = errors.New("Harness prompt has no receipt")
		}
		if err == nil {
			generation++
		}
		err = harnessStageError("prompt", "session/prompt", err)
		if err != nil {
			supplementMu.Lock()
			if supplementErr == nil {
				supplementErr = err
			} else {
				supplementErr = errors.Join(supplementErr, err)
			}
			supplementMu.Unlock()
		}
		return err
	}
	go func() {
		started := time.Now()
		result := Result{Status: "failed", SessionID: sessionID, Usage: map[string]TokenUsage{}}
		var failureErr error
		emit := func(m Message) {
			select {
			case messages <- m:
			case <-ctx.Done():
			}
		}
		defer func() {
			ready.Store(false)
			delivery.Lock()
			accepting = false
			delivery.Unlock()
			// The terminal barrier precedes bounded cleanup, preserving a committed
			// result even if a provider takes time to dispose background jobs.
			shutdownCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
			_ = peer.call(shutdownCtx, "shutdown", nil, nil)
			done()
			_ = in.Close()
			var exitErr error
			select {
			case exitErr = <-exited:
			case <-time.After(2 * time.Second):
				_ = process.Stop()
				exitErr = <-exited
			}
			close(stopWatch)
			out.Close()
			cancel()
			os.RemoveAll(runDir)
			result.DurationMs = time.Since(started).Milliseconds()
			close(messages)
			supplementMu.Lock()
			diagnosticErr := supplementErr
			supplementMu.Unlock()
			if failureErr != nil {
				if diagnosticErr == nil {
					diagnosticErr = failureErr
				} else {
					diagnosticErr = errors.Join(failureErr, diagnosticErr)
				}
			}
			cancelledWithoutFailure := result.Status == "cancelled" && diagnosticErr != nil && harnessCancellationOnly(diagnosticErr)
			if exitErr != nil && (result.Status != "completed" || diagnosticErr != nil) && !cancelledWithoutFailure {
				diagnosticErr = errors.Join(diagnosticErr, fmt.Errorf("Harness process exit: %w", exitErr))
			}
			if diagnosticErr != nil && b.options.OnFailure != nil {
				b.options.OnFailure(diagnosticErr)
			}
			results <- result
			close(results)
		}()
		fail := func(stage, method string, err error) {
			failureErr = harnessStageError(stage, method, err)
			result.Status = "failed"
			result.Error = "AIModel 智能引擎执行失败"
			if errors.Is(err, context.DeadlineExceeded) {
				result.Status = "timeout"
				result.Error = "AIModel 智能引擎执行超时"
			} else if ctx.Err() != nil {
				result.Status = "cancelled"
				result.Error = "AIModel 智能引擎执行已取消"
			}
			emit(Message{Type: MessageError, Content: result.Error})
		}
		handshake := opts.HandshakeTimeout
		if handshake <= 0 {
			handshake = 30 * time.Second
		}
		hc, done := context.WithTimeout(ctx, handshake)
		var initialized struct {
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		}
		err := peer.call(hc, "initialize", map[string]any{"cwd": p.WorkDir, "provider": "multica", "model": p.Model, "maxTokens": p.MaxOutputTokens, "capabilities": map[string]any{"userQuestions": false}, "approvalRequests": false}, &initialized)
		if err == nil && initialized.ServerInfo.Name != "deepseek-harness-sdk-runtime" {
			err = errors.New("unexpected Harness server identity")
		}
		if err != nil {
			err = harnessStageError("initialize", "initialize", err)
		}
		if err == nil && opts.ResumeSessionID != "" {
			err = peer.call(hc, "session/resume", map[string]any{"sessionId": sessionID}, nil)
			if err != nil {
				err = harnessStageError("resume", "session/resume", err)
			}
			if err == nil {
				err = peer.call(hc, "session/working-directory/set", map[string]any{"sessionId": sessionID, "path": p.WorkDir}, nil)
				if err != nil {
					err = harnessStageError("working_directory", "session/working-directory/set", err)
				}
			}
		}
		done()
		if err != nil {
			var stageErr *HarnessStageError
			stage, method := "initialize", "initialize"
			if errors.As(err, &stageErr) {
				stage, method = stageErr.Stage, stageErr.Method
			}
			fail(stage, method, err)
			return
		}
		blocks := []map[string]any{{"type": "text", "text": prompt}}
		blocks = append(blocks, b.options.InputBlocks...)
		pc, done := context.WithTimeout(ctx, 15*time.Second)
		var receipt struct {
			MessageID string `json:"messageId"`
		}
		err = peer.call(pc, "session/prompt", map[string]any{"sessionId": sessionID, "contentBlocks": blocks}, &receipt)
		done()
		if err != nil {
			err = harnessStageError("prompt", "session/prompt", err)
		}
		if err != nil || receipt.MessageID == "" {
			if err == nil {
				err = harnessStageError("prompt", "session/prompt", errors.New("missing prompt receipt"))
			}
			fail("prompt", "session/prompt", err)
			return
		}
		emit(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
		ready.Store(opts.EnableTaskSupplement)
		var lastEnd, flushed int64
		outcome := ""
		outcomeCode := ""
		outcomeMessage := ""
		var outcomeError string
		wait := make(chan error, 1)
		startWait := func() {
			go func() { wait <- peer.call(ctx, "session/wait", map[string]any{"sessionId": sessionID}, nil) }()
		}
		startWait()
		waited := false
		expectedGeneration := uint64(0)
		for {
			// SDK wait replies follow its session notifications. Consume the
			// queued events before assessing the latest terminal and flush.
			if waited && lastEnd > 0 && flushed >= lastEnd && len(peer.notifications) == 0 {
				delivery.Lock()
				if generation != expectedGeneration {
					expectedGeneration = generation
					delivery.Unlock()
					waited = false
					startWait()
					continue
				}
				accepting = false
				ready.Store(false)
				delivery.Unlock()
				if outcome == "completed" {
					result.Status = "completed"
				} else {
					result.Status = "failed"
					result.Error = outcomeError
					if result.Error == "" {
						result.Error = "AIModel 智能引擎已停止：" + outcome
					}
					failureErr = harnessStageError("wait", "session/wait", fmt.Errorf(
						"Harness turn ended with outcome %q, code %q, message: %s",
						limitedDiagnosticText(outcome, 64),
						limitedDiagnosticText(outcomeCode, 64),
						limitedDiagnosticText(outcomeMessage, harnessRPCMessageLimit),
					))
				}
				terminal.Store(true)
				return
			}
			select {
			case err := <-wait:
				if err != nil {
					fail("wait", "session/wait", err)
					return
				}
				waited = true
			case <-ctx.Done():
				fail("wait", "session/wait", ctx.Err())
				return
			case f, ok := <-peer.notifications:
				if !ok {
					closeErr := peer.closeErr()
					if closeErr == nil {
						closeErr = io.ErrUnexpectedEOF
					}
					fail("wait", "session/wait", closeErr)
					return
				}
				if f.Method != "multica.session-flushed" && f.Method != "session.event" {
					continue
				}
				var n struct {
					SessionID string `json:"sessionId"`
					Seq       int64  `json:"seq"`
					Committed bool   `json:"committed"`
					Event     struct {
						Type string          `json:"type"`
						Seq  int64           `json:"seq"`
						Data json.RawMessage `json:"data"`
					} `json:"event"`
				}
				if err := json.Unmarshal(f.Params, &n); err != nil {
					fail("event_decode", f.Method, err)
					return
				}
				if n.SessionID != sessionID {
					continue
				}
				if f.Method == "multica.session-flushed" {
					if !n.Committed {
						fail("event_decode", f.Method, errors.New("Harness persistence failed"))
						return
					}
					flushed = max(flushed, n.Seq)
					continue
				}
				switch n.Event.Type {
				case "turn/end", "assistant/message", "tool/call", "tool/result":
				default:
					continue
				}
				var data struct {
					Reason struct {
						Kind  string `json:"kind"`
						Error struct {
							Code    string `json:"code"`
							Message string `json:"message"`
						} `json:"error"`
					} `json:"reason"`
					CallID    string `json:"callId"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
					Message   struct {
						Content []struct {
							Type string `json:"type"`
							Text string `json:"text"`
						} `json:"content"`
						ToolCallID string `json:"toolCallId"`
					} `json:"message"`
					Usage *struct {
						Input  int64 `json:"inputTokens"`
						Output int64 `json:"outputTokens"`
						Read   int64 `json:"cacheReadTokens"`
						Write  int64 `json:"cacheWriteTokens"`
					} `json:"usage"`
				}
				if err := json.Unmarshal(n.Event.Data, &data); err != nil {
					fail("event_decode", n.Event.Type, fmt.Errorf("invalid Harness event: %w", err))
					return
				}
				switch n.Event.Type {
				case "turn/end":
					lastEnd = n.Event.Seq
					outcome = data.Reason.Kind
					outcomeCode = data.Reason.Error.Code
					outcomeMessage = data.Reason.Error.Message
					outcomeError = harnessModelFailure(data.Reason.Error.Code)
				case "assistant/message":
					var text strings.Builder
					for _, block := range data.Message.Content {
						if block.Type == "text" {
							text.WriteString(block.Text)
						} else if block.Type == "reasoning" {
							emit(Message{Type: MessageThinking, Content: block.Text})
						}
					}
					if text.Len() > 0 {
						result.Output = text.String()
						emit(Message{Type: MessageText, Content: result.Output})
					}
					if data.Usage != nil {
						u := result.Usage[p.Model]
						u.InputTokens += data.Usage.Input
						u.OutputTokens += data.Usage.Output
						u.CacheReadTokens += data.Usage.Read
						u.CacheWriteTokens += data.Usage.Write
						result.Usage[p.Model] = u
					}
				case "tool/call":
					var input map[string]any
					_ = json.Unmarshal([]byte(data.Arguments), &input)
					emit(Message{Type: MessageToolUse, Tool: data.Name, CallID: data.CallID, Input: input})
				case "tool/result":
					var text strings.Builder
					for _, block := range data.Message.Content {
						text.WriteString(block.Text)
					}
					emit(Message{Type: MessageToolResult, CallID: data.Message.ToolCallID, Output: text.String()})
				}
			}
		}
	}()
	return session, nil
}

var _ Backend = (*harnessBackend)(nil)

func harnessCancellationOnly(err error) bool {
	if err == nil {
		return false
	}
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		children := many.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !harnessCancellationOnly(child) {
				return false
			}
		}
		return true
	}
	if next := errors.Unwrap(err); next != nil {
		return harnessCancellationOnly(next)
	}
	return errors.Is(err, context.Canceled)
}

// Only known SDK error codes cross the product boundary. Provider messages and
// unknown codes may contain credentials or private request content.
func harnessModelFailure(code string) string {
	switch code {
	case "INVALID_REQUEST":
		return "模型请求被拒绝（INVALID_REQUEST），请检查模型 API 协议与请求参数限制"
	case "AUTH", "INVALID_CREDENTIAL":
		return "模型认证失败（" + code + "），请检查模型 API Key 配置"
	case "RATE_LIMIT", "QUOTA", "ACCOUNT_QUOTA":
		return "模型服务触发限流或配额不足（" + code + "）"
	case "SERVER":
		return "模型服务内部异常（SERVER）"
	case "CONTEXT_WINDOW_EXCEEDED":
		return "超出模型上下文长度限制（CONTEXT_WINDOW_EXCEEDED）"
	case "TIMEOUT":
		return "模型请求超时（TIMEOUT）"
	case "TRANSPORT", "STREAM_CLOSED":
		return "模型网络连接中断（" + code + "）"
	case "EMPTY_RESPONSE":
		return "模型返回空响应（EMPTY_RESPONSE）"
	case "UNSUPPORTED_REASONING_EFFORT":
		return "当前模型不支持所选推理强度设置（UNSUPPORTED_REASONING_EFFORT）"
	default:
		return ""
	}
}
