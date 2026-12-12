package threads

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/migrations"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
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
	store, _, url := openStore(t)
	hub, err := wakeups.Listen(t.Context(), url, UpdatesChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	wakeup, unsubscribe, err := hub.Subscribe(UpdatesChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)

	createdAt := time.Date(2026, 10, 23, 18, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return createdAt }
	id := uuid.New()
	if err := store.OpenThread(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	awaitWakeup(t, wakeup)
	if err := store.OpenThread(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	assertQuiet(t, wakeup)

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
	renamed, err := store.Rename(t.Context(), id, &name)
	if err != nil {
		t.Fatal(err)
	}
	awaitWakeup(t, wakeup)
	if renamed.Name == nil || *renamed.Name != name {
		t.Fatalf("unexpected renamed metadata: %+v", renamed)
	}
}

func TestRenameCreatesMetadataAndListPageOrdersByCursor(t *testing.T) {
	store, _, _ := openStore(t)
	createdAt := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return createdAt }
	first, second := uuid.New(), uuid.New()
	name := "Test Session"
	row, err := store.Rename(t.Context(), first, &name)
	if err != nil || row.Name == nil || *row.Name != name {
		t.Fatalf("rename first write: %+v %v", row, err)
	}
	createdAt = createdAt.Add(time.Minute)
	if err := store.OpenThread(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	page, err := store.ListPage(t.Context(), 1, nil)
	if err != nil || len(page.Threads) != 1 || page.Threads[0].ID != second || page.Next == nil {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = store.ListPage(t.Context(), 1, page.Next)
	if err != nil || len(page.Threads) != 1 || page.Threads[0].ID != first || page.Next != nil {
		t.Fatalf("second page: %+v %v", page, err)
	}
}

func awaitWakeup(t *testing.T, wakeup <-chan struct{}) {
	t.Helper()
	select {
	case <-wakeup:
	case <-time.After(10 * time.Second):
		t.Fatal("thread metadata write did not notify subscribers")
	}
}

func assertQuiet(t *testing.T, wakeup <-chan struct{}) {
	t.Helper()
	select {
	case <-wakeup:
		t.Fatal("thread metadata operation emitted an unexpected notification")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCommandNoticeAcknowledgementsRemainScopedToExactRevisions(t *testing.T) {
	store, _, _ := openStore(t)
	ctx := t.Context()
	session := NoticeScope{ThreadID: uuid.New(), Issuer: "https://operator.test/identity", Subject: "user/1"}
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
	for _, scope := range []NoticeScope{otherSession, secondOperator, otherIssuer} {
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
	scope := NoticeScope{ThreadID: uuid.New(), Issuer: "https://issuer.example", Subject: "operator"}
	root, left, right := uuid.New(), uuid.New(), uuid.New()

	write := func(base, id uuid.UUID, text string, wantSeparated bool) {
		t.Helper()
		if separated, err := store.WriteDraft(ctx, scope, base, id, text); err != nil || separated != wantSeparated {
			t.Fatalf("write separated=%v, err=%v; want separated=%v", separated, err, wantSeparated)
		}
	}
	assertTexts := func(scope NoticeScope, want ...string) {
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
	ids, err := store.DraftThreads(ctx, scope.Issuer, scope.Subject)
	if err != nil || len(ids) != 1 || ids[0] != scope.ThreadID.String() {
		t.Fatalf("draft presence=%v, err=%v", ids, err)
	}
	ids, err = store.DraftThreads(ctx, scope.Issuer, "another operator")
	if err != nil || len(ids) != 0 {
		t.Fatalf("other operator presence=%v, err=%v", ids, err)
	}
	write(right, uuid.New(), "  \t\n", false)
	ids, err = store.DraftThreads(ctx, scope.Issuer, scope.Subject)
	if err != nil || len(ids) != 0 {
		t.Fatalf("blank draft presence=%v, err=%v", ids, err)
	}
}
