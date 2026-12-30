package metadata

import (
	"database/sql"
	"errors"
	"os"
	"slices"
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

func TestOpenRenameAndNotifications(t *testing.T) {
	store, db, url := openStore(t)
	observe := wakeups.Observe(t, db, url, SessionMetadataChannel)

	createdAt := time.Date(2026, 10, 23, 18, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return createdAt }
	id := uuid.New()
	if row, err := store.GetSessionMetadata(t.Context(), id); err != nil || row != nil {
		t.Fatalf("metadata before open = %+v, %v; want none", row, err)
	}
	open := func() {
		if err := store.OpenSessionMetadata(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if changes := observe(open); !changes[SessionMetadataChannel] {
		t.Fatal("opening new Session metadata did not notify subscribers")
	}
	if changes := observe(open); changes[SessionMetadataChannel] {
		t.Fatal("reopening Session metadata notified subscribers")
	}

	row, err := store.GetSessionMetadata(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if row == nil {
		t.Fatal("opened Session metadata is missing")
	}
	if row.ID != id || !row.CreatedAt.Equal(createdAt) || row.Name != nil {
		t.Fatalf("unexpected opened metadata: %+v", *row)
	}

	name := "preferences.Operator title"
	changes := observe(func() {
		renamed, err := store.Rename(t.Context(), id, &name)
		if err != nil {
			t.Fatal(err)
		}

		if renamed.Name == nil || *renamed.Name != name {
			t.Fatalf("unexpected renamed metadata: %+v", renamed)
		}
	})
	if !changes[SessionMetadataChannel] {
		t.Fatal("renaming the Session did not notify subscribers")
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
		if err := store.OpenSessionMetadata(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	var cursor *PageCursor
	for i, want := range []uuid.UUID{third, second, first} {
		page, err := store.ListPage(t.Context(), 1, cursor)
		if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != want || (page.Next == nil) != (want == first) {
			t.Fatalf("page %d after %v: got %+v, %v, want %v", i, cursor, page, err, want)
		}
		cursor = page.Next
	}
}

func TestCommandNoticeAcknowledgementsRemainScopedToExactRevisions(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	session := SessionScope{SessionID: uuid.New(), Operator: preferences.Operator{Issuer: "https://operator.test/identity", Subject: "user/1"}}
	otherSession := session
	otherSession.SessionID = uuid.New()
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
	for _, scope := range []SessionScope{otherSession, secondOperator, otherIssuer} {
		if _, err := store.ListNoticeAcknowledgements(ctx, scope, &page[0].ID, 2); !errors.Is(err, ErrNoticeCursor) {
			t.Fatalf("cross-scope cursor: %v", err)
		}
	}
	if rows, err := store.FindNoticeAcknowledgements(ctx, otherIssuer, []NoticeRevision{old}); err != nil || len(rows) != 0 {
		t.Fatalf("different issuer with same subject: %v, %v", rows, err)
	}
	var issuer, subject string
	if err := store.db.QueryRowContext(ctx, "SELECT operator_issuer,operator_subject FROM session_command_notice_acknowledgement WHERE acknowledgement_id=$1", page[0].ID).Scan(&issuer, &subject); err != nil || issuer != session.Issuer || subject != session.Subject {
		t.Fatalf("persisted OIDC identity: issuer=%q subject=%q err=%v", issuer, subject, err)
	}
	next, err := store.ListNoticeAcknowledgements(ctx, session, &page[0].ID, 2)
	if err != nil || len(next) != 2 || next[0].NoticeRevision != other || next[1].NoticeRevision != old || !next[1].AcknowledgedAt.Equal(ackTime) {
		t.Fatalf("older revisions: %v, %v", next, err)
	}
}

func TestThreadSeenIsMonotonicAndPrivate(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	scope := OperatorScope{Operator: preferences.Operator{Issuer: "issuer", Subject: "alice"}, ThreadID: uuid.New()}
	for _, change := range []int64{2, 7, 4, 7} {
		if err := store.AdvanceThreadSeen(ctx, scope, change); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		operator preferences.Operator
		id       uuid.UUID
		want     int64
	}{
		{scope.Operator, scope.ThreadID, 7},
		{scope.Operator, uuid.New(), 0},
		{preferences.Operator{Issuer: "issuer", Subject: "bob"}, scope.ThreadID, 0},
		{preferences.Operator{Issuer: "other", Subject: "alice"}, scope.ThreadID, 0},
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
	alice := OperatorScope{Operator: preferences.Operator{Issuer: "issuer", Subject: "alice"}, ThreadID: id}
	bob := OperatorScope{Operator: preferences.Operator{Issuer: "issuer", Subject: "bob"}, ThreadID: id}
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
	name := "Session title"
	if _, err := store.Rename(ctx, id, &name); err != nil {
		t.Fatal(err)
	}
	check(alice, OperatorThreadState{Title: "First"})
	check(bob, OperatorThreadState{})
	check(OperatorScope{Operator: preferences.Operator{Issuer: "other", Subject: "alice"}, ThreadID: id}, OperatorThreadState{})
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
	scope := OperatorScope{ThreadID: uuid.New(), Operator: preferences.Operator{Issuer: "issuer", Subject: "alice"}}
	key := preferences.OperatorKey(scope.Operator)
	observe := wakeups.ObserveKeys(t, db, url, OperatorThreadStateChannel, key, preferences.OperatorKey(preferences.Operator{Issuer: "issuer", Subject: "bob"}))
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
