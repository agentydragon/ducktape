package migrations

import (
	"testing"

	inboxstore "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

func TestDeleteArchivedInboxesSnapshotsAndDeletesOnlyArchivedSessions(t *testing.T) {
	notificationDB := cloneDatabase(t)
	appDB := cloneDatabase(t)
	if _, err := appDB.ExecContext(t.Context(), `CREATE TABLE thread (id uuid PRIMARY KEY, archived boolean NOT NULL)`); err != nil {
		t.Fatal("create App thread fixture:", err)
	}
	archived := uuid.New()
	active := uuid.New()
	if _, err := appDB.ExecContext(t.Context(), `INSERT INTO thread (id, archived) VALUES ($1, true), ($2, false)`, archived, active); err != nil {
		t.Fatal("seed App threads:", err)
	}
	store := inboxstore.New(notificationDB, transaction.New(notificationDB), inboxstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64, EntriesPerInbox: 10_000})
	owner := inboxstore.Owner{Identity: model.Identity{Name: "migration-test", UID: uuid.NewString()}}
	for _, session := range []uuid.UUID{archived, active} {
		if _, err := store.Subscribe(t.Context(), owner, sourceadapter.Subscribe{
			SessionID: session.String(), IdempotencyKey: "open", LifetimeDays: 7,
			Source: sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
		}, sourceadapter.ActionsAuthorization{}); err != nil {
			t.Fatal("create subscription:", err)
		}
		// Subscribing no longer creates an inbox row; the legacy row is what this cleanup finds.
		if _, err := notificationDB.ExecContext(t.Context(), `INSERT INTO inbox (id, session_id, last_cursor, acknowledged, covered,
			expired_through, retired, updated_at, next_attempt, claim_until, owner_identity_name, owner_identity_uid)
			VALUES ($1, $2, 0, 0, 0, 0, false, now(), now(), now(), $3, $4)`,
			uuid.New(), session.String(), owner.Identity.Name, owner.Identity.UID); err != nil {
			t.Fatal("create legacy inbox:", err)
		}
	}
	report, err := DeleteArchivedInboxes(t.Context(), appDB, notificationDB, false)
	if err != nil {
		t.Fatal("dry-run archived inbox migration:", err)
	}
	if report.SessionCount != 1 || report.InboxCount != 1 || report.DeletedCount != 0 {
		t.Fatalf("dry-run report = %+v, want one archived Session and inbox, no deletion", report)
	}
	report, err = DeleteArchivedInboxes(t.Context(), appDB, notificationDB, true)
	if err != nil {
		t.Fatal("apply archived inbox migration:", err)
	}
	if report.DeletedCount != 1 {
		t.Fatalf("apply report = %+v, want one deletion", report)
	}
	var remaining int
	if err := notificationDB.QueryRowContext(t.Context(), `SELECT count(*) FROM inbox WHERE session_id IN ($1, $2)`, archived.String(), active.String()).Scan(&remaining); err != nil {
		t.Fatal("count migrated inboxes:", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining inboxes = %d, want active inbox only", remaining)
	}
}
