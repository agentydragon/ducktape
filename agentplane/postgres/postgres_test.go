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
	fixture "github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var database *fixture.Database

func TestMain(m *testing.M) {
	os.Exit(fixture.RunIntegrationTests(m.Run, func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, "CREATE TABLE transaction_probe (id integer PRIMARY KEY)")
		return err
	}, &database))
}

func TestDriverURLPreservesConnectionParameters(t *testing.T) {
	const dsn = "host=db password='postgresql+asyncpg://in-password'"
	if postgres.DriverURL(dsn) != dsn {
		t.Fatal("DriverURL changed a keyword connection parameter")
	}
}

func TestNamedTransaction(t *testing.T) {
	db := fixture.Open(t, fixture.URLWithApplicationName(t, database.URL, "fixture").String())
	db.SetMaxOpenConns(1)
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := t.Context()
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
