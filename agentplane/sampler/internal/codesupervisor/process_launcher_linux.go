//go:build linux

package codesupervisor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
)

type ProcessLauncher struct {
	path string
}

func NewProcessLauncher(path string) (*ProcessLauncher, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("Code Mode worker executable path must be absolute")
	}
	return &ProcessLauncher{path: path}, nil
}

func (l *ProcessLauncher) Launch(ctx context.Context, host *Host) (Worker, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parent, child, err := workerSocket()
	if err != nil {
		return nil, &launchFailure{kind: "socket_failed", err: fmt.Errorf("create Code Mode worker socket: %w", err)}
	}

	// ExtraFiles starts at fd 3. No environment credentials are inherited.
	cmd := exec.Command(l.path, "--socket-fd=3",
		"--supervisor-pid="+strconv.Itoa(os.Getpid()),
		"--max-message-bytes="+strconv.Itoa(int(host.limits.GetMaxWorkerMessageBytes())),
		"--max-pending="+strconv.Itoa(int(host.limits.GetMaxWorkerPendingRequests())),
		"--max-timers="+strconv.Itoa(int(host.limits.GetMaxTimers())),
	)
	cmd.Env = []string{}
	cmd.ExtraFiles = []*os.File{child}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = host.limits.GetWorkerReapTimeout().AsDuration()
	capture := &workerLog{limit: int(host.limits.GetMaxWorkerLogBytes())}
	cmd.Stdout, cmd.Stderr = capture, capture

	rpc := serveWorker(host, parent)
	process := &workerProcess{
		rpc: rpc, done: make(chan *codemodepb.Finished, 1), exited: make(chan struct{}),
	}
	started := make(chan error, 1)
	go func() {
		// Linux ties the death signal to the thread that starts the child.
		// Keep it alive until Wait has reaped the child.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		_ = child.Close() // Let the supervisor observe the peer closing the socket.
		if err != nil {
			rpc.close()
			started <- err
			return
		}
		process.process = cmd.Process
		started <- nil
		var pss <-chan int64
		stoppedSampling := make(chan struct{})
		if host.metrics != nil {
			pss = sampleWorkerMemory(cmd.Process.Pid, stoppedSampling)
		}
		waitErr := cmd.Wait()
		close(stoppedSampling)
		if pss != nil {
			host.metrics.observeProcessExit(context.WithoutCancel(ctx), cmd, <-pss)
		}
		host.cancel()
		rpc.close()
		if capture.data.Len() != 0 {
			slog.Info("Code Mode worker process output", "worker_output", capture.data.String(), "truncated", capture.truncated)
		}

		var outcome *codemodepb.Finished
		if waitErr == nil {
			rpc.mu.Lock()
			outcome = rpc.outcome
			rpc.mu.Unlock()
		}
		if outcome == nil {
			outcome = rpc.callbackInterruption()
		}
		process.done <- outcome
		close(process.exited)
	}()
	if err := <-started; err != nil {
		return nil, &launchFailure{kind: "exec_failed", err: fmt.Errorf("start Code Mode worker: %w", err)}
	}

	select {
	case <-rpc.ready:
		return process, nil
	case <-process.exited:
		// A short cell can already have completed as readiness is observed.
		select {
		case <-rpc.ready:
			return process, nil
		default:
			return nil, &launchFailure{kind: "early_exit", err: errors.New("Code Mode worker exited before startup")}
		}
	case <-ctx.Done():
		host.cancel()
		killAndReap(process, host.limits.GetWorkerReapTimeout().AsDuration())
		return nil, ctx.Err()
	}
}

type workerProcess struct {
	process *os.Process
	rpc     *workerRPC
	done    chan *codemodepb.Finished
	exited  chan struct{}
}

func (w *workerProcess) Done() <-chan *codemodepb.Finished { return w.done }
func (w *workerProcess) Stop()                             { w.rpc.requestStop() }
func (w *workerProcess) Kill()                             { _ = w.process.Kill() }

// workerLog drains both child log descriptors while retaining at most limit
// bytes. The supervisor emits the capture as a structured string field.
type workerLog struct {
	data      bytes.Buffer
	limit     int
	truncated bool
}

func (l *workerLog) Write(data []byte) (int, error) {
	keep := min(l.limit-l.data.Len(), len(data))
	if keep < len(data) {
		l.truncated = true
	}
	_, _ = l.data.Write(data[:keep])
	return len(data), nil
}
