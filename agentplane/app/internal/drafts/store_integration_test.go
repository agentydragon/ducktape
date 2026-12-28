package drafts

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/app/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase))
}

func openStore(t *testing.T) (*Store, *sql.DB, string) {
	t.Helper()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	db.SetMaxOpenConns(8)
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return NewStore(db), db, url
}

func sessionScope() Scope {
	return Scope{
		TargetID: uuid.New(),
		Namespace: Namespace{
			Kind:     Session,
			Operator: preferences.Operator{Issuer: "https://issuer.example", Subject: "operator"},
		},
	}
}

func TestDraftsForkWithoutResurrectingRetiredText(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	scope := sessionScope()
	root := uuid.MustParse("11111111-1111-8111-8111-111100000001")
	left := uuid.MustParse("11111111-1111-8111-8111-111100000002")
	right := uuid.MustParse("22222222-2222-8222-8222-222200000001")

	write := func(base, id uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(ctx, scope, base, id, text); err != nil || separated != wantSeparated {
			t.Fatalf("write separated=%v, err=%v; want separated=%v", separated, err, wantSeparated)
		}
	}
	assertTexts := func(scope Scope, want ...string) {
		t.Helper()
		drafts, err := store.ListDrafts(ctx, scope)
		if err != nil || len(drafts) != len(want) {
			t.Fatalf("list drafts=%v, err=%v; want %v", drafts, err, want)
		}
		for i, draft := range drafts {
			if draft.Text != want[i] {
				t.Fatalf("list draft %d=%q; want %q", i, draft.Text, want[i])
			}
		}
	}

	if _, err := store.WriteDraft(ctx, scope, root, left, "out of order"); !errors.Is(err, ErrDraftBaseUnknown) {
		t.Fatalf("unknown base: %v", err)
	}
	assertTexts(scope)
	write(uuid.Nil, root, "starting draft", false)
	write(root, left, "laptop edit", false)
	write(root, right, "phone edit", true)
	assertTexts(scope, "phone edit", "laptop edit")
	write(left, uuid.New(), "", false)
	write(root, left, "laptop edit", false) // Delayed retry of the original write.
	write(root, right, "phone edit", true)
	write(root, uuid.New(), "", false) // A stale discard cannot remove either successor.
	assertTexts(scope, "phone edit")
	other := scope
	other.Subject = "another operator"
	assertTexts(other)
	other = scope
	other.TargetID = uuid.New()
	assertTexts(other)
	ids, err := store.DraftTargetIDs(ctx, scope.Namespace)
	if err != nil || len(ids) != 1 || ids[0] != scope.TargetID.String() {
		t.Fatalf("draft presence=%v, err=%v", ids, err)
	}
	ids, err = store.DraftTargetIDs(ctx, Namespace{Kind: Session, Operator: preferences.Operator{Issuer: scope.Issuer, Subject: "another operator"}})
	if err != nil || len(ids) != 0 {
		t.Fatalf("other operator presence=%v, err=%v", ids, err)
	}
	write(right, uuid.MustParse("22222222-2222-8222-8222-222200000002"), "  \t\n", false)
	ids, err = store.DraftTargetIDs(ctx, scope.Namespace)
	if err != nil || len(ids) != 0 {
		t.Fatalf("blank draft presence=%v, err=%v", ids, err)
	}
}

func TestCompactDraftReplay(t *testing.T) {
	store, db, _ := openStore(t)
	ctx := t.Context()
	scope := sessionScope()
	revision := func(n byte) uuid.UUID {
		id := uuid.MustParse("77777777-7777-8777-8777-777700000000")
		id[15] = n
		return id
	}
	write := func(base, id uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(ctx, scope, base, id, text); err != nil || separated != wantSeparated {
			t.Fatalf("write %v separated=%v, err=%v; want separated=%v", id, separated, err, wantSeparated)
		}
	}
	root, gap, child, fork := revision(1), revision(2), revision(3), revision(4)
	write(uuid.Nil, root, "starting draft", false)
	write(root, child, "sent", false)
	write(child, uuid.New(), "", false)
	write(uuid.Nil, root, "starting draft", false)
	write(root, child, "sent", false)
	if _, err := store.WriteDraft(ctx, scope, gap, fork, "out of order"); !errors.Is(err, ErrDraftBaseUnknown) {
		t.Fatalf("unseen base in a sequence gap: %v", err)
	}
	write(root, fork, "stale edit", true)
	write(fork, uuid.New(), "", false)
	write(root, fork, "stale edit", true)
	write(uuid.Nil, gap, "unseen offline draft", false)
	if _, err := store.WriteDraft(ctx, scope, root, uuid.New(), "obsolete save"); err == nil {
		t.Fatal("accepted a UUIDv4 save from an old writer")
	}
	write(root, revision(5), "other tab edit", true)
	write(root, uuid.New(), "", false)
	drafts, err := store.ListDrafts(ctx, scope)
	if err != nil || len(drafts) != 2 || drafts[0].Text != "other tab edit" || drafts[1].Text != "unseen offline draft" {
		t.Fatalf("surviving unsent drafts=%v, err=%v", drafts, err)
	}

	// Simulate the old App binary's SQL, including its replay of the original
	// creation. It must not be able to bypass the fence after a rolling update.
	if _, err := db.ExecContext(ctx, `UPDATE thread_draft_revision SET body=NULL WHERE revision_id=$1`, gap); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, body)
		VALUES ($1,$2,$3,$4,'resurrected') ON CONFLICT DO NOTHING`,
		scope.TargetID, scope.Issuer, scope.Subject, root); err == nil {
		t.Fatal("old writer replayed a compacted revision")
	}
	var revisions, ranges int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM thread_draft_revision),
		(SELECT count(*) FROM thread_draft_replay, unnest(retired))`).Scan(&revisions, &ranges); err != nil {
		t.Fatal(err)
	}
	if revisions != 1 || ranges != 1 {
		t.Fatalf("expected the other tab draft and a single compact range, got %d revisions and %d ranges", revisions, ranges)
	}
	other := scope
	other.Subject = "another operator"
	if _, err := store.WriteDraft(ctx, other, uuid.Nil, root, "independent"); err != nil {
		t.Fatal(err)
	}
	if drafts, err := store.ListDrafts(ctx, other); err != nil || len(drafts) != 1 || drafts[0].Text != "independent" {
		t.Fatalf("other operator's draft=%v, err=%v", drafts, err)
	}
}

func TestDraftReplayWaitingForRetirement(t *testing.T) {
	store, db, _ := openStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	scope := sessionScope()
	id := uuid.MustParse("77777777-7777-8777-8777-7777ffffffff")
	if _, err := store.WriteDraft(ctx, scope, uuid.Nil, id, "original"); err != nil {
		t.Fatal(err)
	}
	retirement, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer retirement.Rollback()
	if _, err := retirement.ExecContext(ctx, "UPDATE thread_draft_revision SET body=NULL WHERE revision_id=$1", id); err != nil {
		t.Fatal(err)
	}
	replay, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	blocked := postgres.BackendPID(t, ctx, replay)
	blocker := postgres.BackendPID(t, ctx, retirement)
	done := make(chan error, 1)
	go func() {
		_, err := replay.ExecContext(ctx, `INSERT INTO thread_draft_revision
			(thread_id, operator_issuer, operator_subject, revision_id, body)
			VALUES ($1,$2,$3,$4,'original') ON CONFLICT DO NOTHING`,
			scope.TargetID, scope.Issuer, scope.Subject, id)
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, db, blocked, blocker)
	if err := retirement.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("replay accepted after the unique-index conflict disappeared")
	}
	if _, err := store.WriteDraft(ctx, scope, uuid.Nil, id, "original"); err != nil {
		t.Fatal(err)
	}
	if drafts, err := store.ListDrafts(ctx, scope); err != nil || len(drafts) != 0 {
		t.Fatalf("contending replay resurrected drafts=%v, err=%v", drafts, err)
	}
}

func TestDraftSequence(t *testing.T) {
	store, db, _ := openStore(t)
	ctx := t.Context()
	scope := sessionScope()
	id := func(n byte) uuid.UUID {
		revision := uuid.MustParse("77777777-7777-8777-8777-777700000000")
		revision[15] = n
		return revision
	}
	write := func(base, revision uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(ctx, scope, base, revision, text); err != nil || separated != wantSeparated {
			t.Fatalf("write %v separated=%v, err=%v; want separated=%v", revision, separated, err, wantSeparated)
		}
	}
	sequence := func(base, first, last uuid.UUID, text string, wantSeparated bool, wantErr error) {
		t.Helper()
		separated, err := store.WriteDraftSequence(ctx, scope, base, first, last, text)
		if !errors.Is(err, wantErr) || separated != wantSeparated {
			t.Fatalf("sequence %v..%v separated=%v, err=%v; want separated=%v err=%v", first, last, separated, err, wantSeparated, wantErr)
		}
	}
	sequence(uuid.Nil, id(2), id(1), "reversed", false, ErrDraftSequenceInvalid)
	sequence(uuid.Nil, id(1), uuid.New(), "other writer", false, ErrDraftSequenceInvalid)
	sequence(id(2), id(1), id(3), "cycle", false, ErrDraftSequenceInvalid)
	sequence(id(0), id(1), id(3), "missing parent", false, ErrDraftBaseUnknown)
	sequence(uuid.Nil, id(1), id(100), "tip", false, nil)
	var revisions, ranges int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM thread_draft_revision),
		(SELECT count(*) FROM thread_draft_replay, unnest(retired))`).Scan(&revisions, &ranges); err != nil {
		t.Fatal(err)
	}
	if revisions != 1 || ranges != 1 {
		t.Fatalf("got %d revisions, %d ranges, want one tip and one compact range", revisions, ranges)
	}
	// A lost reply or competing drain replays the immutable individual edits.
	sequence(uuid.Nil, id(1), id(100), "tip", false, ErrDraftSequenceOverlap)
	sequence(uuid.Nil, id(35), id(110), "retired overlap", false, ErrDraftSequenceOverlap)
	sequence(uuid.Nil, id(100), id(110), "live overlap", false, ErrDraftSequenceOverlap)
	write(uuid.Nil, id(1), "first", false)
	write(id(49), id(50), "intermediate", false)
	write(id(99), id(100), "tip", false)
	// A sibling pinned the middle of the burst before this tab synced.
	sequence(id(50), id(101), id(103), "sibling", true, nil)
	write(id(50), id(101), "s", true)
	write(id(101), id(102), "si", false)
	write(id(102), id(103), "sibling", false)
	sequence(id(100), id(104), id(105), "new tip", false, nil)
	write(id(105), uuid.New(), "", false)
	write(id(104), id(105), "new tip", false)
	drafts, err := store.ListDrafts(ctx, scope)
	if err != nil || len(drafts) != 1 || drafts[0].Text != "sibling" {
		t.Fatalf("surviving drafts=%v, err=%v", drafts, err)
	}
}

// An older replica can be inserting a skipped ID while a sequence is
// committing. Its INSERT must wait even though the two primary keys differ.
func TestDraftSequenceFencesConcurrentInsert(t *testing.T) {
	store, db, _ := openStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	scope := sessionScope()
	first := uuid.MustParse("77777777-7777-8777-8777-777700000000")
	last := uuid.MustParse("77777777-7777-8777-8777-777700000001")
	sequence, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sequence.Rollback()
	const insert = `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, body)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`
	if _, err := sequence.ExecContext(ctx, insert, scope.TargetID, scope.Issuer, scope.Subject, last, "tip"); err != nil {
		t.Fatal(err)
	}
	replay, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	blocked := postgres.BackendPID(t, ctx, replay)
	blocker := postgres.BackendPID(t, ctx, sequence)
	done := make(chan error, 1)
	go func() {
		_, err := replay.ExecContext(ctx, insert, scope.TargetID, scope.Issuer, scope.Subject, first, "intermediate")
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, db, blocked, blocker)
	if _, err := sequence.ExecContext(ctx, `INSERT INTO thread_draft_replay
		(thread_id, operator_issuer, operator_subject, writer, retired, separated)
		VALUES ($1,$2,$3,substring(uuid_send($4) FOR 12),'{[0,1)}','{}')`, scope.TargetID, scope.Issuer, scope.Subject, first); err != nil {
		t.Fatal(err)
	}
	if err := sequence.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("concurrent insert resurrected skipped text")
	}
	if drafts, err := store.ListDrafts(ctx, scope); err != nil || len(drafts) != 1 || drafts[0].RevisionID != last {
		t.Fatalf("surviving drafts=%v, err=%v", drafts, err)
	}
}

func TestDraftWakeups(t *testing.T) {
	store, db, url := openStore(t)
	scope := sessionScope()
	other := scope
	other.Subject = "other"
	sibling := scope
	sibling.TargetID = uuid.New()
	authored := scope
	authored.Kind = AuthoredThread
	observe := wakeups.ObserveKeys(t, db, url, DraftChannel, preferences.OperatorKey(scope.Operator), DraftKey(scope), preferences.OperatorKey(other.Operator), DraftKey(other), DraftKey(sibling), DraftKey(authored))
	write := func(scope Scope, base, id uuid.UUID, text string, changed bool) {
		t.Helper()
		woke := observe(func() {
			if _, err := store.WriteDraft(t.Context(), scope, base, id, text); err != nil {
				t.Fatal(err)
			}
		})
		for key, got := range woke {
			want := changed && (key == preferences.OperatorKey(scope.Operator) || key == DraftKey(scope))
			if got != want {
				t.Errorf("draft wakeup %q = %t, want %t", key, got, want)
			}
		}
	}
	id := uuid.MustParse("11111111-1111-8111-8111-111100000001")
	write(scope, uuid.Nil, id, "hello", true)
	write(scope, uuid.Nil, id, "hello", false)
	write(authored, uuid.Nil, id, "private", true)
	write(scope, id, uuid.Nil, "", true)
	write(scope, id, uuid.Nil, "", false)
}
