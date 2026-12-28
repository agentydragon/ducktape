package postgres_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/proto/databasepool"
	fixture "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var database *fixture.Database

func TestMain(m *testing.M) {
	os.Exit(fixture.RunIntegrationTests(m.Run, func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, "CREATE TABLE transaction_probe (id integer PRIMARY KEY)")
		return err
	}, &database))
}

func TestServingPoolLimits(t *testing.T) {
	if open, idle := postgres.PoolLimitsOr(nil, 5, 2); open != 5 || idle != 2 {
		t.Fatalf("legacy limits: %d open, %d idle", open, idle)
	}
	open, idle := int32(3), int32(0)
	pool := &databasepool.DatabasePool{MaxOpen: &open, MaxIdle: &idle}
	maxOpen, maxIdle := postgres.PoolLimitsOr(pool, 5, 2)
	db, err := postgres.Open(t.Context(), database.URL, maxOpen, maxIdle)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if stats := db.Stats(); stats.MaxOpenConnections != 3 || stats.Idle != 0 {
		t.Fatalf("pool after startup ping: %+v", stats)
	}
}

func TestDriverURLPreservesConnectionParameters(t *testing.T) {
	const dsn = "host=db password='postgresql+asyncpg://in-password'"
	if postgres.DriverURL(dsn) != dsn {
		t.Fatal("DriverURL changed a keyword connection parameter")
	}
}

func TestNamedTransaction(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previousProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previousProvider)
		_ = provider.Shutdown(context.Background())
	})
	parentContext, parent := otel.Tracer("postgres_test").Start(t.Context(), "sampler.turn")
	parentSpanContext := parent.SpanContext()

	db := fixture.Open(t, fixture.URLWithApplicationName(t, database.URL, "fixture").String())
	db.SetMaxOpenConns(1)
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := postgres.WithSlowTransactionAttributes(parentContext, func() []slog.Attr {
		return []slog.Attr{
			slog.Int64("conversation_lock_ms", 8),
			slog.String("detail", "private detail"),
			slog.Int64("context_content_queries", 3),
			slog.Int64("context_content_rows", 5),
			slog.Int64("context_content_payload_bytes", 2048),
		}
	})
	rollback := errors.New("request rollback")
	var pid int
	err := postgres.NamedTransaction(ctx, db, sql.TxOptions{}, "fixture.rollback", func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid(), current_setting('application_name')").Scan(&pid, &name); err != nil {
			return err
		}
		if name != "fixture.rollback" {
			t.Errorf("name in transaction = %q, want fixture.rollback", name)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO transaction_probe VALUES (1)"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "SELECT pg_sleep(1.01)"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("NamedTransaction error = %v, want %v", err, rollback)
	}
	for _, field := range []string{"operation=fixture.rollback", "pg_backend_pid=" + strconv.Itoa(pid), "started_at=", "ended_at=", "succeeded=false"} {
		if !strings.Contains(log.String(), field) {
			t.Errorf("slow transaction log missing %q: %s", field, &log)
		}
	}

	var reusedPID, count int
	var name string
	if err := db.QueryRowContext(ctx, `
		SELECT pg_backend_pid(), current_setting('application_name'), (SELECT count(*) FROM transaction_probe)
	`).Scan(&reusedPID, &name, &count); err != nil {
		t.Fatal(err)
	}
	if reusedPID != pid || name != "fixture" || count != 0 {
		t.Fatalf("after rollback: pid=%d, name=%q, rows=%d; want pid=%d, name=fixture, rows=0", reusedPID, name, count, pid)
	}

	quickFailure := errors.New("private failure detail")
	if err := postgres.NamedTransaction(ctx, db, sql.TxOptions{}, "fixture.quick_failure", func(*sql.Tx) error {
		return quickFailure
	}); !errors.Is(err, quickFailure) {
		t.Fatalf("quick failed transaction error = %v, want %v", err, quickFailure)
	}
	if err := postgres.NamedTransaction(ctx, db, sql.TxOptions{}, "fixture.fast_success", func(*sql.Tx) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NamedTransaction(parentContext, db, sql.TxOptions{}, "fixture.untraced", func(*sql.Tx) error {
		return quickFailure
	}); !errors.Is(err, quickFailure) {
		t.Fatal(err)
	}
	parent.End()

	var slowSpan, failedSpan tracetest.SpanStub
	for _, span := range exporter.GetSpans() {
		switch span.Name {
		case "postgres.transaction fixture.rollback":
			slowSpan = span
		case "postgres.transaction fixture.quick_failure":
			failedSpan = span
		case "postgres.transaction fixture.untraced":
			t.Fatal("transaction without supplemental attributes unexpectedly produced a span")
		case "postgres.transaction fixture.fast_success":
			t.Fatal("fast successful transaction unexpectedly produced a span")
		}
	}
	if slowSpan.Name == "" || failedSpan.Name == "" {
		t.Fatalf("missing slow or failed transaction span: %v", exporter.GetSpans())
	}
	if slowSpan.Parent.SpanID() != parentSpanContext.SpanID() ||
		slowSpan.SpanContext.TraceID() != parentSpanContext.TraceID() {
		t.Fatalf("slow transaction span lost its parent: parent=%v span=%v", parentSpanContext, slowSpan)
	}
	if slowSpan.EndTime.Sub(slowSpan.StartTime) < time.Second {
		t.Fatalf("slow transaction span duration %s, want at least one second", slowSpan.EndTime.Sub(slowSpan.StartTime))
	}
	if slowSpan.Status.Description != "transaction failed" || failedSpan.Status.Description != "transaction failed" {
		t.Fatalf("failed transaction statuses: slow=%+v quick=%+v", slowSpan.Status, failedSpan.Status)
	}
	for _, span := range []tracetest.SpanStub{slowSpan, failedSpan} {
		for _, attr := range span.Attributes {
			if attr.Value.Type() == attribute.STRING &&
				(strings.Contains(attr.Value.AsString(), "private") || strings.Contains(attr.Value.AsString(), "SELECT pg_sleep")) {
				t.Errorf("transaction span contains sensitive text in %q: %q", attr.Key, attr.Value.AsString())
			}
		}
	}
	spanAttributes := make(map[attribute.Key]attribute.Value, len(slowSpan.Attributes))
	for _, attr := range slowSpan.Attributes {
		spanAttributes[attr.Key] = attr.Value
	}
	for key, want := range map[attribute.Key]int64{
		"db.postgresql.backend_pid":                    int64(pid),
		"db.transaction.conversation_lock_ms":          8,
		"db.transaction.context_content_queries":       3,
		"db.transaction.context_content_rows":          5,
		"db.transaction.context_content_payload_bytes": 2048,
	} {
		if got := spanAttributes[key].AsInt64(); got != want {
			t.Errorf("slow span attribute %q = %d, want %d", key, got, want)
		}
	}
}

func TestNamedTransactionTimingIncludesPoolWait(t *testing.T) {
	db := fixture.Open(t, fixture.URLWithApplicationName(t, database.URL, "fixture").String())
	db.SetMaxOpenConns(1)
	held, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	before := db.Stats()
	type result struct {
		timing postgres.NamedTransactionTiming
		err    error
	}
	done := make(chan result, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		var timing postgres.NamedTransactionTiming
		err := postgres.NamedTransactionWithTiming(t.Context(), db, sql.TxOptions{}, "fixture.timing", func(tx *sql.Tx) error {
			var name string
			if err := tx.QueryRowContext(t.Context(), "SELECT current_setting('application_name')").Scan(&name); err != nil {
				return err
			}
			if name != "fixture.timing" {
				return errors.New("transaction application name was not set")
			}
			return nil
		}, func(observed postgres.NamedTransactionTiming) { timing = observed })
		done <- result{timing: timing, err: err}
	}()
	<-started
	deadline := time.Now().Add(5 * time.Second)
	for db.Stats().WaitCount == before.WaitCount && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if db.Stats().WaitCount == before.WaitCount {
		_ = held.Rollback()
		t.Fatal("NamedTransaction did not wait for the held connection")
	}
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil {
		t.Fatal(got.err)
	}
	poolWait := db.Stats().WaitDuration - before.WaitDuration
	if poolWait <= 0 || poolWait > got.timing.Begin {
		t.Errorf("pool wait %s is not included in BeginTx timing %s", poolWait, got.timing.Begin)
	}
	if !got.timing.NameAttempted || got.timing.Name <= 0 {
		t.Errorf("name timing = %+v, want the application-name query duration", got.timing)
	}
}

func TestSnapshotKeepsRelatedReadsConsistent(t *testing.T) {
	ctx := t.Context()
	db := fixture.Open(t, database.Clone(t))

	err := postgres.ReadTransaction(ctx, db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		count := func() int {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM transaction_probe").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := count()
		// A separate connection commits between the reader's two queries.
		if _, err := db.ExecContext(ctx, "INSERT INTO transaction_probe VALUES (1)"); err != nil {
			return err
		}
		if after := count(); after != before {
			t.Errorf("snapshot saw row count change from %d to %d", before, after)
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO transaction_probe VALUES (2)")
		return err
	})
	var state interface{ SQLState() string }
	if !errors.As(err, &state) || state.SQLState() != "25006" {
		t.Fatalf("write in snapshot returned %v, want read_only_sql_transaction", err)
	}
}

func TestTransactionRollsBackBeforePanicEscapes(t *testing.T) {
	db := fixture.Open(t, database.Clone(t))
	db.SetMaxOpenConns(1)
	cause := errors.New("abort projection")
	func() {
		defer func() {
			if got := recover(); got != cause {
				t.Fatalf("panic = %v, want %v", got, cause)
			}
		}()
		err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO transaction_probe VALUES (42)"); err != nil {
				return err
			}
			panic(cause)
		})
		t.Fatalf("transaction returned: %v", err)
	}()
	if n := db.Stats().InUse; n != 0 {
		t.Fatalf("%d connections still held after panic", n)
	}
	if got := fixture.Count(t, db, "SELECT count(*) FROM transaction_probe WHERE id=42"); got != 0 {
		t.Fatalf("found %d rows after rollback", got)
	}
}
