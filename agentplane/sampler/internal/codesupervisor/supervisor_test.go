package codesupervisor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

func fixtureLimits() *codemodepb.SupervisorLimits {
	return &codemodepb.SupervisorLimits{
		MaxLiveCells: 1, MaxLiveCellsPerSession: 1, ClaimScanSessions: 2,
		CellMaxHeapBytes: 1024, CellMaxExternalBytes: 1024, CellMaxUnreadOutputBytes: 256, MaxEventBytes: 512,
		CellMaxRunTime: durationpb.New(time.Minute), CellLeaseDuration: durationpb.New(time.Minute),
		CellRenewInterval: durationpb.New(10 * time.Second), RescanInterval: durationpb.New(10 * time.Second),
		DbOperationTimeout: durationpb.New(time.Second), OutputFlushInterval: durationpb.New(time.Second),
		CancelBudget: durationpb.New(time.Second), DrainGrace: durationpb.New(time.Minute),
		WorkerStartTimeout: durationpb.New(time.Second), WorkerReapTimeout: durationpb.New(time.Second),
		MaxOutputBatchBytes: 1024, MaxWorkerMessageBytes: 1024, MaxWorkerPendingRequests: 4, MaxWorkerLogBytes: 4096,
	}
}

func fixtureCell() *codestore.Cell {
	return &codestore.Cell{SessionID: "fixture-session", ID: "fixture-cell", InputKey: "fixture-key", Start: &codemodepb.CellStart{
		Limits: &codemodepb.CellLimits{
			HeapBytes: 1024, ExternalBytes: 1024, UnreadOutputBytes: 128, RunTime: durationpb.New(time.Minute),
			StoreValueBytes: 16, StoreSessionKeys: 4, StoreSessionBytes: 64, CallResultBytes: 512,
		},
	}}
}

type fakeWakeups struct {
	input chan struct{}
}

func (f fakeWakeups) Subscribe(...string) (<-chan struct{}, func(), error) {
	return nil, func() {}, nil
}

func (f fakeWakeups) SubscribeKey(string, ...string) (<-chan struct{}, func(), error) {
	return f.input, func() {}, nil
}

type fakeStore struct {
	cells
	finished chan *codemodepb.Finished
	claimed  atomic.Int32
}

func (f *fakeStore) Claim(context.Context, uuid.UUID, int64, int32, time.Duration) (*codestore.Cell, error) {
	if f.claimed.Add(1) == 1 {
		return fixtureCell(), nil
	}
	return nil, nil
}

func (f *fakeStore) CancelRequested(context.Context, *codestore.Cell) (bool, error) {
	return false, nil
}

func (f *fakeStore) Renew(context.Context, *codestore.Cell, time.Duration) error {
	return lease.ErrLost
}

func (f *fakeStore) Finish(_ context.Context, _ *codestore.Cell, result *codemodepb.Finished, _ uint64) error {
	f.finished <- result
	return nil
}

type fakeWorker struct {
	launched chan *Host
	stopping chan struct{}
	done     chan *codemodepb.Finished
	killed   chan struct{}
}

func (f *fakeWorker) Launch(ctx context.Context, host *Host) (Worker, error) {
	select {
	case f.launched <- host:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (f *fakeWorker) Done() <-chan *codemodepb.Finished { return f.done }
func (f *fakeWorker) Stop()                             { close(f.stopping) }
func (f *fakeWorker) Kill() {
	select {
	case f.killed <- struct{}{}:
	default:
	}
}

func makeTestSupervisor() (*Supervisor, *fakeStore, *fakeWorker) {
	store := &fakeStore{finished: make(chan *codemodepb.Finished, 1)}
	worker := &fakeWorker{launched: make(chan *Host, 1), stopping: make(chan struct{}), done: make(chan *codemodepb.Finished, 1), killed: make(chan struct{}, 1)}
	return &Supervisor{store: store, launch: worker, wakeup: fakeWakeups{}, limits: fixtureLimits()}, store, worker
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case got := <-ch:
		return got
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func TestRunDrainsWithoutCancellingAWorkerThatFinishes(t *testing.T) {
	supervisor, store, worker := makeTestSupervisor()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx) }()
	_ = receive(t, worker.launched)
	cancel()
	worker.done <- &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, store.finished); got.GetStatus() != codemodepb.Finished_STATUS_SUCCEEDED {
		t.Fatalf("finished = %v", got)
	}
	if got := store.claimed.Load(); got != 1 {
		t.Fatalf("draining supervisor tried to claim again; calls = %d", got)
	}
	select {
	case <-worker.stopping:
		t.Fatal("drain cancelled a worker that finished within its grace")
	default:
	}
}

func TestDrainDeadlineSettlesWorkerRequests(t *testing.T) {
	supervisor, store, worker := makeTestSupervisor()
	force := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		supervisor.runCell(t.Context(), force, fixtureCell())
		close(exited)
	}()
	host := receive(t, worker.launched)
	close(force)
	_ = receive(t, worker.stopping)
	select {
	case <-host.Done():
	default:
		t.Fatal("worker APIs still accepted work after stop")
	}
	worker.done <- &codemodepb.Finished{Status: codemodepb.Finished_STATUS_CANCELLED}
	if got := receive(t, store.finished); got.GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE {
		t.Fatalf("finished = %v; want drain deadline", got)
	}
	_ = receive(t, exited)
}

func TestWorkerThatDoesNotStopIsKilled(t *testing.T) {
	supervisor, store, worker := makeTestSupervisor()
	supervisor.limits.CancelBudget = durationpb.New(time.Millisecond)
	force := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		supervisor.runCell(t.Context(), force, fixtureCell())
		close(exited)
	}()
	_ = receive(t, worker.launched)
	close(force)
	_ = receive(t, worker.killed)
	select {
	case got := <-store.finished:
		t.Fatalf("finished before the killed worker exited: %v", got)
	default:
	}
	worker.done <- nil
	if got := receive(t, store.finished); got.GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST {
		t.Fatalf("finished = %v; want worker lost", got)
	}
	_ = receive(t, exited)
}

func TestMissingAndUnsafeLimitsAreRefused(t *testing.T) {
	good := fixtureLimits()
	if err := protovalidate.Validate(good); err != nil {
		t.Fatal(err)
	}
	good.WorkerStartTimeout = nil
	if err := protovalidate.Validate(good); err == nil {
		t.Fatal("accepted missing worker launch limit")
	}
	missingReap := fixtureLimits()
	missingReap.WorkerReapTimeout = nil
	if err := protovalidate.Validate(missingReap); err == nil {
		t.Fatal("accepted missing worker reap timeout")
	}
	unsafe := fixtureLimits()
	unsafe.WorkerStartTimeout = unsafe.CellLeaseDuration
	var validation *protovalidate.ValidationError
	if err := protovalidate.Validate(unsafe); !errors.As(err, &validation) {
		t.Fatalf("worker startup can outlive its lease: %v", err)
	}
}
