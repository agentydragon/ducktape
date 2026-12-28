package threads

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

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

func TestOpenRenameAndNotifications(t *testing.T) {
	store, db, url := openStore(t)
	observe := wakeups.Observe(t, db, url, UpdatesChannel)

	createdAt := time.Date(2026, 10, 23, 18, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return createdAt }
	id := uuid.New()
	open := func() {
		if err := store.OpenThread(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if !observe(open)[UpdatesChannel] {
		t.Fatal("opening a new thread did not notify subscribers")
	}
	if observe(open)[UpdatesChannel] {
		t.Fatal("reopening the thread notified subscribers")
	}

	thread, err := store.GetThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if thread == nil {
		t.Fatal("opened thread is missing")
	}
	if thread.ID != id || !thread.CreatedAt.Equal(createdAt) || thread.Name != nil {
		t.Fatalf("unexpected opened metadata: %+v", *thread)
	}

	name := "Operator title"
	changes := observe(func() {
		renamed, err := store.Rename(t.Context(), id, &name)
		if err != nil {
			t.Fatal(err)
		}

		if renamed.Name == nil || *renamed.Name != name {
			t.Fatalf("unexpected renamed metadata: %+v", renamed)
		}
	})
	if !changes[UpdatesChannel] {
		t.Fatal("renaming the thread did not notify subscribers")
	}
}

func TestRenameCreatesMetadataAndListPageOrdersByCursor(t *testing.T) {
	store, _, _ := openStore(t)
	createdAt := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return createdAt }
	first, second, third := uuid.UUID{15: 4}, uuid.UUID{15: 2}, uuid.UUID{15: 3}
	name := "Test Session"
	row, err := store.Rename(t.Context(), first, &name)
	if err != nil || row.Name == nil || *row.Name != name {
		t.Fatalf("rename first write: %+v %v", row, err)
	}
	createdAt = createdAt.Add(time.Minute)
	// Two rows share the timestamp at a page boundary. The older row has a larger UUID.
	for _, id := range []uuid.UUID{second, third} {
		if err := store.OpenThread(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	var cursor *PageCursor
	for i, want := range []uuid.UUID{third, second, first} {
		page, err := store.ListPage(t.Context(), 1, cursor)
		if err != nil || len(page.Threads) != 1 || page.Threads[0].ID != want || (page.Next == nil) != (want == first) {
			t.Fatalf("page %d after %v: got %+v, %v, want %v", i, cursor, page, err, want)
		}
		cursor = page.Next
	}
}

func TestCommandNoticeAcknowledgementsRemainScopedToExactRevisions(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	session := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "https://operator.test/identity", Subject: "user/1"}}
	otherSession := session
	otherSession.ThreadID = uuid.New()
	secondOperator := session
	secondOperator.Subject = "user/2"
	otherIssuer := session
	otherIssuer.Issuer = "https://other.test/identity"
	old := NoticeRevision{CommandID: "same-command", Version: 37}
	changed := NoticeRevision{CommandID: old.CommandID, Version: old.Version + 1}
	other := NoticeRevision{CommandID: "other-command", Version: 39}
	execution := NoticeRevision{CommandID: old.CommandID, OutcomeCursor: old.Version}
	for _, notice := range []NoticeRevision{old, old, other} {
		if err := store.AcknowledgeNotice(ctx, session, notice); err != nil {
			t.Fatal(err)
		}
	}
	found, err := store.FindNoticeAcknowledgements(ctx, session, []NoticeRevision{old, changed, {CommandID: other.CommandID, Version: old.Version}})
	if err != nil || len(found) != 1 || found[0].NoticeRevision != old {
		t.Fatalf("exact revisions: %v, %v", found, err)
	}
	ackTime := found[0].AcknowledgedAt
	if err := store.AcknowledgeNotice(ctx, session, execution); err != nil {
		t.Fatal(err)
	}
	found, err = store.FindNoticeAcknowledgements(ctx, session, []NoticeRevision{
		old, execution, {CommandID: execution.CommandID, OutcomeCursor: execution.OutcomeCursor + 1},
	})
	if err != nil || len(found) != 2 {
		t.Fatalf("independent delivery and execution revisions: %v, %v", found, err)
	}
	history, err := store.ListExecutionFailureAcknowledgements(ctx, session, nil, 1)
	if err != nil || len(history) != 1 || history[0].NoticeRevision != execution {
		t.Fatalf("execution history: %v, %v", history, err)
	}
	if !slices.Contains(found, history[0]) {
		t.Fatalf("batch %v does not contain the execution acknowledgement from history %v", found, history[0])
	}
	if rows, err := store.FindNoticeAcknowledgements(ctx, secondOperator, []NoticeRevision{execution}); err != nil || len(rows) != 0 {
		t.Fatalf("another operator's execution lookup: %v, %v", rows, err)
	}
	if rows, err := store.ListNoticeAcknowledgements(ctx, secondOperator, nil, 1); err != nil || len(rows) != 0 {
		t.Fatalf("another operator's history: %v, %v", rows, err)
	}
	if rows, err := store.FindNoticeAcknowledgements(ctx, secondOperator, []NoticeRevision{old}); err != nil || len(rows) != 0 {
		t.Fatalf("another operator's lookup: %v, %v", rows, err)
	}
	if err := store.AcknowledgeNotice(ctx, secondOperator, old); err != nil {
		t.Fatal(err)
	}
	if rows, err := store.FindNoticeAcknowledgements(ctx, secondOperator, []NoticeRevision{old}); err != nil || len(rows) != 1 {
		t.Fatalf("independent acknowledgement: %v, %v", rows, err)
	}
	found, err = store.FindNoticeAcknowledgements(ctx, otherSession, []NoticeRevision{old})
	if err != nil || len(found) != 0 {
		t.Fatalf("other Session: %v, %v", found, err)
	}

	if err := store.AcknowledgeNotice(ctx, session, changed); err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeNotice(ctx, session, old); err != nil {
		t.Fatal(err)
	}
	page, err := store.ListNoticeAcknowledgements(ctx, session, nil, 1)
	if err != nil || len(page) != 2 || page[0].NoticeRevision != changed || page[1].NoticeRevision != other {
		t.Fatalf("first page and lookahead: %v, %v", page, err)
	}
	for _, scope := range []OperatorScope{otherSession, secondOperator, otherIssuer} {
		if _, err := store.ListNoticeAcknowledgements(ctx, scope, &page[0].ID, 2); !errors.Is(err, ErrNoticeCursor) {
			t.Fatalf("cross-scope cursor: %v", err)
		}
	}
	if rows, err := store.FindNoticeAcknowledgements(ctx, otherIssuer, []NoticeRevision{old}); err != nil || len(rows) != 0 {
		t.Fatalf("different issuer with same subject: %v, %v", rows, err)
	}
	var issuer, subject string
	if err := store.db.QueryRowContext(ctx, "SELECT operator_issuer,operator_subject FROM command_notice_acknowledgement WHERE acknowledgement_id=$1", page[0].ID).Scan(&issuer, &subject); err != nil || issuer != session.Issuer || subject != session.Subject {
		t.Fatalf("persisted OIDC identity: issuer=%q subject=%q err=%v", issuer, subject, err)
	}
	next, err := store.ListNoticeAcknowledgements(ctx, session, &page[0].ID, 2)
	if err != nil || len(next) != 2 || next[0].NoticeRevision != other || next[1].NoticeRevision != old || !next[1].AcknowledgedAt.Equal(ackTime) {
		t.Fatalf("older revisions: %v, %v", next, err)
	}
}

func TestDraftsForkWithoutResurrectingRetiredText(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "https://issuer.example", Subject: "operator"}}
	root := uuid.MustParse("11111111-1111-8111-8111-111100000001")
	left := uuid.MustParse("11111111-1111-8111-8111-111100000002")
	right := uuid.MustParse("22222222-2222-8222-8222-222200000001")

	write := func(base, id uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(ctx, scope, base, id, text); err != nil || separated != wantSeparated {
			t.Fatalf("write separated=%v, err=%v; want separated=%v", separated, err, wantSeparated)
		}
	}
	assertTexts := func(scope OperatorScope, want ...string) {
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
	other.ThreadID = uuid.New()
	assertTexts(other)
	ids, err := store.DraftTargetIDs(ctx, scope.Operator)
	if err != nil || len(ids) != 1 || ids[0] != scope.ThreadID.String() {
		t.Fatalf("draft presence=%v, err=%v", ids, err)
	}
	ids, err = store.DraftTargetIDs(ctx, Operator{Issuer: scope.Issuer, Subject: "another operator"})
	if err != nil || len(ids) != 0 {
		t.Fatalf("other operator presence=%v, err=%v", ids, err)
	}
	write(right, uuid.MustParse("22222222-2222-8222-8222-222200000002"), "  \t\n", false)
	ids, err = store.DraftTargetIDs(ctx, scope.Operator)
	if err != nil || len(ids) != 0 {
		t.Fatalf("blank draft presence=%v, err=%v", ids, err)
	}
}

func TestCompactDraftReplay(t *testing.T) {
	store, db, _ := openStore(t)
	ctx := t.Context()
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "https://issuer.example", Subject: "operator"}}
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
		scope.ThreadID, scope.Issuer, scope.Subject, root); err == nil {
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
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "https://issuer.example", Subject: "operator"}}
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
			scope.ThreadID, scope.Issuer, scope.Subject, id)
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
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "issuer", Subject: "operator"}}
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
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "issuer", Subject: "operator"}}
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
	if _, err := sequence.ExecContext(ctx, insert, scope.ThreadID, scope.Issuer, scope.Subject, last, "tip"); err != nil {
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
		_, err := replay.ExecContext(ctx, insert, scope.ThreadID, scope.Issuer, scope.Subject, first, "intermediate")
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, db, blocked, blocker)
	if _, err := sequence.ExecContext(ctx, `INSERT INTO thread_draft_replay
		(thread_id, operator_issuer, operator_subject, writer, retired, separated)
		VALUES ($1,$2,$3,substring(uuid_send($4) FOR 12),'{[0,1)}','{}')`, scope.ThreadID, scope.Issuer, scope.Subject, first); err != nil {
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
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "https://issuer.example", Subject: "operator"}}
	other := scope
	other.Subject = "other"
	sibling := scope
	sibling.ThreadID = uuid.New()
	observe := wakeups.ObserveKeys(t, db, url, DraftChannel, OperatorKey(scope.Operator), DraftKey(scope), OperatorKey(other.Operator), DraftKey(other), DraftKey(sibling))
	write := func(base, id uuid.UUID, text string, changed bool) {
		t.Helper()
		woke := observe(func() {
			if _, err := store.WriteDraft(t.Context(), scope, base, id, text); err != nil {
				t.Fatal(err)
			}
		})
		for key, got := range woke {
			want := changed && (key == OperatorKey(scope.Operator) || key == DraftKey(scope))
			if got != want {
				t.Errorf("draft wakeup %q = %t, want %t", key, got, want)
			}
		}
	}
	id := uuid.MustParse("11111111-1111-8111-8111-111100000001")
	write(uuid.Nil, id, "hello", true)
	write(uuid.Nil, id, "hello", false)
	write(id, uuid.Nil, "", true)
	write(id, uuid.Nil, "", false)
}

func TestThreadSeenIsMonotonicAndPrivate(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	scope := OperatorScope{Operator: Operator{Issuer: "issuer", Subject: "alice"}, ThreadID: uuid.New()}
	for _, change := range []int64{2, 7, 4, 7} {
		if err := store.AdvanceThreadSeen(ctx, scope, change); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		operator Operator
		id       uuid.UUID
		want     int64
	}{
		{scope.Operator, scope.ThreadID, 7},
		{scope.Operator, uuid.New(), 0},
		{Operator{Issuer: "issuer", Subject: "bob"}, scope.ThreadID, 0},
		{Operator{Issuer: "other", Subject: "alice"}, scope.ThreadID, 0},
	} {
		seen, err := store.OperatorThreadStates(ctx, tc.operator)
		if err != nil || seen[tc.id.String()].SeenChange != tc.want {
			t.Fatalf("read positions for %+v: %v, %v", tc, seen, err)
		}
	}
}

func TestThreadTitlesArePrivate(t *testing.T) {
	store, db, _ := openStore(t)
	ctx := t.Context()
	id := uuid.New()
	alice := OperatorScope{Operator: Operator{Issuer: "issuer", Subject: "alice"}, ThreadID: id}
	bob := OperatorScope{Operator: Operator{Issuer: "issuer", Subject: "bob"}, ThreadID: id}
	set := func(scope OperatorScope, title string) {
		t.Helper()
		if err := store.SetThreadTitle(ctx, scope, title); err != nil {
			t.Fatal(err)
		}
	}
	check := func(scope OperatorScope, want OperatorThreadState) {
		t.Helper()
		threadStates, err := store.OperatorThreadStates(ctx, scope.Operator)
		if err != nil || threadStates[id.String()] != want {
			t.Fatalf("operator thread states for %v: %v, %v", scope, threadStates, err)
		}
	}
	set(alice, "First")
	check(bob, OperatorThreadState{})
	check(OperatorScope{Operator: Operator{Issuer: "other", Subject: "alice"}, ThreadID: id}, OperatorThreadState{})
	set(bob, "Private")
	if err := store.AdvanceThreadSeen(ctx, alice, 7); err != nil {
		t.Fatal(err)
	}
	check(alice, OperatorThreadState{Title: "First", SeenChange: 7})
	set(alice, "Second")
	set(alice, "Second")
	set(alice, "")
	check(alice, OperatorThreadState{SeenChange: 7})
	check(bob, OperatorThreadState{Title: "Private"})
	var history string
	err := db.QueryRowContext(ctx, `SELECT string_agg(title, ',' ORDER BY revision)
 FROM authored_thread_title_revision WHERE operator_issuer=$1 AND operator_subject=$2 AND thread_id=$3`, alice.Issuer, alice.Subject, id).Scan(&history)
	if err != nil || history != "First,Second," {
		t.Fatalf("history: %q, %v", history, err)
	}
}

func TestOperatorThreadStateWakeups(t *testing.T) {
	store, db, url := openStore(t)
	scope := OperatorScope{ThreadID: uuid.New(), Operator: Operator{Issuer: "issuer", Subject: "alice"}}
	key := OperatorKey(scope.Operator)
	observe := wakeups.ObserveKeys(t, db, url, OperatorThreadStateChannel, key, OperatorKey(Operator{Issuer: "issuer", Subject: "bob"}))
	check := func(changed bool, write func() error) {
		t.Helper()
		woke := observe(func() {
			if err := write(); err != nil {
				t.Fatal(err)
			}
		})
		for k, got := range woke {
			if got != (changed && k == key) {
				t.Fatalf("key %q woke=%t, changed=%t", k, got, changed)
			}
		}
	}
	title := func() error { return store.SetThreadTitle(t.Context(), scope, "First") }
	check(true, title)
	check(false, title)
	check(true, func() error { return store.AdvanceThreadSeen(t.Context(), scope, 5) })
	check(false, func() error { return store.AdvanceThreadSeen(t.Context(), scope, 2) })
}
