package supervision

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cosi-project/runtime/pkg/controller/runtime"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"go.uber.org/zap"
)

// The backend deliberately returns a live process after its launch caller has
// canceled. Cleanup must join that late result before proving the launch fenced.
type heldLaunchBackend struct {
	entered, releaseStart, enteredStop, releaseStop chan struct{}
	stopErr                                         error
	handle                                          *heldLaunchHandle
}

func (*heldLaunchBackend) validate() error { return nil }
func (b *heldLaunchBackend) start(context.Context) (processHandle, error) {
	close(b.entered)
	<-b.releaseStart
	b.handle = &heldLaunchHandle{backend: b, waitDone: make(chan struct{})}
	return b.handle, nil
}

type heldLaunchHandle struct {
	backend  *heldLaunchBackend
	waitDone chan struct{}
	complete sync.Once
}

func (*heldLaunchHandle) PID() int                { return 123 }
func (h *heldLaunchHandle) Done() <-chan struct{} { return h.waitDone }
func (*heldLaunchHandle) Stdin() *os.File         { return nil }
func (*heldLaunchHandle) Stdout() io.Reader       { return strings.NewReader("") }
func (*heldLaunchHandle) Stderr() io.Reader       { return strings.NewReader("") }
func (*heldLaunchHandle) CloseStdin() error       { return nil }

func (h *heldLaunchHandle) Wait(ctx context.Context) (int, error) {
	select {
	case <-h.waitDone:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (h *heldLaunchHandle) Stop(context.Context) error {
	b := h.backend
	close(b.enteredStop)
	<-b.releaseStop
	if b.stopErr != nil {
		return b.stopErr
	}
	h.complete.Do(func() { close(h.waitDone) })
	return nil
}

func TestManagedLaunchCancellationProvesOnlyCompletedFence(t *testing.T) {
	for _, failedFence := range []bool{false, true} {
		name := "fenced"
		if failedFence {
			name = "failed fence"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				store := state.WrapCore(inmem.NewState())
				engine, err := runtime.NewRuntime(store, zap.L())
				if err != nil {
					t.Fatal(err)
				}
				var workers sync.WaitGroup
				host := NewHost(ctx, store, processTestNamespace, RuntimeDomain, &workers, func(err error) { t.Errorf("process observations: %v", err) })
				if err := engine.RegisterQController(host.Controller()); err != nil {
					t.Fatal(err)
				}
				engineDone := make(chan error, 1)
				go func() { engineDone <- engine.Run(ctx) }()
				defer func() { cancel(); <-engineDone; workers.Wait() }()
				backend := &heldLaunchBackend{entered: make(chan struct{}), releaseStart: make(chan struct{}), enteredStop: make(chan struct{}), releaseStop: make(chan struct{})}
				fenceErr := errors.New("process domain still populated")
				if failedFence {
					backend.stopErr = fenceErr
				}
				supervisor := &Supervisor{makeBackend: func(ProcessConfig) processBackend { return backend }}
				launchCtx, cancelLaunch := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() {
					_, err := host.Launch(launchCtx, "test", 1, supervisor, ProcessConfig{Command: []string{"late-process"}, FenceTimeout: time.Minute})
					done <- err
				}()
				<-backend.entered
				cancelLaunch()
				synctest.Wait()
				select {
				case err := <-done:
					t.Fatalf("launch returned before late start joined: %v", err)
				default:
				}
				close(backend.releaseStart)
				<-backend.enteredStop
				synctest.Wait()
				select {
				case err := <-done:
					t.Fatalf("launch returned before process fence: %v", err)
				default:
				}
				close(backend.releaseStop)
				err = <-done
				if !errors.Is(err, context.Canceled) || errors.Is(err, ErrFencedLaunch) == failedFence {
					t.Fatalf("canceled launch = %v, failed fence=%t", err, failedFence)
				}
				if failedFence {
					if !strings.Contains(err.Error(), fenceErr.Error()) {
						t.Fatalf("lost fence error: %v", err)
					}
					select {
					case <-backend.handle.waitDone:
						t.Fatal("negative control no longer represents surviving process")
					default:
					}
				} else {
					select {
					case <-backend.handle.waitDone:
					default:
						t.Fatal("fence proof returned with surviving process")
					}
				}
			})
		})
	}
}

type heldStopWatch struct {
	state.State
	started chan struct{}
}

func (s heldStopWatch) WatchFor(ctx context.Context, _ resource.Pointer, _ ...state.WatchForConditionFunc) (resource.Resource, error) {
	close(s.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestWaitStoppedWhenHostShutsDownBeforeWatchDelivers(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       Status
		cancelCaller bool
		wantCanceled bool
	}{
		{name: "fenced", status: Status{Phase: Exited}},
		{name: "not fenced", status: Status{Phase: Stopping}, wantCanceled: true},
		{name: "fence failed", status: Status{Phase: Stopping, StopError: "cleanup failed"}},
		{name: "caller canceled", status: Status{Phase: Exited}, cancelCaller: true, wantCanceled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostCtx, cancelHost := context.WithCancel(t.Context())
			defer cancelHost()
			ctx, cancelCaller := context.WithCancel(t.Context())
			defer cancelCaller()

			store := heldStopWatch{State: state.WrapCore(inmem.NewState()), started: make(chan struct{})}
			host := NewHost(hostCtx, store, processTestNamespace, RuntimeDomain, &sync.WaitGroup{}, nil)
			process := ManagedProcess{host: host, id: "shutdown-fence"}
			done := make(chan error, 1)
			go func() { done <- process.WaitStopped(ctx) }()
			<-store.started

			// Let shutdown observe the final state while the process waiter is
			// still blocked in the watch.
			if err := publishResource(ctx, store, processTestNamespace, process.ID(), tc.status); err != nil {
				t.Fatal(err)
			}
			if tc.cancelCaller {
				cancelCaller()
			}
			cancelHost()
			err := <-done
			switch {
			case tc.wantCanceled:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("WaitStopped() = %v, want context.Canceled", err)
				}
			case tc.status.StopError != "":
				if err == nil || errors.Is(err, context.Canceled) {
					t.Errorf("WaitStopped() = %v, want the recorded fence failure", err)
				}
			default:
				if err != nil {
					t.Errorf("WaitStopped() = %v, want nil", err)
				}
			}
		})
	}
}
