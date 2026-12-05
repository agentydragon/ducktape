package migrations

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"

	"github.com/pressly/goose/v3"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, Up, &integrationDatabase))
}

func cloneDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	db.SetMaxOpenConns(4)
	return db
}

func resetSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
}

func newStore(db *sql.DB) *subscriptionstore.Store {
	return subscriptionstore.New(db, transaction.New(db), subscriptionstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64})
}

func seedSubscription(t *testing.T, db *sql.DB, sessionID string) (subscriptionstore.Owner, subscriptionstore.Subscription) {
	t.Helper()
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: "baseline-identity", UID: "baseline-identity-uid"}}
	subscription, err := newStore(db).Subscribe(t.Context(), owner, sourceadapter.Subscribe{
		SessionID: sessionID, IdempotencyKey: "adoption-subscription",
		Source: sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}), LifetimeDays: 7,
	}, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal("seed subscription:", err)
	}
	return owner, subscription
}

func TestFreshBaselineSupportsNotificationStore(t *testing.T) {
	db := cloneDatabase(t)
	owner, subscription := seedSubscription(t, db, "fresh-session")
	var owned int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM subscription WHERE id = $1 AND session_id = $2 AND owner_identity_name = $3 AND owner_identity_uid = $4`,
		subscription.ID, subscription.SessionID, owner.Identity.Name, owner.Identity.UID).Scan(&owned); err != nil || owned != 1 {
		t.Fatalf("fresh owned subscription rows = %d, error %v", owned, err)
	}
	assertApplied(t, db, 15)
	if err := applyBaseline(t.Context(), db); err != nil {
		t.Fatal("previous binary baseline provider on expanded schema:", err)
	}
}

func TestBaselineRejectsUnknownObjectsOnFreshHistory(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE retained_user_data (id int)`); err != nil {
		t.Fatal(err)
	}
	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "unrecognized objects") {
		t.Fatalf("Up error = %v", err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM retained_user_data`).Scan(&count); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentUpSerializesFreshBaseline(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	start := make(chan struct{})
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errors <- Up(t.Context(), db) }()
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertApplied(t, db, 13)
}

type gooseRow struct {
	id      int64
	version int64
	applied bool
	stamp   time.Time
}

func readHistory(t *testing.T, db *sql.DB) []gooseRow {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT id, version_id, is_applied, tstamp FROM notification_service_goose_version ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []gooseRow
	for rows.Next() {
		var row gooseRow
		if err := rows.Scan(&row.id, &row.version, &row.applied, &row.stamp); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func assertApplied(t *testing.T, db *sql.DB, version int64) {
	t.Helper()
	for _, row := range readHistory(t, db) {
		if row.version == version && row.applied {
			return
		}
	}
	t.Fatalf("Goose version %d is not applied", version)
}

// applyBaseline isolates the current baseline's adoption guard from later additive migrations.
func applyBaseline(ctx context.Context, db *sql.DB) error {
	script, err := scripts.ReadFile("notifications/00013_baseline.sql")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, fstest.MapFS{"00013_baseline.sql": &fstest.MapFile{Data: script}},
		goose.WithTableName("notification_service_goose_version"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}
