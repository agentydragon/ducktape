// Package codesupervisor schedules cells and owns their leases. The worker
// runs the JavaScript; this package owns database access and process retirement.
package codesupervisor

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/protobuf/proto"
)

const (
	pendingChannel = "code_mode_cells"
	inputChannel   = "code_mode_cell_input"
)

// Listen connects to the PostgreSQL notifications a supervisor consumes.
func Listen(ctx context.Context, databaseURL string) (*wakeups.Hub, error) {
	return wakeups.Listen(ctx, databaseURL, pendingChannel, inputChannel)
}

// Launcher starts one process. On ctx cancellation, Launch kills a partial
// launch and waits up to the worker reap timeout before returning an error.
type Launcher interface {
	Launch(ctx context.Context, host *Host) (Worker, error)
}

// Worker controls one launched process. Stop requests graceful termination.
// Kill terminates the process and is safe to repeat, including after exit.
// Neither method waits for the process to exit. Done
// delivers one result after exit and after pending requests have settled.
type Worker interface {
	Done() <-chan *codemodepb.Finished
	Stop()
	Kill()
}

type repository interface {
	cells
	Claim(context.Context, uuid.UUID, int64, int32, time.Duration) (*codestore.Cell, error)
	Renew(context.Context, *codestore.Cell, time.Duration) error
	CancelRequested(context.Context, *codestore.Cell) (bool, error)
	Finish(context.Context, *codestore.Cell, *codemodepb.Finished, uint64) error
}

type wakeupSource interface {
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
	SubscribeKey(channel string, keys ...string) (<-chan struct{}, func(), error)
	SubscribeKeyWithRescan(channel string, keys ...string) (<-chan struct{}, <-chan struct{}, func(), error)
}

type Supervisor struct {
	store   repository
	wakeup  wakeupSource
	launch  Launcher
	limits  *codemodepb.SupervisorLimits
	metrics *instruments
}

func New(store *codestore.Store, hub *wakeups.Hub, launch Launcher, limits *codemodepb.SupervisorLimits) (*Supervisor, error) {
	if store == nil || hub == nil || launch == nil {
		return nil, errors.New("Code Mode supervisor requires a store, PostgreSQL listener, and launcher")
	}
	if limits == nil {
		return nil, errors.New("Code Mode supervisor requires limits")
	}
	if err := protovalidate.Validate(limits); err != nil {
		return nil, err
	}
	// The config loader fills this during rollout. The worker requires a positive limit.
	if limits.GetMaxTimers() <= 0 {
		return nil, errors.New("Code Mode supervisor requires a positive max_timers")
	}
	metrics, err := newInstruments(otel.Meter("agentplane/code-mode/supervisor"))
	if err != nil {
		return nil, err
	}
	return &Supervisor{store: store, wakeup: hub, launch: launch, limits: proto.CloneOf(limits), metrics: metrics}, nil
}

// Run claims cells until ctx is cancelled. The hub must already be listening
// on both Code Mode channels. Active workers retain their DB access during the
// configured drain; after it, they get the cancellation budget to stop.
func (s *Supervisor) Run(ctx context.Context) error {
	wake, stop, err := s.wakeup.Subscribe(pendingChannel)
	if err != nil {
		return err
	}
	defer stop()
	life, cancelLife := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelLife()
	force := make(chan struct{})
	rescan := time.NewTicker(s.limits.GetRescanInterval().AsDuration())
	defer rescan.Stop()
	incarnation := uuid.New()
	done := make(chan struct{}, s.limits.GetMaxLiveCells())
	active := 0
	trigger := "startup"
	if m := s.metrics; m != nil {
		m.active.Record(life, 0)
		m.capacity.Record(life, int64(s.limits.GetMaxLiveCells()))
		m.draining.Record(life, 0)
	}
	for ctx.Err() == nil {
		for active < int(s.limits.GetMaxLiveCells()) && ctx.Err() == nil {
			op, end := s.dbContext(ctx)
			cell, err := s.store.Claim(op, incarnation, int64(s.limits.GetMaxLiveCellsPerSession()),
				s.limits.GetClaimScanSessions(), s.limits.GetCellLeaseDuration().AsDuration())
			end()
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("Code Mode supervisor could not claim a cell")
				}
				break
			}
			if cell == nil {
				break
			}
			active++
			if m := s.metrics; m != nil {
				m.active.Record(life, int64(active))
				m.claims.Add(life, 1, metric.WithAttributes(attribute.String("trigger", trigger)))
			}
			go func() {
				s.runCell(life, force, cell)
				done <- struct{}{}
			}()
		}
		select {
		case <-ctx.Done():
		case <-wake:
			trigger = "notification"
		case <-rescan.C:
			trigger = "rescan"
		case <-done:
			trigger = "slot_freed"
			active--
			if m := s.metrics; m != nil {
				m.active.Record(life, int64(active))
			}
		}
	}
	drainStarted := time.Now()
	if m := s.metrics; m != nil {
		m.draining.Record(life, 1)
		defer func() { m.drain.Record(life, elapsedSince(drainStarted)) }()
	}
	grace := time.NewTimer(s.limits.GetDrainGrace().AsDuration())
	defer grace.Stop()
	deadline := grace.C
	for active > 0 {
		select {
		case <-deadline:
			close(force)
			deadline = nil
		case <-done:
			active--
			if m := s.metrics; m != nil {
				m.active.Record(life, int64(active))
			}
		}
	}
	return nil
}

func (s *Supervisor) runCell(ctx context.Context, force <-chan struct{}, cell *codestore.Cell) {
	start := time.Now()
	outcome := s.executeCell(ctx, force, cell)
	if m := s.metrics; m != nil {
		m.finished.Add(ctx, 1, outcome.labels())
		m.duration.Record(ctx, elapsedSince(start), outcome.labels())
	}
}

func (s *Supervisor) executeCell(ctx context.Context, force <-chan struct{}, cell *codestore.Cell) cellOutcome {
	if s.rejectStart(cell) {
		return s.finish(ctx, cell, failed("invalid cell start or limits exceed supervisor ceilings"), "invalid_start")
	}
	input, stop, err := s.wakeup.SubscribeKey(inputChannel, cell.InputKey)
	if err != nil {
		return s.finish(ctx, cell, failed("could not subscribe to cell input"), "input_subscription_failed")
	}
	defer stop()
	if cancelled, err := s.cancelRequested(ctx, cell); err != nil {
		return cellOutcome{name: failureKind(err)} // No worker started; the Session owner settles an expired claim.
	} else if cancelled {
		return s.finish(ctx, cell, cancelledCell(), "cancelled")
	}
	select {
	case <-force:
		return s.finish(ctx, cell, interrupted(codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE), "drain_deadline")
	default:
	}

	host, closeHost := newHost(ctx, s.store, s.wakeup, cell, s.limits)
	host.metrics = s.metrics
	defer closeHost()
	startCtx, cancelStart := context.WithTimeout(ctx, s.limits.GetWorkerStartTimeout().AsDuration())
	startWatchDone := make(chan struct{})
	go func() {
		defer close(startWatchDone)
		select {
		case <-force:
			cancelStart()
		case <-startCtx.Done():
		}
	}()
	launchStarted := time.Now()
	worker, err := s.launch.Launch(startCtx, host)
	if m := s.metrics; m != nil {
		outcome := "ready"
		if err != nil {
			outcome = launchOutcome(err)
		}
		m.launch.Record(ctx, elapsedSince(launchStarted), outcomeLabels(outcome))
	}
	cancelStart()
	<-startWatchDone
	if err != nil {
		select {
		case <-force:
			return s.finish(ctx, cell, interrupted(codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE), "drain_deadline")
		default:
			return s.finish(ctx, cell, failed("worker launch failed"), "launch_failed")
		}
	}
	exited := false
	defer func() {
		if !exited {
			closeHost()
			killAndReap(worker, s.limits.GetWorkerReapTimeout().AsDuration())
		}
	}()
	renew := time.NewTicker(s.limits.GetCellRenewInterval().AsDuration())
	defer renew.Stop()
	rescan := time.NewTicker(s.limits.GetRescanInterval().AsDuration())
	defer rescan.Stop()
	runtime := time.NewTimer(cell.Start.GetLimits().GetRunTime().AsDuration())
	defer runtime.Stop()

	var stopping *codemodepb.Finished
	var stopOutcome string
	var stopDeadline <-chan time.Time
	var timer *time.Timer
	beginStop := func(result *codemodepb.Finished, outcome string) {
		if stopping == nil {
			stopping = result
			stopOutcome = outcome
			closeHost()
			worker.Stop()
			timer = time.NewTimer(s.limits.GetCancelBudget().AsDuration())
			stopDeadline = timer.C
		}
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		checkInput := false
		select {
		case result := <-worker.Done():
			exited = true
			if stopping != nil {
				result = stopping
			}
			if result.GetStatus() == codemodepb.Finished_STATUS_UNSPECIFIED {
				result = interrupted(codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST)
			}
			if stopOutcome == "" {
				stopOutcome = outcomeOf(result)
			}
			return s.finish(ctx, cell, result, stopOutcome)
		case <-force:
			force = nil
			beginStop(interrupted(codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE), "drain_deadline")
		case <-runtime.C:
			result := failed("cell exceeded its run time limit")
			result.LimitReason = codemodepb.LimitReason_LIMIT_REASON_RUNTIME
			beginStop(result, "failed")
		case <-stopDeadline:
			killAndReap(worker, s.limits.GetWorkerReapTimeout().AsDuration())
			exited = true // Retirement has been attempted; do not wait twice.
			return s.finish(ctx, cell, interrupted(codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST), "worker_lost")
		case <-renew.C:
			op, cancel := s.dbContext(ctx)
			err := s.store.Renew(op, cell, s.limits.GetCellLeaseDuration().AsDuration())
			cancel()
			if err != nil {
				// Without a renewed lease we cannot keep running effects.
				return cellOutcome{name: failureKind(err)}
			}
		case <-input:
			checkInput = true
		case <-rescan.C:
			checkInput = true
		}
		if checkInput && stopping == nil {
			cancelled, err := s.cancelRequested(ctx, cell)
			if errors.Is(err, lease.ErrLost) {
				return cellOutcome{name: failureKind(err)}
			}
			if cancelled {
				beginStop(cancelledCell(), "cancelled")
			}
		}
	}
}

func (s *Supervisor) rejectStart(cell *codestore.Cell) bool {
	limits := cell.Start.GetLimits()
	return cell.InvalidStart || protovalidate.Validate(cell.Start) != nil ||
		limits.GetHeapBytes() > s.limits.GetCellMaxHeapBytes() ||
		limits.GetExternalBytes() > s.limits.GetCellMaxExternalBytes() ||
		limits.GetUnreadOutputBytes() > s.limits.GetCellMaxUnreadOutputBytes() ||
		limits.GetRunTime().AsDuration() > s.limits.GetCellMaxRunTime().AsDuration() ||
		!workerStartFits(cell, s.limits.GetMaxWorkerMessageBytes())
}

func (s *Supervisor) dbContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.limits.GetDbOperationTimeout().AsDuration())
}

func (s *Supervisor) cancelRequested(ctx context.Context, cell *codestore.Cell) (bool, error) {
	op, cancel := s.dbContext(ctx)
	defer cancel()
	return s.store.CancelRequested(op, cell)
}

func (s *Supervisor) finish(ctx context.Context, cell *codestore.Cell, result *codemodepb.Finished, outcome string) cellOutcome {
	event := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: result}}
	if uint64(proto.Size(event)) > s.limits.GetMaxEventBytes() {
		result = proto.CloneOf(result)
		result.Error = "cell error exceeded configured event size"
	}
	op, cancel := s.dbContext(ctx)
	defer cancel()
	if err := s.store.Finish(op, cell, result, s.limits.GetMaxEventBytes()); err != nil {
		if errors.Is(err, lease.ErrLost) {
			return cellOutcome{name: "lease_lost"}
		}
		slog.Warn("Code Mode supervisor could not finish a cell")
		return cellOutcome{name: "finish_failed"}
	}
	return cellOutcome{name: outcome, limit: result.GetLimitReason()}
}

func failed(message string) *codemodepb.Finished {
	return &codemodepb.Finished{Status: codemodepb.Finished_STATUS_FAILED, Error: message}
}

func cancelledCell() *codemodepb.Finished {
	return &codemodepb.Finished{Status: codemodepb.Finished_STATUS_CANCELLED}
}

func interrupted(reason codemodepb.Finished_InterruptionReason) *codemodepb.Finished {
	return &codemodepb.Finished{Status: codemodepb.Finished_STATUS_INTERRUPTED, InterruptionReason: reason}
}
