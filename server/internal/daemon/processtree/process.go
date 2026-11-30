package processtree

import (
	"errors"
	"os/exec"
	"sync"
)

// Process owns a streaming command's platform process group or Job Object.
// Wait has one caller; Stop may run concurrently to interrupt blocked stdio.
type Process struct {
	cmd        *exec.Cmd
	controller *controller
	mu         sync.Mutex
	finished   bool
}

func Start(cmd *exec.Cmd) (*Process, error) {
	c, err := newController(cmd)
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		c.close()
		return nil, err
	}
	if err = c.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		c.close()
		return nil, err
	}
	return &Process{cmd: cmd, controller: c}, nil
}
func (p *Process) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return nil
	}
	return p.controller.stop(p.cmd)
}
func (p *Process) Wait() error {
	err := p.cmd.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.controller.close()
	p.finished = true
	return errors.Join(err, p.controller.finish(p.cmd))
}
