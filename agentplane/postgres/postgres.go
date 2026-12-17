// Package postgres provides database/sql helpers for Agentplane PostgreSQL services.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ValidateMaintenanceLockDuration rejects durations that would turn off PostgreSQL's
// millisecond timeout or keep an online maintenance lock busy for over a minute.
func ValidateMaintenanceLockDuration(d time.Duration) error {
	if d < time.Millisecond || d > time.Minute || d%time.Millisecond != 0 {
		return fmt.Errorf("maintenance lock duration %s must be whole milliseconds in [1ms, 1m]", d)
	}
	return nil
}

// DriverURL translates SQLAlchemy's asyncpg scheme for lib/pq.
func DriverURL(dsn string) string {
	if rest, ok := strings.CutPrefix(dsn, "postgresql+asyncpg://"); ok {
		return "postgresql://" + rest
	}
	return dsn
}

// Open opens the PostgreSQL URL, applies the required pool limits, and verifies the connection.
func Open(ctx context.Context, databaseURL string, maxOpen, maxIdle int) (*sql.DB, error) {
	db, err := sql.Open("postgres", DriverURL(databaseURL))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// Transaction runs f in one transaction and commits it only when f succeeds.
func Transaction(ctx context.Context, db *sql.DB, options sql.TxOptions, f func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, &options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type slowTransactionAttributesKey struct{}

// WithSlowTransactionAttributes attaches supplemental attributes to slow
// transaction logs and opts the caller into slow or failed transaction spans.
// The callback runs synchronously after commit or rollback, only when telemetry
// is recorded. Spans copy only int64 attributes, so use fixed, non-sensitive
// keys for durations and bounded counters.
func WithSlowTransactionAttributes(ctx context.Context, attributes func() []slog.Attr) context.Context {
	return context.WithValue(ctx, slowTransactionAttributesKey{}, attributes)
}

// NamedTransaction runs a transaction with a fixed operation name visible in
// pg_stat_activity. It logs transactions lasting at least one second, including
// commit or rollback time, so lock-wait logs can be joined by backend PID and time.
// Use a short, static name without user data. Tagging costs one round trip.
func NamedTransaction(ctx context.Context, db *sql.DB, options sql.TxOptions, operation string, f func(*sql.Tx) error) error {
	return NamedTransactionWithTiming(ctx, db, options, operation, f, nil)
}

// NamedTransactionTiming separates acquiring and starting a transaction from
// the PostgreSQL query that sets its application name.
type NamedTransactionTiming struct {
	Begin         time.Duration
	Name          time.Duration
	NameAttempted bool
}

// NamedTransactionWithTiming runs NamedTransaction and reports database/sql's
// BeginTx duration and the single application-name query duration after the
// transaction ends. BeginTx includes any wait for a pooled connection. Observe
// pool wait separately with DBStats; this callback does not execute SQL.
func NamedTransactionWithTiming(
	ctx context.Context,
	db *sql.DB,
	options sql.TxOptions,
	operation string,
	f func(*sql.Tx) error,
	observe func(NamedTransactionTiming),
) error {
	attributes, tracingEnabled := ctx.Value(slowTransactionAttributesKey{}).(func() []slog.Attr)
	tracingEnabled = tracingEnabled && attributes != nil
	var beginStarted time.Time
	if observe != nil || tracingEnabled {
		beginStarted = time.Now()
	}
	var started time.Time
	var pid int
	var timing NamedTransactionTiming
	err := Transaction(ctx, db, options, func(tx *sql.Tx) error {
		started = time.Now()
		if observe != nil {
			timing.Begin = started.Sub(beginStarted)
			timing.NameAttempted = true
		}
		err := tx.QueryRowContext(
			ctx,
			`SELECT pg_backend_pid() FROM set_config('application_name', $1, true)`, operation,
		).Scan(&pid)
		if observe != nil {
			timing.Name = time.Since(started)
		}
		if err != nil {
			return fmt.Errorf("name PostgreSQL transaction: %w", err)
		}
		return f(tx)
	})
	ended := time.Now()
	if observe != nil && !timing.NameAttempted {
		timing.Begin = ended.Sub(beginStarted)
	}
	if observe != nil {
		observe(timing)
	}
	slow := !started.IsZero() && ended.Sub(started) >= time.Second
	var extra []slog.Attr
	if (err != nil || slow) && attributes != nil {
		extra = attributes()
	}
	if tracingEnabled && (err != nil || slow) {
		spanStarted := started
		if spanStarted.IsZero() {
			spanStarted = beginStarted
		}
		recordTransactionSpan(ctx, operation, pid, spanStarted, ended, timing, err == nil, extra)
	}
	if pid != 0 && slow {
		attrs := []slog.Attr{
			slog.String("operation", operation),
			slog.Int("pg_backend_pid", pid),
			slog.Time("started_at", started.UTC()),
			slog.Time("ended_at", ended.UTC()),
			slog.Int64("duration_ms", ended.Sub(started).Milliseconds()),
			slog.Bool("succeeded", err == nil),
		}
		attrs = append(attrs, extra...)
		slog.LogAttrs(ctx, slog.LevelWarn, "slow PostgreSQL transaction", attrs...)
	}
	if err != nil && ctx.Err() != nil {
		// PostgreSQL reports a canceled query as SQLSTATE 57014, which alone does
		// not say whether the caller's deadline expired or which backend to find
		// in lock-wait logs. Preserve both the driver and context errors.
		if pid == 0 {
			return fmt.Errorf("PostgreSQL transaction %s before backend identification: %w; %w", operation, ctx.Err(), err)
		}
		return fmt.Errorf("PostgreSQL transaction %s (backend PID %d, started %s, elapsed %s): %w; %w",
			operation, pid, started.UTC().Format(time.RFC3339Nano), ended.Sub(started).Round(time.Millisecond), ctx.Err(), err)
	}
	return err
}

// recordTransactionSpan exports one retrospective span for a slow or failed
// transaction. It intentionally omits query text, arguments and error messages.
func recordTransactionSpan(
	ctx context.Context,
	operation string,
	pid int,
	started, ended time.Time,
	timing NamedTransactionTiming,
	succeeded bool,
	extra []slog.Attr,
) {
	_, span := otel.Tracer("github.com/agentydragon/ducktape/agentplane/postgres").Start(
		ctx,
		"postgres.transaction "+operation,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithTimestamp(started),
	)
	defer span.End(trace.WithTimestamp(ended))
	span.SetAttributes(
		attribute.String("db.system.name", "postgresql"),
		attribute.String("db.operation.name", operation),
		attribute.Bool("db.transaction.succeeded", succeeded),
	)
	if timing.NameAttempted {
		span.SetAttributes(
			attribute.Int64("db.transaction.begin_ms", timing.Begin.Milliseconds()),
			attribute.Int64("db.transaction.name_ms", timing.Name.Milliseconds()),
		)
	}
	if pid != 0 {
		span.SetAttributes(attribute.Int("db.postgresql.backend_pid", pid))
	}
	for _, attr := range extra {
		value := attr.Value.Resolve()
		if value.Kind() == slog.KindInt64 {
			span.SetAttributes(attribute.Int64("db.transaction.sampler."+attr.Key, value.Int64()))
		}
	}
	if !succeeded {
		span.SetStatus(codes.Error, "transaction failed")
	}
}

// SnapshotOptions keeps related reads on one read-only PostgreSQL snapshot.
// At the default isolation level each statement can see a different commit.
func SnapshotOptions() sql.TxOptions {
	return sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
}

// ReadTransaction runs f in a read-only transaction and rolls it back after the read.
func ReadTransaction(ctx context.Context, db *sql.DB, options sql.TxOptions, f func(*sql.Tx) error) error {
	if !options.ReadOnly {
		return errors.New("read transaction requires read-only options")
	}
	tx, err := db.BeginTx(ctx, &options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return f(tx)
}

// Notify sends a PostgreSQL notification in tx, with the supplied channel and payload.
func Notify(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, channel, payload string,
) error {
	_, err := tx.ExecContext(ctx, "SELECT pg_notify($1, $2)", channel, payload)
	return err
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// QueryColumn scans one value per row in query order. Empty results return a nil slice.
func QueryColumn[T any](ctx context.Context, db querier, query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []T
	for rows.Next() {
		var value T
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// QueryVersions reads a UUID and its current version for each row in a watch query.
func QueryVersions(ctx context.Context, db querier, query string, args ...any) (map[uuid.UUID]int64, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[uuid.UUID]int64{}
	for rows.Next() {
		var id uuid.UUID
		var version int64
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		versions[id] = version
	}
	return versions, rows.Err()
}
