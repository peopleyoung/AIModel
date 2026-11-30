package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

type harnessFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// The peer owns bounded framing and concurrent SDK requests, never session state.
type harnessPeer struct {
	writer        io.WriteCloser
	writeMu       sync.Mutex
	mu            sync.Mutex
	next          uint64
	pending       map[string]chan harnessFrame
	notifications chan harnessFrame
	done          chan struct{}
	err           error
}

func newHarnessPeer(in io.WriteCloser, out io.Reader) *harnessPeer {
	p := &harnessPeer{writer: in, pending: map[string]chan harnessFrame{}, notifications: make(chan harnessFrame, 256), done: make(chan struct{})}
	go p.read(out)
	return p
}
func (p *harnessPeer) read(out io.Reader) {
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 65536), 16<<20)
	defer func() {
		p.mu.Lock()
		if p.err == nil {
			p.err = io.ErrUnexpectedEOF
		}
		p.mu.Unlock()
		close(p.done)
		close(p.notifications)
	}()
	for scanner.Scan() {
		var f harnessFrame
		if json.Unmarshal(scanner.Bytes(), &f) != nil || f.JSONRPC != "2.0" {
			p.mu.Lock()
			p.err = errors.New("invalid Harness stdio frame")
			p.mu.Unlock()
			return
		}
		if f.Method != "" {
			// This profile does not advertise host questions or approvals. Never answer
			// an unexpected host request with an implicit grant.
			if len(f.ID) > 0 {
				p.mu.Lock()
				p.err = errors.New("unsupported Harness host request")
				p.mu.Unlock()
				return
			}
			select {
			case p.notifications <- f:
			default:
				p.mu.Lock()
				p.err = errors.New("Harness notification buffer exceeded")
				p.mu.Unlock()
				return
			}
			continue
		}
		p.mu.Lock()
		ch := p.pending[string(f.ID)]
		p.mu.Unlock()
		if ch != nil {
			select {
			case ch <- f:
			default:
			}
		}
	}
	p.mu.Lock()
	p.err = scanner.Err()
	p.mu.Unlock()
}
func (p *harnessPeer) call(ctx context.Context, method string, params any, out any) error {
	p.mu.Lock()
	p.next++
	id := fmt.Sprint(p.next)
	ch := make(chan harnessFrame, 1)
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.nextID(id), "method": method, "params": params})
	if err != nil {
		return err
	}
	written := make(chan error, 1)
	go func() {
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		_, err := p.writer.Write(append(raw, '\n'))
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		// Closing the OS pipe interrupts a blocked write and retires this peer.
		_ = p.writer.Close()
		return ctx.Err()
	case <-p.done:
		_ = p.writer.Close()
	}
	decode := func(f harnessFrame) error {
		if f.Error != nil {
			return fmt.Errorf("Harness %s: %s", method, f.Error.Message)
		}
		if len(f.Result) == 0 {
			return errors.New("Harness response has no result")
		}
		if out != nil {
			return json.Unmarshal(f.Result, out)
		}
		return nil
	}
	select {
	case f := <-ch:
		return decode(f)
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		// A final response may have arrived immediately before EOF.
		select {
		case f := <-ch:
			return decode(f)
		default:
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.err
	}
}
func (p *harnessPeer) nextID(id string) json.RawMessage { return json.RawMessage(id) }
