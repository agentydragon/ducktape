//go:build linux

package codesupervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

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
		return nil, fmt.Errorf("create Code Mode worker socket: %w", err)
	}
	defer child.Close()

	// ExtraFiles starts at fd 3. No environment credentials are inherited.
	cmd := exec.Command(l.path, "--socket-fd=3",
		"--max-message-bytes="+strconv.Itoa(int(host.limits.GetMaxWorkerMessageBytes())),
		"--max-pending="+strconv.Itoa(int(host.limits.GetMaxWorkerPendingRequests())),
	)
	cmd.Env = []string{}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		_ = parent.Close()
		return nil, fmt.Errorf("start Code Mode worker: %w", err)
	}
	_ = child.Close() // Let the supervisor observe the peer closing the socket.

	rpc := serveWorker(host, parent)
	process := &workerProcess{
		process: cmd.Process, rpc: rpc,
		done: make(chan *codemodepb.Finished, 1), exited: make(chan struct{}),
	}
	go func() {
		waitErr := cmd.Wait()
		host.cancel()
		rpc.close()

		var outcome *codemodepb.Finished
		if waitErr == nil {
			rpc.mu.Lock()
			outcome = rpc.outcome
			rpc.mu.Unlock()
		}
		process.done <- outcome
		close(process.exited)
	}()

	select {
	case <-rpc.ready:
		return process, nil
	case <-process.exited:
		// A short cell can already have completed as readiness is observed.
		select {
		case <-rpc.ready:
			return process, nil
		default:
			return nil, errors.New("Code Mode worker exited before startup")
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
