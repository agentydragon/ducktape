package migrations

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func cloneDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	db.SetMaxOpenConns(4)
	return db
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
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	owner, subscription := seedSubscription(t, db, "fresh-session")
	var owned int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM subscription WHERE id = $1 AND session_id = $2 AND owner_identity_name = $3 AND owner_identity_uid = $4`,
		subscription.ID, subscription.SessionID, owner.Identity.Name, owner.Identity.UID).Scan(&owned); err != nil || owned != 1 {
		t.Fatalf("fresh owned subscription rows = %d, error %v", owned, err)
	}
	assertApplied(t, db, 36)
	assertApplied(t, db, 38)
	assertApplied(t, db, 39)
	assertApplied(t, db, 40)
	if err := migratetest.Through(t, schema, 36).Up(t.Context(), db); err != nil {
		t.Fatal("startup of older binary:", err)
	}
	if err := Up(t.Context(), db); err != nil {
		t.Fatal("second startup:", err)
	}
}

func TestBaselineRejectsUnknownObjectsOnFreshHistory(t *testing.T) {
	db := cloneDatabase(t)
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
	assertApplied(t, db, 36)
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

func version35Database(t *testing.T) *sql.DB {
	t.Helper()
	db := cloneDatabase(t)
	// Reconstruct the predecessor from the baseline alone, without later migrations or ledger entries.
	migratetest.UpTo(t, db, schema, 36)
	postgres.Exec(t, db, `DROP TABLE github_branch_subscription_checkpoint, github_branch_observation;
		DROP SEQUENCE github_branch_observation_version;
		UPDATE notification_service_goose_version SET version_id=35 WHERE version_id=36`)
	return db
}

func TestBaselineRejectsIncompleteVersion35(t *testing.T) {
	db := version35Database(t)
	_, subscription := seedSubscription(t, db, "existing-session")
	postgres.Exec(t, db, `DROP INDEX ix_github_delivery_match_event_fanout`)
	before := readHistory(t, db)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "Incomplete Notifications v35 schema") {
		t.Fatalf("Up error = %v", err)
	}
	if after := readHistory(t, db); !slices.Equal(before, after) {
		t.Fatalf("Goose history changed from %v to %v", before, after)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM subscription WHERE id = $1`, subscription.ID) != 1 {
		t.Fatal("lost existing subscription")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE relnamespace = current_schema()::regnamespace
		AND relname IN ('github_branch_subscription_checkpoint', 'github_branch_observation', 'github_branch_observation_version')`) != 0 {
		t.Fatal("branch observation objects created on incomplete schema")
	}
}

func TestBaselineAddsBranchObservationsToVersion35(t *testing.T) {
	db := version35Database(t)
	_, subscription := seedSubscription(t, db, "existing-session")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertApplied(t, db, 35)
	assertApplied(t, db, 36)
	assertApplied(t, db, 37)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_index
		WHERE indexrelid = 'ix_github_delivery_payload_expiry'::regclass AND indisvalid AND indisready`) != 1 {
		t.Fatal("payload expiry index is not usable after upgrade")
	}
	postgres.Exec(t, db, `INSERT INTO github_branch_subscription_checkpoint(subscription_id,version)
		VALUES ($1,nextval('github_branch_observation_version'))`, subscription.ID)
	if postgres.Count(t, db, `SELECT count(*) FROM github_branch_observation`) != 0 {
		t.Fatal("unexpected observation after upgrade")
	}
}
