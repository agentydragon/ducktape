package codesupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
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
		MaxOutputBatchBytes: 1024, MaxWorkerMessageBytes: 1024, MaxWorkerPendingRequests: 4, MaxTimers: new(int32(8)), MaxWorkerLogBytes: 4096,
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
	input       chan struct{}
	gap         chan struct{}
	onSubscribe func()
}

func (f fakeWakeups) Subscribe(...string) (<-chan struct{}, func(), error) {
	return nil, func() {}, nil
}

func (f fakeWakeups) SubscribeKey(string, ...string) (<-chan struct{}, func(), error) {
	return f.input, func() {}, nil
}

func (f fakeWakeups) SubscribeKeyWithRescan(string, ...string) (<-chan struct{}, <-chan struct{}, func(), error) {
	if f.onSubscribe != nil {
		f.onSubscribe()
	}
	return f.input, f.gap, func() {}, nil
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

type waitCallStore struct {
	cells
	results chan *codemodepb.CallResult
	reads   chan struct{}
}

type readTimeoutStore struct {
	cells
	result *codemodepb.CallResult
	reads  chan struct{}
	first  bool
}

func (s *readTimeoutStore) attempt() error {
	s.reads <- struct{}{}
	if !s.first {
		s.first = true
		return context.DeadlineExceeded
	}
	return nil
}

func (s *readTimeoutStore) LoadValue(context.Context, *codestore.Cell, string) (json.RawMessage, error) {
	return json.RawMessage(`"saved"`), s.attempt()
}

func (s *readTimeoutStore) ReadCallResult(context.Context, *codestore.Cell, int64) (*codemodepb.CallResult, error) {
	return s.result, s.attempt()
}

func TestLoadDoesNotSubscribeWhenFirstReadSucceeds(t *testing.T) {
	store := &readTimeoutStore{reads: make(chan struct{}, 1), first: true}
	wakes := fakeWakeups{onSubscribe: func() { t.Fatal("successful load subscribed to wakeups") }}
	host, stop := newHost(t.Context(), store, wakes, fixtureCell(), fixtureLimits())
	defer stop()
	if value, err := host.Load(t.Context(), "fixture-key"); err != nil || string(value) != `"saved"` {
		t.Fatalf("load = %s, %v; want fixture value", value, err)
	}
}

func TestTimedOutReadsRetryOnWakeAndStopWithHost(t *testing.T) {
	for _, mode := range []string{"load", "call result", "stop"} {
		t.Run(mode, func(t *testing.T) {
			store := &readTimeoutStore{
				result: &codemodepb.CallResult{Result: &codemodepb.CallResult_Error{Error: "fixture result"}},
				reads:  make(chan struct{}, 2),
			}
			wakes := fakeWakeups{input: make(chan struct{}, 1), gap: make(chan struct{}, 1)}
			limits := fixtureLimits()
			limits.RescanInterval = durationpb.New(time.Hour)
			host, stop := newHost(t.Context(), store, wakes, fixtureCell(), limits)
			defer stop()
			done := make(chan error, 1)
			go func() {
				if mode == "call result" {
					got, err := host.WaitCall(t.Context(), 1)
					if err == nil && got != store.result {
						err = errors.New("wrong call result")
					}
					done <- err
				} else {
					got, err := host.Load(t.Context(), "fixture-key")
					if err == nil && string(got) != `"saved"` {
						err = errors.New("wrong saved value")
					}
					done <- err
				}
			}()
			receive(t, store.reads)
			switch mode {
			case "stop":
				stop()
				if err := receive(t, done); !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled read = %v", err)
				}
				return
			case "load":
				wakes.gap <- struct{}{}
			default:
				wakes.input <- struct{}{}
			}
			if err := receive(t, done); err != nil {
				t.Fatal(err)
			}
			receive(t, store.reads)
		})
	}
}

func (s waitCallStore) ReadCallResult(ctx context.Context, _ *codestore.Cell, _ int64) (*codemodepb.CallResult, error) {
	select {
	case s.reads <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case result := <-s.results:
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestWaitCallCountsOnlyTheTriggerThatFoundTheResult(t *testing.T) {
	reader := metrics.Global(t)
	store := waitCallStore{results: make(chan *codemodepb.CallResult, 3), reads: make(chan struct{}, 3)}
	store.results <- nil
	store.results <- nil
	reply := &codemodepb.CallResult{Result: &codemodepb.CallResult_Error{Error: "fixture error"}}
	store.results <- reply
	wakes := fakeWakeups{input: make(chan struct{}, 1), gap: make(chan struct{}, 1)}
	limits := fixtureLimits()
	limits.RescanInterval = durationpb.New(time.Hour)
	host, stop := newHost(t.Context(), store, wakes, fixtureCell(), limits)
	defer stop()
	type completion struct {
		reply *codemodepb.CallResult
		err   error
	}
	finished := make(chan completion, 1)
	go func() {
		reply, err := host.WaitCall(t.Context(), 1)
		finished <- completion{reply, err}
	}()
	receive(t, store.reads)
	wakes.input <- struct{}{}
	receive(t, store.reads)
	wakes.gap <- struct{}{}
	if got := receive(t, finished); got.err != nil || got.reply != reply {
		t.Fatalf("wait = %v, %v; want fixture reply", got.reply, got.err)
	}
	sum, ok := metrics.Collect(t, reader)["code_mode_call_discoveries_total"].Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 {
		t.Fatalf("call discoveries = %v, want one series", sum.DataPoints)
	}
	point := sum.DataPoints[0]
	stage, _ := point.Attributes.Value("stage")
	trigger, _ := point.Attributes.Value("trigger")
	if point.Value != 1 || stage.AsString() != "result" || trigger.AsString() != "rescan" {
		t.Fatalf("call discoveries = %v, want one result from a rescan", point)
	}

	timeoutStore := &readTimeoutStore{reads: make(chan struct{}, 2)}
	timeoutWake := fakeWakeups{gap: make(chan struct{}, 1)}
	timeoutWake.gap <- struct{}{}
	loadHost, stopLoad := newHost(t.Context(), timeoutStore, timeoutWake, fixtureCell(), limits)
	defer stopLoad()
	if _, err := loadHost.Load(t.Context(), "fixture-key"); err != nil {
		t.Fatal(err)
	}
	callbacks, ok := metrics.Collect(t, reader)["code_mode_callbacks_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("missing callback measurements")
	}
	got := map[string]int64{}
	for _, sample := range callbacks.DataPoints {
		operation, _ := sample.Attributes.Value("operation")
		if operation.AsString() == "load" {
			outcome, _ := sample.Attributes.Value("outcome")
			got[outcome.AsString()] = sample.Value
		}
	}
	if got["retry_deadline"] != 1 || got["ok"] != 1 {
		t.Fatalf("load callbacks = %v, want one retry deadline and one success", got)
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
