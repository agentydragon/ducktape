package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lib/pq"
)

func TestListJournalSessionsUsesExclusiveKeyset(t *testing.T) {
	store := newTestStore(t)
	want := []string{openSessionForStore(t, store, "").ID, openSessionForStore(t, store, "").ID}
	slices.Sort(want)
	var actual []string
	for after := ""; ; {
		page, err := store.ListJournalSessions(t.Context(), after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if len(actual) == len(want) || len(page) != 1 {
			t.Fatalf("unexpected page %v after %q", page, after)
		}
		actual = append(actual, page[0])
		after = page[0]
	}
	if !slices.Equal(actual, want) {
		t.Fatalf("listed %v, want %v", actual, want)
	}
}

func TestJournalLockUsesConfiguredTransactionLocalLockWait(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	_, err := store.withJournalSessionLock(t.Context(), session.ID, JournalLockBudget{Wait: 310 * time.Millisecond, Hold: time.Second}, func(ctx context.Context, tx *sql.Tx, _ uint64) error {
		var timeout string
		if err := tx.QueryRowContext(ctx, "SHOW lock_timeout").Scan(&timeout); err != nil {
			return err
		}
		if timeout != "310ms" {
			t.Errorf("lock_timeout = %q, want 310ms", timeout)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestJournalLockTimeoutPreservesDatabaseCause(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	holder, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if _, err := holder.ExecContext(t.Context(), "SELECT id FROM sampler_session WHERE id = $1 FOR UPDATE", session.ID); err != nil {
		t.Fatal(err)
	}
	budget := JournalLockBudget{Wait: 10 * time.Millisecond, Hold: 5 * time.Second}
	_, err = store.withJournalSessionLock(t.Context(), session.ID, budget, func(context.Context, *sql.Tx, uint64) error {
		t.Fatal("acquired a locked Session")
		return nil
	})
	var cause *pq.Error
	if !errors.Is(err, ErrJournalBusy) || !errors.As(err, &cause) || cause.Code != "55P03" {
		t.Fatalf("want retryable busy with PostgreSQL lock cause, got %v", err)
	}
}

func TestJournalLockRetriesOnlyItsOwnDeadline(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	run := func(ctx context.Context, query string) error {
		_, err := store.withJournalSessionLock(ctx, session.ID, JournalLockBudget{Wait: 50 * time.Millisecond, Hold: 75 * time.Millisecond}, func(txCtx context.Context, tx *sql.Tx, _ uint64) error {
			_, err := tx.ExecContext(txCtx, query)
			return err
		})
		return err
	}
	if err := run(t.Context(), "SELECT pg_sleep(5)"); !errors.Is(err, ErrJournalBusy) {
		t.Fatalf("local hold deadline: %v", err)
	}
	if err := run(t.Context(), `DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='57014', MESSAGE='external cancellation'; END $$`); err == nil || errors.Is(err, ErrJournalBusy) {
		t.Fatalf("external cancellation was lost or marked retryable: %v", err)
	}
	store.DB().SetMaxOpenConns(1)
	conn, err := store.DB().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := run(t.Context(), "SELECT 1"); !errors.Is(err, ErrJournalBusy) {
		t.Fatalf("local deadline waiting for connection: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := run(ctx, "SELECT 1"); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrJournalBusy) {
		t.Fatalf("caller's deadline: %v", err)
	}
}
