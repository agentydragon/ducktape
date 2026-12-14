package migrations

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestLegacyDraftsAcrossUpgrade(t *testing.T) {
	db := openDatabase(t)
	migratetest.UpTo(t, db, schema, 10)
	scope := threads.OperatorScope{ThreadID: uuid.New(), Operator: threads.Operator{Issuer: "https://issuer.example", Subject: "operator"}}
	store := threads.NewStore(db)
	active, root, fork := uuid.New(), uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, body, separated) VALUES
		($1, $2, $3, $4, 'unsent', false), ($1, $2, $3, $5, NULL, false), ($1, $2, $3, $6, NULL, true)`,
		scope.ThreadID, scope.Issuer, scope.Subject, active, root, fork)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM thread_draft_revision"); n != 1 {
		t.Fatalf("expected only the unsent draft, got %d rows", n)
	}
	write := func(scope threads.OperatorScope, base, id uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(t.Context(), scope, base, id, text); err != nil || separated != wantSeparated {
			t.Fatalf("write %s separated=%v, err=%v; want separated=%v", id, separated, err, wantSeparated)
		}
	}
	// Replaying a retired revision must never consume even a live parent.
	write(scope, active, root, "replayed", false)
	write(scope, root, fork, "replayed fork", true)
	write(scope, root, uuid.New(), "", false)
	drafts, err := store.ListDrafts(t.Context(), scope)
	if err != nil || len(drafts) != 1 || drafts[0].RevisionID != active || drafts[0].Text != "unsent" {
		t.Fatalf("unsent draft after retries: %v, %v", drafts, err)
	}
	offline := uuid.New()
	if _, err := store.WriteDraft(t.Context(), scope, offline, uuid.New(), "early child"); !errors.Is(err, threads.ErrDraftBaseUnknown) {
		t.Fatalf("unissued base: %v", err)
	}
	write(scope, uuid.Nil, offline, "offline root", false)
	write(scope, fork, uuid.New(), "offline fork", true)
	// A coalesced UUIDv8 chain can fork from a packed UUIDv4 parent. Only the
	// first edit records the fork, even when replayed after the tip is retired.
	first := uuid.MustParse("77777777-7777-8777-8777-777700000001")
	tip := uuid.MustParse("77777777-7777-8777-8777-777700000002")
	if separated, err := store.WriteDraftSequence(t.Context(), scope, root, first, tip, "new composer"); err != nil || !separated {
		t.Fatalf("sequence on packed base: separated=%v, err=%v", separated, err)
	}
	write(scope, tip, uuid.New(), "", false)
	write(scope, root, first, "first edit", true)
	write(scope, first, tip, "new composer", false)
	write(scope, active, uuid.New(), "edited unsent draft", false)
	if drafts, err := store.ListDrafts(t.Context(), scope); err != nil || len(drafts) != 3 {
		t.Fatalf("drafts after offline edits: %v, %v", drafts, err)
	}
	for _, other := range []threads.OperatorScope{
		{ThreadID: uuid.New(), Operator: scope.Operator},
		{ThreadID: scope.ThreadID, Operator: threads.Operator{Issuer: "https://other.example", Subject: scope.Subject}},
		{ThreadID: scope.ThreadID, Operator: threads.Operator{Issuer: scope.Issuer, Subject: "other"}},
	} {
		write(other, uuid.Nil, fork, "independent", false)
		if drafts, err := store.ListDrafts(t.Context(), other); err != nil || len(drafts) != 1 {
			t.Fatalf("draft in another scope: %v, %v", drafts, err)
		}
	}
}

func TestLegacyDraftReplayQueuedAcrossMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	url := testDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 10)
	id, thread := uuid.New(), uuid.New()
	const insert = `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, body)
		VALUES ($1, 'issuer', 'operator', $2, 'starting draft') ON CONFLICT DO NOTHING`
	postgres.Exec(t, db, insert, thread, id)
	retire, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer retire.Rollback()
	if _, err := retire.ExecContext(ctx, "UPDATE thread_draft_revision SET body=NULL WHERE revision_id=$1", id); err != nil {
		t.Fatal(err)
	}
	migrator := postgres.Open(t, url)
	migrator.SetMaxOpenConns(1)
	migrationPID := postgres.BackendPID(t, ctx, migrator)
	migrated := make(chan error, 1)
	go func() { migrated <- Up(ctx, migrator) }()
	postgres.WaitForBlocker(t, ctx, db, migrationPID, postgres.BackendPID(t, ctx, retire))

	// The previous binary's INSERT queues behind the migration while retirement is uncommitted.
	replay, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	replayPID := postgres.BackendPID(t, ctx, replay)
	done := make(chan error, 1)
	go func() {
		var inserted int
		done <- replay.QueryRowContext(ctx, insert+" RETURNING 1", thread, id).Scan(&inserted)
	}()
	postgres.WaitForBlocker(t, ctx, db, replayPID, migrationPID)
	if err := retire.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-migrated; err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old writer replay: got %v, want no inserted row", err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM thread_draft_revision"); n != 0 {
		t.Fatalf("old writer left %d revisions", n)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM thread_draft_legacy_replay"); n != 1 {
		t.Fatalf("expected the racing retirement to be packed, got %d blocks", n)
	}
}

func TestLegacyDraftBlocks(t *testing.T) {
	db := openDatabase(t)
	migratetest.UpTo(t, db, schema, 10)
	thread := uuid.New()
	postgres.Exec(t, db, `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, separated)
		SELECT $1, 'issuer', 'operator', ('00000000-0000-4000-8000-' || lpad((2*i)::text, 12, '0'))::uuid, i%3=0
		FROM generate_series(1, 129) AS i`, thread)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM thread_draft_legacy_replay"); n != 3 {
		t.Fatalf("expected two full blocks and a partial one, got %d blocks", n)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM generate_series(1, 259) AS i
		WHERE legacy_draft_replay($1, 'issuer', 'operator',
			('00000000-0000-4000-8000-' || lpad(i::text, 12, '0'))::uuid)
		IS DISTINCT FROM CASE WHEN i%2=0 THEN i%6=0 END`, thread); n != 0 {
		t.Fatalf("wrong replay decision for %d revisions or gaps", n)
	}
}
