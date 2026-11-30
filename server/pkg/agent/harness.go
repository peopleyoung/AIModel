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
	Distribution harness.Distribution
	Profile      harness.Profile
	Env          []string
	InputBlocks  []map[string]any
}
type harnessBackend struct{ options HarnessOptions }

func NewHarness(options HarnessOptions) Backend { return &harnessBackend{options: options} }

func (b *harnessBackend) Execute(parent context.Context, prompt string, opts ExecOptions) (*Session, error) {
	p := b.options.Profile
	p.WorkDir = opts.Cwd
	if err := os.MkdirAll(p.Home, 0700); err != nil {
		return nil, err
	}
	runDir, err := os.MkdirTemp(p.Home, "run-")
	if err != nil {
		return nil, err
	}
	p.LaunchHome = runDir
	patch, err := p.Patch(b.options.Distribution)
	if err != nil {
		os.RemoveAll(runDir)
		return nil, err
	}
	patchPath := filepath.Join(runDir, "cordis.patch.json")
	if err = os.WriteFile(patchPath, patch, 0600); err != nil {
		os.RemoveAll(runDir)
		return nil, err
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
		return nil, err
	}
	out, outputWriter, err := os.Pipe()
	if err != nil {
		in.Close()
		cancel()
		os.RemoveAll(runDir)
		return nil, err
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
		return nil, err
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
		return err
	}
	go func() {
		started := time.Now()
		result := Result{Status: "failed", SessionID: sessionID, Usage: map[string]TokenUsage{}}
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
			select {
			case <-exited:
			case <-time.After(2 * time.Second):
				_ = process.Stop()
				<-exited
			}
			close(stopWatch)
			out.Close()
			cancel()
			os.RemoveAll(runDir)
			result.DurationMs = time.Since(started).Milliseconds()
			close(messages)
			results <- result
			close(results)
		}()
		fail := func(err error) {
			if b.options.Diagnostics != nil {
				fmt.Fprintln(b.options.Diagnostics, "Harness transport:", err)
			}
			result.Status = "failed"
			result.Error = "DeepSeek Harness execution failed"
			if errors.Is(err, context.DeadlineExceeded) {
				result.Status = "timeout"
				result.Error = "DeepSeek Harness execution timed out"
			} else if ctx.Err() != nil {
				result.Status = "cancelled"
				result.Error = "DeepSeek Harness execution cancelled"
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
		if err == nil && opts.ResumeSessionID != "" {
			err = peer.call(hc, "session/resume", map[string]any{"sessionId": sessionID}, nil)
			if err == nil {
				err = peer.call(hc, "session/working-directory/set", map[string]any{"sessionId": sessionID, "path": p.WorkDir}, nil)
			}
		}
		done()
		if err != nil {
			fail(err)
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
		if err != nil || receipt.MessageID == "" {
			if err == nil {
				err = errors.New("missing prompt receipt")
			}
			fail(err)
			return
		}
		emit(Message{Type: MessageStatus, Status: "running", SessionID: sessionID})
		ready.Store(opts.EnableTaskSupplement)
		var lastEnd, flushed int64
		outcome := ""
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
						result.Error = "DeepSeek Harness stopped: " + outcome
					}
				}
				terminal.Store(true)
				return
			}
			select {
			case err := <-wait:
				if err != nil {
					fail(err)
					return
				}
				waited = true
			case <-ctx.Done():
				fail(ctx.Err())
				return
			case f, ok := <-peer.notifications:
				if !ok {
					fail(io.ErrUnexpectedEOF)
					return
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
				if json.Unmarshal(f.Params, &n) != nil || n.SessionID != sessionID {
					continue
				}
				if f.Method == "multica.session-flushed" {
					if !n.Committed {
						fail(errors.New("Harness persistence failed"))
						return
					}
					flushed = max(flushed, n.Seq)
					continue
				}
				if f.Method != "session.event" {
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
							Code string `json:"code"`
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
					if b.options.Diagnostics != nil {
						fmt.Fprintln(b.options.Diagnostics, n.Event.Type, err)
					}
					fail(errors.New("invalid Harness event"))
					return
				}
				switch n.Event.Type {
				case "turn/end":
					lastEnd = n.Event.Seq
					outcome = data.Reason.Kind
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

// Only known SDK error codes cross the product boundary. Provider messages and
// unknown codes may contain credentials or private request content.
func harnessModelFailure(code string) string {
	switch code {
	case "INVALID_REQUEST":
		return "DeepSeek Harness model request rejected (INVALID_REQUEST); check the model API protocol and request limits"
	case "AUTH", "INVALID_CREDENTIAL":
		return "DeepSeek Harness model authentication failed (" + code + ")"
	case "RATE_LIMIT", "QUOTA", "ACCOUNT_QUOTA":
		return "DeepSeek Harness model rate limited (" + code + ")"
	case "SERVER":
		return "DeepSeek Harness model service failed (SERVER)"
	case "CONTEXT_WINDOW_EXCEEDED":
		return "DeepSeek Harness model context limit exceeded (CONTEXT_WINDOW_EXCEEDED)"
	case "TIMEOUT":
		return "DeepSeek Harness model request timed out (TIMEOUT)"
	case "TRANSPORT", "STREAM_CLOSED":
		return "DeepSeek Harness model connection failed (" + code + ")"
	case "EMPTY_RESPONSE":
		return "DeepSeek Harness model returned an empty response (EMPTY_RESPONSE)"
	case "UNSUPPORTED_REASONING_EFFORT":
		return "DeepSeek Harness model reasoning setting is unsupported (UNSUPPORTED_REASONING_EFFORT)"
	default:
		return ""
	}
}
