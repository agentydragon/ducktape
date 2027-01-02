package codesupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
)

type cells interface {
	StoreValue(context.Context, *codestore.Cell, string, json.RawMessage) error
	LoadValue(context.Context, *codestore.Cell, string) (json.RawMessage, error)
	Append(context.Context, *codestore.Cell, []*codemodepb.CellEvent, uint64) ([]int64, error)
	ReadCallResult(context.Context, *codestore.Cell, int64) (*codemodepb.CallResult, error)
}

// Host is the private database interface bound to one worker and cell lease.
// A worker adapter cannot name another Session or cell in a request.
type Host struct {
	ctx     context.Context
	cancel  context.CancelFunc
	store   cells
	wakeup  wakeupSource
	cell    *codestore.Cell
	limits  *codemodepb.SupervisorLimits
	metrics *instruments
}

func newHost(ctx context.Context, store cells, wakeup wakeupSource, cell *codestore.Cell, limits *codemodepb.SupervisorLimits) (*Host, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	return &Host{ctx: ctx, cancel: cancel, store: store, wakeup: wakeup, cell: cell, limits: limits}, cancel
}

func (h *Host) Start() *codemodepb.CellStart { return h.cell.Start }
func (h *Host) Catalog() json.RawMessage     { return h.cell.Tools }
func (h *Host) Done() <-chan struct{}        { return h.ctx.Done() }
func (h *Host) FlushInterval() time.Duration {
	return h.limits.GetOutputFlushInterval().AsDuration()
}

func (h *Host) Store(key string, value json.RawMessage) error {
	ctx, cancel := h.dbContext()
	defer cancel()
	started := time.Now()
	err := h.store.StoreValue(ctx, h.cell, key, value)
	if errors.Is(err, codestore.ErrStoreLimit) {
		codemetrics.ObserveCallbackLimit(ctx, codemetrics.Store, codemodepb.LimitReason_LIMIT_REASON_SAVED_VALUE, started)
		return err
	}
	bytes := 0
	if err == nil {
		bytes = len(value)
	}
	codemetrics.ObserveCallback(ctx, codemetrics.Store, valueOutcome(err), started, bytes)
	return err
}

func (h *Host) Load(ctx context.Context, key string) (json.RawMessage, error) {
	started := time.Now()
	value, err := readWithWakeups(ctx, h, "load", func(op context.Context, _ codemetrics.CallTrigger) (json.RawMessage, bool, error) {
		value, err := h.store.LoadValue(op, h.cell, key)
		return value, true, err
	})
	outcome := valueOutcome(err)
	if err == nil && value == nil {
		outcome = codemetrics.CallbackNoSavedValue
	}
	codemetrics.ObserveCallback(ctx, codemetrics.Load, outcome, started, len(value))
	return value, err
}

func valueOutcome(err error) codemetrics.CallbackOutcome {
	switch {
	case err == nil:
		return codemetrics.CallbackOK
	case errors.Is(err, lease.ErrLost):
		return codemetrics.CallbackLeaseLost
	case errors.Is(err, context.DeadlineExceeded):
		return codemetrics.CallbackDeadline
	case errors.Is(err, context.Canceled):
		return codemetrics.CallbackCancelled
	default:
		var state interface{ SQLState() string }
		if errors.As(err, &state) {
			return codemetrics.CallbackDatabase
		}
		return codemetrics.CallbackFailed
	}
}

func (h *Host) Append(events []*codemodepb.CellEvent) ([]int64, error) {
	ctx, cancel := h.dbContext()
	defer cancel()
	return h.store.Append(ctx, h.cell, events, h.limits.GetMaxEventBytes())
}

// WaitCall subscribes before reading. Both a reconnect and the periodic scan
// cover notifications missed before the subscription or while disconnected.
func (h *Host) WaitCall(ctx context.Context, seq int64) (*codemodepb.CallResult, error) {
	return readWithWakeups(ctx, h, "wait_call_result", func(op context.Context, trigger codemetrics.CallTrigger) (*codemodepb.CallResult, bool, error) {
		result, err := h.store.ReadCallResult(op, h.cell, seq)
		if err == nil && result != nil {
			codemetrics.CallResultFound(ctx, trigger)
		}
		return result, result != nil, err
	})
}

// Retry only an idempotent read whose database operation timed out. The host
// stops this wait when the cell is canceled, times out, or loses its lease.
func readWithWakeups[T any](ctx context.Context, h *Host, operation string, read func(context.Context, codemetrics.CallTrigger) (T, bool, error)) (T, error) {
	var zero T
	ctx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stop := context.AfterFunc(h.ctx, cancelCall)
	defer stop()
	wake, gap, end, err := h.wakeup.SubscribeKeyWithRescan(inputChannel, h.cell.InputKey)
	if err != nil {
		return zero, err
	}
	defer end()
	timer := time.NewTicker(h.limits.GetRescanInterval().AsDuration())
	defer timer.Stop()
	var trigger codemetrics.CallTrigger
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		op, cancel := context.WithTimeout(ctx, h.limits.GetDbOperationTimeout().AsDuration())
		result, ready, err := read(op, trigger)
		timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(op.Err(), context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if err != nil {
			if !timedOut || errors.Is(err, lease.ErrLost) {
				return zero, err
			}
			failure := newCallbackFailure(operation, h.limits.GetDbOperationTimeout().AsDuration(), err)
			slog.WarnContext(ctx, "Code Mode read timed out; waiting for the next wakeup",
				"cell_id", h.cell.ID, "operation", operation, "db_operation", failure.dbOperation,
				"db_operation_budget", failure.budget.String(), "sqlstate", failure.sqlstate, "pg_backend_pid", failure.backendPID)
		} else if ready {
			return result, nil
		}
		select {
		case <-wake:
			trigger = codemetrics.CallNotify
		case <-gap:
			trigger = codemetrics.CallRescan
		case <-timer.C:
			trigger = codemetrics.CallRescan
		case <-ctx.Done():
			return zero, ctx.Err()
		}
	}
}

func (h *Host) dbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(h.ctx, h.limits.GetDbOperationTimeout().AsDuration())
}
