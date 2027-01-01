package migrations

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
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

var testGitHubAccess = githubstate.AccessKey{AppID: 1, InstallationID: 2, RepositoryID: 3}

func testGitHubSource() githubmodel.Source {
	return githubmodel.Source{
		Repository: "test-owner/test-repo",
		Subject:    githubmodel.BranchSubject{Name: "test-branch"},
	}
}

func TestFreshBaselineSupportsObserverStore(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: "baseline-identity", UID: "baseline-identity-uid"}}
	id := uuid.New()
	if err := subscriptionstore.New(db, transaction.New(db)).Follow(t.Context(), id, owner,
		testGitHubSource(), testGitHubAccess,
		time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var owned int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM subscription WHERE id = $1
		AND owner_identity_name = $2 AND owner_identity_uid = $3`,
		id, owner.Identity.Name, owner.Identity.UID).Scan(&owned); err != nil || owned != 1 {
		t.Fatalf("fresh owned subscription rows = %d, error %v", owned, err)
	}
	assertApplied(t, db, 73)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal("second startup:", err)
	}
}

func TestRetireActionsSubscriptions(t *testing.T) {
	db := cloneDatabase(t)
	ctx := t.Context()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 75); err != nil {
		t.Fatal(err)
	}

	store := subscriptionstore.New(db, transaction.New(db))
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: "test-watch-owner", UID: "test-watch-uid"}}
	expires := time.Now().Add(time.Hour)
	expiredAction, activeAction, githubWatch := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{expiredAction, activeAction} {
		requestID := uuid.New()
		// Historical SubscriptionCreation: lifetime_days = 1, actions (field 4)
		// contains the 16-byte request_id. Preserve the fixture after removing the old writer.
		legacy := append([]byte{0x18, 0x01, 0x22, 0x12, 0x0a, 0x10}, requestID[:]...)
		postgres.Exec(t, db, `INSERT INTO subscription (
			id, creation_proto, source_provider, actions_after_sequence, expires_at, generation,
			owner_identity_name, owner_identity_uid
		) VALUES ($1, $2, 'actions', 0, $3, 0, $4, $5)`,
			id, legacy, expires, owner.Identity.Name, owner.Identity.UID)
	}
	if err := store.Follow(ctx, githubWatch, owner, testGitHubSource(), testGitHubAccess, expires); err != nil {
		t.Fatal(err)
	}
	// An expired GitHub row must survive too: expiry alone is not the deletion criterion.
	postgres.Exec(t, db, "UPDATE subscription SET expires_at = now() - interval '1 minute' WHERE id IN ($1, $2)", expiredAction, githubWatch)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "cannot retire unexpired Observer Actions subscriptions") {
		t.Fatalf("migration with an unexpired Actions watch: %v", err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM subscription"); got != 3 {
		t.Fatalf("subscriptions after refused migration = %d, want 3", got)
	}

	postgres.Exec(t, db, "UPDATE subscription SET expires_at = now() - interval '1 minute' WHERE id = $1", activeAction)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	assertApplied(t, db, 76)
	if got := postgres.Count(t, db, "SELECT count(*) FROM subscription WHERE source_provider = 'actions'"); got != 0 {
		t.Fatalf("Actions subscriptions after migration = %d, want 0", got)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM subscription WHERE id = $1 AND source_provider = 'github'", githubWatch); got != 1 {
		t.Fatalf("retained GitHub subscriptions = %d, want 1", got)
	}
}

func TestBaselinePreservesDeployedHistory(t *testing.T) {
	db := cloneDatabase(t)
	ctx := t.Context()
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	// A deployed database also has the earlier ledger and completed job records.
	postgres.Exec(t, db, "UPDATE notification_service_goose_version SET version_id=63 WHERE version_id=73")
	postgres.Exec(t, db, "INSERT INTO notification_service_goose_version (version_id, is_applied) SELECT version, true FROM generate_series(64,73) version")
	postgres.Exec(t, db, "INSERT INTO github_observer_background_migration (name, finished_at) VALUES ('test_job', now())")
	before := readHistory(t, db)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if after := readHistory(t, db); !slices.Equal(before, after) {
		t.Fatalf("startup changed Goose history: %v -> %v", before, after)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM github_observer_background_migration WHERE name='test_job' AND finished_at IS NOT NULL"); got != 1 {
		t.Fatalf("retained completion records = %d", got)
	}
}

func TestBaselineRejectsPreCutoverHistory(t *testing.T) {
	db := cloneDatabase(t)
	ctx := t.Context()
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Model a database stopped at 72, not a gap below later applied migrations.
	postgres.Exec(t, db, "DELETE FROM notification_service_goose_version WHERE version_id > 73")
	postgres.Exec(t, db, "UPDATE notification_service_goose_version SET version_id=72 WHERE version_id=73")
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "migration history") {
		t.Fatalf("Up error = %v", err)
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
	assertApplied(t, db, 73)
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
