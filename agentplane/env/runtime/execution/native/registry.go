package native

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"
)

var ErrProcessesDisabled = errors.New("caller-owned processes are not configured")

// Processes is a caller's view of the native table. It has no attachment or
// transport lifetime. Only the backend can choose a new process ID.
type Processes struct {
	table  *Session
	caller Attribution
}

func (s *Server) Processes(caller Attribution) (*Processes, error) {
	if s.owned == nil {
		return nil, ErrProcessesDisabled
	}
	if (caller.SessionID == "") == (caller.IdentityUID == "") {
		return nil, fmt.Errorf("%w: exactly one attribution required", ErrInvalidRequest)
	}
	return &Processes{table: s.owned, caller: caller}, nil
}

func (p *process) stopIdleLocked() {
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
}

func (p *process) expireIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.idleTimer == nil {
		return
	}
	if left := time.Until(p.expires); left > 0 {
		p.idleTimer.Reset(left)
		return
	}
	p.idleTimer = nil
	p.requestReapLocked()
}

// All access and enumeration go through the same attribution check.
func (r *Processes) owns(p *process) bool {
	return p.owner == r.caller
}

func (r *Processes) lookup(id string) (*process, error) {
	p, err := r.table.get(id)
	if err != nil || !r.owns(p) {
		return nil, ErrUnknownProcess
	}
	p.mu.Lock()
	if p.idleTimer != nil {
		p.expires = time.Now().Add(p.idle)
	}
	p.mu.Unlock()
	return p, nil
}

type OutputRequest struct {
	Offset   uint64
	MaxBytes *int32
	Wait     *time.Duration
}

func (r *Processes) page(req OutputRequest, start bool) (PageRequest, error) {
	limits := r.table.server.limits.GetUnaryProcesses()
	page := PageRequest{Offset: req.Offset, MaxBytes: int(limits.GetMaxOutputBytes()), WaitForClose: start}
	if start {
		if req.Offset != 0 {
			return PageRequest{}, fmt.Errorf("%w: start offset must be zero", ErrInvalidRequest)
		}
		page.Wait = limits.GetStartWait().AsDuration()
	}
	if req.Wait != nil {
		page.Wait = *req.Wait
	}
	if req.MaxBytes != nil {
		page.MaxBytes = int(*req.MaxBytes)
	}
	if page.Wait < 0 || page.Wait > limits.GetMaxWait().AsDuration() || page.MaxBytes <= 0 || page.MaxBytes > int(limits.GetMaxOutputBytes()) {
		return PageRequest{}, fmt.Errorf("%w: output request outside configured limits", ErrInvalidRequest)
	}
	return page, nil
}

func (r *Processes) Start(ctx context.Context, req StartRequest, idle time.Duration, output OutputRequest) (string, OutputPage, error) {
	if idle <= 0 || idle > r.table.server.limits.GetUnaryProcesses().GetMaxIdleTimeout().AsDuration() || req.ProcessID != "" {
		return "", OutputPage{}, fmt.Errorf("%w: invalid idle timeout or caller-selected process ID", ErrInvalidRequest)
	}
	page, err := r.page(output, true)
	if err != nil {
		return "", OutputPage{}, err
	}
	if err := ctx.Err(); err != nil {
		return "", OutputPage{}, err
	}
	req.ProcessID = rand.Text()
	if err := r.table.start(req, r.caller, idle); err != nil {
		return "", OutputPage{}, err
	}
	result, err := r.table.ReadPage(ctx, req.ProcessID, page)
	return req.ProcessID, result, err
}

func (r *Processes) Read(ctx context.Context, id string, output OutputRequest) (OutputPage, error) {
	page, err := r.page(output, false)
	if err != nil {
		return OutputPage{}, err
	}
	if _, err := r.lookup(id); err != nil {
		return OutputPage{}, err
	}
	return r.table.ReadPage(ctx, id, page)
}

func (r *Processes) Write(ctx context.Context, id string, data []byte) error {
	if _, err := r.lookup(id); err != nil {
		return err
	}
	_, err := r.table.WriteContext(ctx, id, rand.Text(), data)
	return err
}

func (r *Processes) Signal(id string) error {
	if _, err := r.lookup(id); err != nil {
		return err
	}
	return r.table.Signal(id)
}

func (r *Processes) Terminate(id string) (bool, error) {
	if _, err := r.lookup(id); err != nil {
		return false, err
	}
	return r.table.Terminate(id)
}

type ProcessSummary struct {
	ID             string
	Exited, Closed bool
	ExitCode       *int
}

func (r *Processes) List() []ProcessSummary {
	var result []ProcessSummary
	for _, id := range r.table.ProcessIDs() {
		p, err := r.table.get(id)
		if err != nil || !r.owns(p) {
			continue
		}
		p.mu.Lock()
		result = append(result, ProcessSummary{ID: id, Exited: p.exited, Closed: p.closed, ExitCode: p.exitCode})
		p.mu.Unlock()
	}
	return result
}

var ErrProcessRunning = errors.New("process has not closed")

func (r *Processes) Release(id string) error {
	p, err := r.table.get(id)
	if err != nil || !r.owns(p) {
		return ErrUnknownProcess
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if !closed {
		return ErrProcessRunning
	}
	r.table.reclaim(id, p)
	return nil
}
