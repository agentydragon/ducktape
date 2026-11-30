package inbox

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, migrations.Up, &integrationDatabase))
}

func newStorageIntegrationDatabase(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	return db, t.Context()
}

func defaultQuotas() Quotas {
	return Quotas{InboxesPerAccount: 64, ActiveSubscriptionsPerInbox: 64}
}

// fixture is a Store over the shared database, for an Identity no other test uses, so tests do not see each
// other's inboxes.
type fixture struct {
	*Store
	db        *sql.DB
	identity  model.Identity
	sessionID string
}

func newFixture(t *testing.T, quotas Quotas) fixture {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return fixtureForDatabase(t, db, quotas)
}

func newIsolatedFixture(t *testing.T, quotas Quotas) fixture {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	return fixtureForDatabase(t, db, quotas)
}

func fixtureForDatabase(t *testing.T, db *sql.DB, quotas Quotas) fixture {
	t.Helper()
	return fixture{
		Store: New(db, transaction.New(db), quotas), db: db,
		identity:  model.Identity{Name: "identity-" + uuid.NewString(), UID: uuid.NewString()},
		sessionID: uuid.NewString(),
	}
}

func (f fixture) incarnation() Owner {
	return Owner{Identity: f.identity}
}

// body is a creation following one Action request, for the fixture's one Session. Copies keep the request and
// change what they set.
func (f fixture) body(key string) sourceadapter.Subscribe {
	return sessionBody(key, f.sessionID)
}

// sessionBody is a creation for the given Session.
func sessionBody(key, sessionID string) sourceadapter.Subscribe {
	return sourceadapter.Subscribe{
		SessionID:      sessionID,
		IdempotencyKey: key,
		Source:         sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
		LifetimeDays:   7,
	}
}

func (f fixture) subscribe(t *testing.T, creation sourceadapter.Subscribe) Subscription {
	t.Helper()
	subscription, err := f.Subscribe(t.Context(), f.incarnation(), creation, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) renew(t *testing.T, id uuid.UUID, version, lifetimeDays int64) Subscription {
	t.Helper()
	subscription, err := f.Renew(t.Context(), f.incarnation(), id, version, lifetimeDays)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) cancel(t *testing.T, id uuid.UUID) Subscription {
	t.Helper()
	subscription, err := f.Cancel(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) get(t *testing.T, id uuid.UUID) Subscription {
	t.Helper()
	subscription, err := f.GetSubscription(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	return postgres.Count(t, f.db, query, args...)
}

func (f fixture) inboxID(t *testing.T, sessionID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.db.QueryRowContext(t.Context(), `SELECT id FROM inbox WHERE session_id = $1`, sessionID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
