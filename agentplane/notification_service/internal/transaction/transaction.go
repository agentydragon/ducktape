// Package transaction owns Notification Service SQL transaction lifecycles.
package transaction

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Runner owns transaction begin, commit and rollback for Notification Service writes.
type Runner struct {
	db *sql.DB
}

func New(db *sql.DB) *Runner { return &Runner{db: db} }

// Tx grants SQL access to the current transaction without exposing its lifecycle or database.
type Tx struct {
	tx    *sql.Tx
	state *runState
}

type runState struct {
	operation       Operation
	lockAcquiredAt  time.Time
	prRowsChanged   int64
	wakeSelected    int64
	wakeRescheduled int64
}

func (tx Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.tx.ExecContext(ctx, query, args...)
}

func (tx Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.tx.QueryContext(ctx, query, args...)
}

func (tx Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return tx.tx.QueryRowContext(ctx, query, args...)
}

func (r *Runner) Run(ctx context.Context, f func(Tx) error) error {
	return r.RunNamed(ctx, OperationOther, f)
}

// RunNamed runs a Notification Service transaction with a closed, static operation name visible in
// pg_stat_activity. Its setup timing ends before participant work starts, and lock-hold timing starts
// only when a participant reports successful GitHub-lock acquisition.
func (r *Runner) RunNamed(ctx context.Context, operation Operation, f func(Tx) error) error {
	if operation >= operationCount {
		operation = OperationOther
	}
	state := &runState{operation: operation}
	started := time.Now()
	var setup time.Duration
	var callbackFailed bool
	err := postgres.NamedTransaction(ctx, r.db, sql.TxOptions{}, operation.String(), func(raw *sql.Tx) error {
		setup = time.Since(started)
		callbackErr := f(Tx{tx: raw, state: state})
		callbackFailed = callbackErr != nil
		return callbackErr
	})
	ended := time.Now()
	metrics := defaultMetrics()
	if setup > 0 {
		metrics.setup.Record(context.WithoutCancel(ctx), setup.Seconds(), operationOption(operation))
	}
	outcome := OutcomeCommitted
	if err != nil {
		outcome = OutcomeFailed
		if callbackFailed {
			outcome = OutcomeRolledBack
		}
	}
	metrics.transactions.Add(context.WithoutCancel(ctx), 1,
		metric.WithAttributes(attribute.String("operation", operation.String()), attribute.String("outcome", outcome.String())))
	if !state.lockAcquiredAt.IsZero() {
		metrics.lockHold.Record(context.WithoutCancel(ctx), ended.Sub(state.lockAcquiredAt).Seconds(),
			metric.WithAttributes(attribute.String("operation", operation.String()), attribute.String("outcome", outcome.String())))
	}
	if err == nil {
		if state.prRowsChanged > 0 {
			metrics.prRowsChanged.Add(context.WithoutCancel(ctx), state.prRowsChanged, operationOption(operation))
		}
		if state.wakeSelected > 0 {
			metrics.subscriptionsSelected.Add(context.WithoutCancel(ctx), state.wakeSelected, operationOption(operation))
		}
		if state.wakeRescheduled > 0 {
			metrics.subscriptionsRescheduled.Add(context.WithoutCancel(ctx), state.wakeRescheduled, operationOption(operation))
		}
	}
	return err
}

// Operation returns the static operation associated with this transaction.
func (tx Tx) Operation() Operation {
	if tx.state == nil {
		return OperationOther
	}
	return tx.state.operation
}

// MarkGitHubLockAcquired records the client-observed instant at which the shared GitHub lock
// acquisition returned successfully. Runner reports its hold through commit or rollback.
func (tx Tx) MarkGitHubLockAcquired() {
	if tx.state != nil && tx.state.lockAcquiredAt.IsZero() {
		tx.state.lockAcquiredAt = time.Now()
	}
}

// AddPRRowsChanged stages invalidated PR subject rows for reporting only after commit.
func (tx Tx) AddPRRowsChanged(rows int64) {
	if tx.state != nil && rows > 0 {
		tx.state.prRowsChanged += rows
	}
}

// AddWakeCounts stages selected and rescheduled subscription counts for reporting only after commit.
func (tx Tx) AddWakeCounts(selected, rescheduled int64) {
	if tx.state != nil {
		tx.state.wakeSelected += selected
		tx.state.wakeRescheduled += rescheduled
	}
}

// Phase records a client-observed transaction phase with a static phase name.
func (tx Tx) Phase(ctx context.Context, phase Phase, elapsed time.Duration) {
	RecordPhase(ctx, tx.Operation(), phase, elapsed)
}
