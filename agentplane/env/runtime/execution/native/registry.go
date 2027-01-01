package native

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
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
	if p.idleTimer == nil || p.outputWaiters != 0 {
		return
	}
	if left := time.Until(p.expires); left > 0 {
		p.idleTimer.Reset(left)
		return
	}
	p.idleTimer = nil
	if !p.exited && p.killReason == 0 {
		p.killReason = ExitIdleTimeout
	}
	p.requestReapLocked()
}

func (p *process) finishOutputWait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.outputWaiters--
	if p.outputWaiters == 0 && p.idleTimer != nil {
		p.expires = time.Now().Add(p.idle)
		p.idleTimer.Reset(p.idle)
	}
}

// Lookup and listing share this provisional ownership rule. Environments
// checks the bound Identity independently before forwarding each call.
func (r *Processes) owns(p *process) bool {
	return p.owner == r.caller
}

var (
	ErrExecutorRestarted = errors.New("executor restarted, process lost")
	ErrStdinClosed       = errors.New("process stdin is closed")
)

func (s *Server) newProcessID() string {
	var raw [32]byte
	copy(raw[:], s.lifetime[:])
	rand.Read(raw[16:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func (r *Processes) find(id string) (*process, error) {
	if len(id) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, ErrUnknownProcess
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	if err != nil || len(raw) != 32 {
		return nil, ErrUnknownProcess
	}
	if !bytes.Equal(raw[:16], r.table.server.lifetime[:]) {
		return nil, ErrExecutorRestarted
	}
	p, err := r.table.get(id)
	if err != nil || !r.owns(p) {
		return nil, ErrUnknownProcess
	}
	return p, nil
}

func (r *Processes) lookup(id string) (*process, error) {
	p, err := r.find(id)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.idleTimer != nil {
		p.expires = time.Now().Add(p.idle)
	}
	p.mu.Unlock()
	return p, nil
}

type LimitError struct {
	Field   string
	Maximum string
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("%s exceeds the configured maximum of %s", e.Field, e.Maximum)
}

func (e *LimitError) Unwrap() error { return ErrInvalidRequest }

func durationLimit(field string, limit time.Duration) error {
	return &LimitError{Field: field, Maximum: fmt.Sprintf("%gs", limit.Seconds())}
}

type OutputRequest struct {
	MinBytes int
	Offset   uint64
	MaxBytes *int32
	Wait     *time.Duration
}

func (r *Processes) page(req OutputRequest, start bool) (PageRequest, error) {
	limits := r.table.server.limits.GetUnaryProcesses()
	page := PageRequest{MinBytes: req.MinBytes, Offset: req.Offset, MaxBytes: int(limits.GetMaxOutputBytes()), WaitForClose: start}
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
	if page.Wait < 0 {
		return PageRequest{}, fmt.Errorf("%w: wait must be nonnegative", ErrInvalidRequest)
	}
	if page.Wait > limits.GetMaxWait().AsDuration() {
		return PageRequest{}, durationLimit("wait", limits.GetMaxWait().AsDuration())
	}
	if page.MaxBytes <= 0 {
		return PageRequest{}, fmt.Errorf("%w: max_bytes must be positive", ErrInvalidRequest)
	}
	if page.MaxBytes > int(limits.GetMaxOutputBytes()) {
		return PageRequest{}, &LimitError{Field: "max_bytes", Maximum: fmt.Sprint(limits.GetMaxOutputBytes())}
	}
	return page, nil
}

func (r *Processes) Start(ctx context.Context, req StartRequest, idle time.Duration, output OutputRequest) (string, OutputPage, error) {
	if req.ProcessID != "" {
		return "", OutputPage{}, fmt.Errorf("%w: caller cannot choose a process ID", ErrInvalidRequest)
	}
	if idle <= 0 {
		return "", OutputPage{}, fmt.Errorf("%w: idle_timeout must be positive", ErrInvalidRequest)
	}
	if limit := r.table.server.limits.GetUnaryProcesses().GetMaxIdleTimeout().AsDuration(); idle > limit {
		return "", OutputPage{}, durationLimit("idle_timeout", limit)
	}
	page, err := r.page(output, true)
	if err != nil {
		return "", OutputPage{}, err
	}
	if err := ctx.Err(); err != nil {
		return "", OutputPage{}, err
	}
	req.ProcessID = r.table.server.newProcessID()
	if err := r.table.start(req, r.caller, idle); err != nil {
		return "", OutputPage{}, err
	}
	p, err := r.table.get(req.ProcessID)
	if err != nil {
		return req.ProcessID, OutputPage{}, err
	}
	defer p.finishOutputWait()
	result, err := r.table.ReadPage(ctx, req.ProcessID, page)
	return req.ProcessID, result, err
}

func (r *Processes) Read(ctx context.Context, id string, output OutputRequest) (OutputPage, error) {
	page, err := r.page(output, false)
	if err != nil {
		return OutputPage{}, err
	}
	p, err := r.find(id)
	if err != nil {
		return OutputPage{}, err
	}
	p.mu.Lock()
	p.outputWaiters++
	p.mu.Unlock()
	defer p.finishOutputWait()
	return r.table.ReadPage(ctx, id, page)
}

func (r *Processes) Write(ctx context.Context, id string, data []byte, closeStdin bool) error {
	if _, err := r.lookup(id); err != nil {
		return err
	}
	result, err := r.table.writeContext(ctx, id, rand.Text(), data, closeStdin)
	if err == nil && result == "stdinClosed" {
		return ErrStdinClosed
	}
	if err == nil && result == "unknownProcess" {
		return ErrUnknownProcess
	}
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

type ExitReason int

const (
	ExitNormal ExitReason = iota + 1
	ExitSignal
	ExitIdleTimeout
	ExitTerminated
)

type ProcessSummary struct {
	Argv           []string
	StartedAt      time.Time
	ExitReason     ExitReason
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
		result = append(result, ProcessSummary{ID: id, Argv: slices.Clone(p.cmd.Args), StartedAt: p.startedAt, ExitReason: p.exitReason, Exited: p.exited, Closed: p.closed, ExitCode: p.exitCode})
		p.mu.Unlock()
	}
	// ProcessIDs is sorted by ID, which breaks ties for equal start times.
	slices.SortStableFunc(result, func(a, b ProcessSummary) int {
		return a.StartedAt.Compare(b.StartedAt)
	})
	return result
}

var ErrProcessRunning = errors.New("process has not closed")

func (r *Processes) Release(id string) error {
	p, err := r.find(id)
	if err != nil {
		return err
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
