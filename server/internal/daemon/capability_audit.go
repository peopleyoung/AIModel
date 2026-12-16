package daemon

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type capabilityAuditEvent struct {
	ServerID         string `json:"server_id,omitempty"`
	ServerName       string `json:"server_name"`
	ToolName         string `json:"tool_name"`
	SchemaDigest     string `json:"schema_digest"`
	ArgumentsSHA256  string `json:"arguments_sha256"`
	ArgumentsPreview string `json:"arguments_preview"`
	Status           string `json:"status"`
	ErrorCode        string `json:"error_code"`
	DurationMs       int32  `json:"duration_ms"`
}

type capabilityAuditSink interface {
	Record(ev capabilityAuditEvent)
}

type capabilityAuditRecorder struct {
	client      *Client
	daemonToken string
	taskID      string
	logger      *slog.Logger

	mu     sync.Mutex
	buffer []capabilityAuditEvent
	closed bool
	ch     chan struct{}
	done   chan struct{}
}

func newCapabilityAuditRecorder(client *Client, daemonToken, taskID string, logger *slog.Logger) *capabilityAuditRecorder {
	if client == nil || daemonToken == "" || taskID == "" {
		return nil
	}
	r := &capabilityAuditRecorder{
		client:      client,
		daemonToken: daemonToken,
		taskID:      taskID,
		logger:      logger,
		ch:          make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	go r.loop()
	return r
}

func (r *capabilityAuditRecorder) Record(ev capabilityAuditEvent) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	// Cap in-memory buffer so an unreachable server never grows memory unbounded.
	if len(r.buffer) < 512 {
		r.buffer = append(r.buffer, ev)
	}
	r.mu.Unlock()
	select {
	case r.ch <- struct{}{}:
	default:
	}
}

func (r *capabilityAuditRecorder) loop() {
	defer close(r.done)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.ch:
			r.flushBatch()
		case <-ticker.C:
			r.flushBatch()
		}
		r.mu.Lock()
		closed := r.closed && len(r.buffer) == 0
		r.mu.Unlock()
		if closed {
			return
		}
	}
}

func (r *capabilityAuditRecorder) flushBatch() {
	for {
		r.mu.Lock()
		if len(r.buffer) == 0 {
			r.mu.Unlock()
			return
		}
		n := len(r.buffer)
		if n > 32 {
			n = 32
		}
		batch := make([]capabilityAuditEvent, n)
		copy(batch, r.buffer[:n])
		r.buffer = r.buffer[n:]
		r.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := r.client.RecordCapabilityAudit(ctx, r.daemonToken, r.taskID, batch)
		cancel()
		if err != nil && r.logger != nil {
			r.logger.Warn("capability broker audit flush failed", "task_id", r.taskID, "count", len(batch), "error", err)
		}
	}
}

func (r *capabilityAuditRecorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.mu.Unlock()
	select {
	case r.ch <- struct{}{}:
	default:
	}
	select {
	case <-r.done:
	case <-time.After(3 * time.Second):
	}
}
