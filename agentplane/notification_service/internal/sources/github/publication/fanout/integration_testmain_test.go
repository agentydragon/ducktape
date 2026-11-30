package fanout

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var fanoutIntegrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, migrations.Up, &fanoutIntegrationDatabase))
}

func defaultQuotas() subscriptionstore.Quotas {
	return subscriptionstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64}
}

// fixture is a public Store over the integration database. Each test uses a unique Identity. newFixture gives
// a test a database of its own; newSharedFixture gives several fixtures the same one.
type fixture struct {
	*subscriptionstore.Store
	db          *sql.DB
	databaseURL string
	runner      *transaction.Runner
	identity    model.Identity
	sessionID   string
}

func newFixture(t *testing.T, quotas subscriptionstore.Quotas) fixture {
	t.Helper()
	databaseURL := fanoutIntegrationDatabase.Clone(t)
	db := postgres.Open(t, databaseURL)
	return fixtureForDatabase(t, db, databaseURL, quotas)
}

func newSharedFixture(t *testing.T, quotas subscriptionstore.Quotas) fixture {
	t.Helper()
	db := postgres.Open(t, fanoutIntegrationDatabase.URL)
	return fixtureForDatabase(t, db, fanoutIntegrationDatabase.URL, quotas)
}

func fixtureForDatabase(t *testing.T, db *sql.DB, databaseURL string, quotas subscriptionstore.Quotas) fixture {
	t.Helper()
	runner := transaction.New(db)
	return fixture{
		Store: subscriptionstore.New(db, runner, quotas), db: db, databaseURL: databaseURL, runner: runner,
		identity:  model.Identity{Name: "identity-" + uuid.NewString(), UID: uuid.NewString()},
		sessionID: uuid.NewString(),
	}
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

func (f fixture) transaction(ctx context.Context, run func(transaction.Tx) error) error {
	return f.runner.Run(ctx, run)
}

func (f fixture) incarnation() subscriptionstore.Owner {
	return subscriptionstore.Owner{Identity: f.identity}
}

func (f fixture) body(key string) sourceadapter.Subscribe {
	body := sourceadapter.Subscribe{
		SessionID:      f.sessionID,
		IdempotencyKey: key,
		Source:         sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
		LifetimeDays:   7,
	}
	return body
}

func (f fixture) subscribe(t *testing.T, creation sourceadapter.Subscribe) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := f.Store.Subscribe(t.Context(), f.incarnation(), creation, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) renew(t *testing.T, id uuid.UUID, version, lifetimeDays int64) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := f.Renew(t.Context(), f.incarnation(), id, version, lifetimeDays)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) cancel(t *testing.T, id uuid.UUID) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := f.Cancel(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) get(t *testing.T, id uuid.UUID) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := f.GetSubscription(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func requireEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func ptr[T any](value T) *T { return &value }
