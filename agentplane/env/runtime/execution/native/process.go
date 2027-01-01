package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type StartRequest struct {
	ProcessID   string
	Argv        []string
	Cwd         string
	Environment []string
	TTY         bool
	PipeStdin   bool
	Arg0        *string
}

// ManagedCommand is an externally supervised process owned until Release completes.
type ManagedCommand interface {
	Wait(context.Context) (int, syscall.Signal, error)
	Signal(context.Context, syscall.Signal) error
	Release(context.Context) error
}

// CommandLauncher starts the command in its configured resource domain and borrows
// the supplied descriptors until it returns. The caller retains descriptor ownership.
type CommandLauncher func(context.Context, *exec.Cmd, bool) (ManagedCommand, error)

type process struct {
	owner              Attribution
	idle               time.Duration
	expires            time.Time
	idleTimer          *time.Timer
	retentionTimer     *time.Timer
	outputWaiters      int
	mu                 sync.Mutex
	reapRequested      bool
	reaped             bool
	ownershipLost      bool
	cmd                *exec.Cmd
	managed            ManagedCommand
	chunks             []Chunk
	outputOffset       uint64 // Byte position of the retained beginning, across all streams.
	bytes              int
	next               uint64
	changed            chan struct{}
	exited, closed     bool
	exitCode           *int
	startedAt          time.Time
	exitReason         ExitReason
	killReason         ExitReason
	exitSeq, closedSeq *uint64
	streamsClosed      bool
	outputDisabled     bool
	server             *Server
	session            *Session
	id                 string
	readers            []*os.File
	failure            *string

	writeMu      sync.Mutex
	writes       map[string]struct{}
	stdin        *os.File
	stdinClosed  bool
	stdinEOF     bool
	stdinQueue   [][]byte
	stdinBytes   int
	stdinChanged chan struct{}
	stdinDone    chan struct{}
}

func (s *Session) Start(r StartRequest) error {
	return s.start(r, s.owner, 0)
}

func (s *Session) start(r StartRequest, owner Attribution, idle time.Duration) error {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return errors.New("child wait ownership requires linux amd64 or arm64")
	}
	if r.ProcessID == "" || len(r.Argv) == 0 || r.Argv[0] == "" {
		return fmt.Errorf("%w: %w: process ID and argv required", ErrInvalidRequest, ErrStartRefused)
	}
	for i, arg := range r.Argv {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: %w: argv[%d] contains NUL", ErrInvalidRequest, ErrStartRefused, i)
		}
	}
	dir, err := filePath(r.Cwd)
	if err != nil {
		return fmt.Errorf("%w: cwd %q: %w", ErrStartRefused, r.Cwd, err)
	}
	if len(r.ProcessID) > 256 {
		return fmt.Errorf("%w: process ID too long", ErrInvalidRequest)
	}
	if err := s.reserve(r.ProcessID); err != nil {
		return err
	}
	// The ID stays reserved while PATH lookup and the launcher run without s.mu.
	started := false
	defer func() {
		if !started {
			s.mu.Lock()
			delete(s.starting, r.ProcessID)
			s.mu.Unlock()
			s.server.processCount.Add(-1)
		}
		s.starts.Done()
	}()
	// Only preflight can promise no launch. Files may change before exec;
	// a lost launcher response must still be treated as uncertain.
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%w: cwd %q: %w", ErrStartRefused, r.Cwd, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: cwd %q is not a directory", ErrStartRefused, r.Cwd)
	}
	if err := unix.Access(dir, unix.X_OK); err != nil {
		return fmt.Errorf("%w: cwd %q: %w", ErrStartRefused, r.Cwd, err)
	}
	executable := r.Argv[0]
	if !strings.ContainsRune(executable, '/') {
		path := "/bin:/usr/bin"
		for _, e := range r.Environment {
			if k, v, ok := strings.Cut(e, "="); ok && k == "PATH" {
				path = v
			}
		}
		found := ""
		for _, part := range filepath.SplitList(path) {
			if part == "" {
				part = "."
			}
			if !filepath.IsAbs(part) {
				part = filepath.Join(dir, part)
			}
			candidate := filepath.Join(part, executable)
			if info, e := os.Stat(candidate); e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
				found = candidate
				break
			}
		}
		if found == "" {
			return fmt.Errorf("%w: executable %q not found in child PATH", ErrStartRefused, executable)
		}
		executable = found
	}
	path := executable
	if !filepath.IsAbs(path) {
		// Preserve symlinks followed by "..", as the child would.
		path = dir + "/" + path
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || unix.Access(path, unix.X_OK) != nil {
		return fmt.Errorf("%w: cannot execute %q", ErrStartRefused, r.Argv[0])
	}
	cmd := exec.Command(path, r.Argv[1:]...)
	cmd.Args[0] = r.Argv[0]
	if r.Arg0 != nil {
		cmd.Args[0] = *r.Arg0
	}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append([]string{}, r.Environment...)
	var stdout, stderr, stdoutWrite, stderrWrite *os.File
	var stdin *os.File
	stream := "stdout"
	if r.TTY {
		stdout, stdoutWrite, err = openPTY()
		if err != nil {
			return err
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdoutWrite, stdoutWrite, stdoutWrite
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
		stream = "pty"
		stdin = stdout
	} else {
		stdout, stdoutWrite, err = os.Pipe()
		if err != nil {
			return err
		}
		stderr, stderrWrite, err = os.Pipe()
		if err != nil {
			stdout.Close()
			stdoutWrite.Close()
			return err
		}
		cmd.Stdout, cmd.Stderr = stdoutWrite, stderrWrite
		if r.PipeStdin {
			var read *os.File
			read, stdin, err = os.Pipe()
			if err != nil {
				stdout.Close()
				stdoutWrite.Close()
				stderr.Close()
				stderrWrite.Close()
				return err
			}
			cmd.Stdin = read
			defer read.Close()
		}
	}
	if stdin != nil {
		// Go may fall back to blocking I/O when registering a file with its
		// poller fails. The writer must be interruptible when we close stdin.
		err = stdin.SetWriteDeadline(time.Time{})
	}
	var managed ManagedCommand
	if err == nil {
		if s.server.launcher == nil {
			err = cmd.Start()
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), s.server.commandStartup)
			managed, err = s.server.launcher(ctx, cmd, r.TTY)
			cancel()
			if err == nil && managed == nil {
				err = errors.New("command launcher returned no owner")
			}
		}
	}
	if err != nil {
		stdout.Close()
		stdoutWrite.Close()
		if stderr != nil {
			stderr.Close()
			stderrWrite.Close()
		}
		if stdin != nil {
			stdin.Close()
		}
		return err
	}
	stdoutWrite.Close()
	if stderrWrite != nil {
		stderrWrite.Close()
	}
	p := &process{startedAt: time.Now(), cmd: cmd, managed: managed, stdin: stdin, changed: make(chan struct{}), next: 1, server: s.server, session: s, id: r.ProcessID}
	if stdin != nil {
		p.writes = make(map[string]struct{})
		p.stdinChanged = make(chan struct{})
		p.stdinDone = make(chan struct{})
		go p.writeStdin()
	}
	p.readers = []*os.File{stdout}
	if stderr != nil {
		p.readers = append(p.readers, stderr)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	started = true
	delete(s.starting, r.ProcessID)
	// A close that began during the launch waits on s.starts and then reclaims this process.
	s.processes[r.ProcessID] = p
	p.owner = owner
	if idle > 0 {
		// Publish with Start's output wait already counted.
		p.outputWaiters = 1
		p.idle = idle
		p.expires = time.Now().Add(idle)
		p.idleTimer = time.AfterFunc(idle, p.expireIdle)
	}
	s.signalChange()
	var reads sync.WaitGroup
	reads.Add(1)
	go p.readPipe(stream, stdout, &reads)
	if stderr != nil {
		reads.Add(1)
		go p.readPipe("stderr", stderr, &reads)
	}
	if managed != nil {
		go p.observeManagedExit()
	} else {
		go p.observeExit()
	}
	go func() {
		reads.Wait()
		stdout.Close()
		if stderr != nil {
			stderr.Close()
		}
		p.mu.Lock()
		p.streamsClosed = true
		p.maybeClose()
		p.notify()
		p.mu.Unlock()
	}()
	return nil
}

// reserve claims a process ID and a global process slot for one Start.
func (s *Session) reserve(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	maximum := s.server.limits.GetMaxProcessesPerSession()
	if s == s.server.owned {
		maximum = s.server.limits.GetMaxProcesses()
	}
	if len(s.processes)+len(s.starting) >= int(maximum) {
		return errors.New("process limit reached")
	}
	if _, ok := s.processes[id]; ok {
		return ErrProcessExists
	}
	if _, ok := s.starting[id]; ok {
		return ErrProcessExists
	}
	for {
		n := s.server.processCount.Load()
		if n >= int64(s.server.limits.GetMaxProcesses()) {
			return errors.New("global process limit reached")
		}
		if s.server.processCount.CompareAndSwap(n, n+1) {
			break
		}
	}
	s.starting[id] = struct{}{}
	s.starts.Add(1)
	return nil
}

// childSiginfo matches Linux siginfo_t's SIGCHLD union on amd64 and arm64.
// Other architectures are rejected before process launch.
type childSiginfo struct {
	Signo  int32
	Errno  int32
	Code   int32
	_      int32
	Pid    int32
	Uid    uint32
	Status int32
	_      [100]byte
}

func waitChild(pid int, info *childSiginfo) error {
	return unix.Waitid(unix.P_PID, pid, (*unix.Siginfo)(unsafe.Pointer(info)), unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil)
}

// observeExit retains the leader as a zombie until cleanup. This reserves its
// PID and process-group ID while descendants can still exist, and allows all
// group signals to be serialized with the one eventual Cmd.Wait.
func (p *process) observeExit() {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var info childSiginfo
		err := p.server.waitChild(p.cmd.Process.Pid, &info)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			p.mu.Lock()
			p.ownershipLost = true
			p.mu.Unlock()
			p.server.fail(fmt.Errorf("lost wait ownership of child %d: %w", p.cmd.Process.Pid, err))
			return
		}
		if info.Pid != 0 {
			// Linux asm-generic/siginfo.h: x/sys/unix does not expose CLD_*.
			const (
				cldExited = 1
				cldKilled = 2
				cldDumped = 3
			)
			code := int(info.Status)
			switch info.Code {
			case cldExited:
			case cldKilled, cldDumped:
				code += 128
			default:
				p.mu.Lock()
				p.ownershipLost = true
				p.mu.Unlock()
				p.server.fail(fmt.Errorf("unexpected waitid child code %d", info.Code))
				return
			}
			p.mu.Lock()
			var signal syscall.Signal
			if info.Code != cldExited {
				signal = syscall.Signal(info.Status)
			}
			p.recordExitLocked(code, signal)
			p.mu.Unlock()
			return
		}
		<-ticker.C
	}
}

// observeManagedExit waits for the external owner instead of attempting waitid on a non-child.
func (p *process) observeManagedExit() {
	code, signal, err := p.managed.Wait(context.Background())
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.ownershipLost = true
		p.server.fail(fmt.Errorf("lost managed process ownership: %w", err))
		return
	}
	p.recordExitLocked(code, signal)
}

func (p *process) recordExitLocked(code int, signal syscall.Signal) {
	switch {
	case signal == 0:
		p.exitReason = ExitNormal
	case signal == syscall.SIGKILL && p.killReason != 0:
		p.exitReason = p.killReason
	default:
		p.exitReason = ExitSignal
	}
	p.exited = true
	seq := p.next
	p.next++
	p.exitSeq = &seq
	p.exitCode = &code
	p.maybeClose()
	p.notify()
	if p.reapRequested {
		p.reapLocked()
	}
}

// requestReapLocked signals only while the unreaped leader still reserves the
// group ID. Reaping happens exactly once, after exit has been observed.
func (p *process) requestReapLocked() {
	if p.reaped || p.reapRequested || p.ownershipLost {
		return
	}
	if p.managed != nil {
		ctx, cancel := context.WithTimeout(context.Background(), p.server.commandFence)
		err := p.managed.Release(ctx)
		cancel()
		if err != nil {
			p.ownershipLost = true
			p.server.fail(fmt.Errorf("release managed process: %w", err))
			return
		}
		p.reapRequested = true
		if p.exited {
			p.reapLocked()
		}
		return
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		p.server.fail(fmt.Errorf("signal owned process group %d: %w", p.cmd.Process.Pid, err))
		return
	}
	p.reapRequested = true
	if p.exited {
		p.reapLocked()
	}
}

func (p *process) reapLocked() {
	if p.reaped {
		return
	}
	p.reaped = true
	if p.managed != nil {
		p.server.processCount.Add(-1)
		return
	}
	err := p.cmd.Wait()
	p.server.processCount.Add(-1)
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		p.server.fail(fmt.Errorf("reap child %d: %w", p.cmd.Process.Pid, err))
	}
}

func (p *process) maybeClose() {
	if p.exited && p.streamsClosed && !p.closed {
		p.stopIdleLocked()
		p.closed = true
		seq := p.next
		p.next++
		p.closedSeq = &seq
		retention := p.server.limits.GetProcessRetention()
		if p.session == p.server.owned {
			retention = p.server.limits.GetProcessService().GetRetention()
		}
		p.retentionTimer = time.AfterFunc(retention.AsDuration(), func() { p.session.reclaim(p.id, p) })
	}
}

// reclaim releases a closed process on explicit release or retention expiry.
func (s *Session) reclaim(id string, p *process) {
	s.mu.Lock()
	if s.closed || s.processes[id] != p {
		s.mu.Unlock()
		return
	}
	p.mu.Lock()
	if !p.closed {
		p.mu.Unlock()
		s.mu.Unlock()
		return
	}
	delete(s.processes, id)
	if p.retentionTimer != nil {
		p.retentionTimer.Stop()
	}
	// Releasing a managed process is a slow external call; other processes must not wait on s.mu.
	s.mu.Unlock()
	p.requestReapLocked()
	p.outputDisabled = true
	s.server.outputBytes.Add(-int64(p.bytes))
	p.bytes = 0
	p.chunks = nil
	p.mu.Unlock()
	p.disposeWrites()
}

func (s *Session) get(id string) (*process, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.processes[id]
	if s.closed || p == nil {
		return nil, ErrUnknownProcess
	}
	return p, nil
}

func (s *Session) Signal(id string) error {
	p, err := s.get(id)
	if err != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exited || p.reaped || p.reapRequested || p.ownershipLost {
		return nil
	}
	if p.managed != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return p.managed.Signal(ctx, syscall.SIGINT)
	}
	return syscall.Kill(-p.cmd.Process.Pid, syscall.SIGINT)
}

func (s *Session) Terminate(id string) (bool, error) {
	p, err := s.get(id)
	if err != nil {
		return false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exited || p.reaped || p.reapRequested || p.ownershipLost {
		return false, nil
	}
	if p.managed != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = p.managed.Signal(ctx, syscall.SIGKILL)
	} else {
		err = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
	if err == nil {
		p.killReason = ExitTerminated
	}
	return true, err
}
