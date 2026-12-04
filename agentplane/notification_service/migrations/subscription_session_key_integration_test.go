package migrations

import (
	"context"
	"database/sql"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
)

// applyUpTo applies every migration whose name sorts before the exclusive bound, so a test can
// exercise one migration against the schema its predecessor left.
func applyUpTo(ctx context.Context, t *testing.T, db *sql.DB, exclusiveBound string) {
	t.Helper()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, previousMigrations(t, exclusiveBound),
		goose.WithTableName("notification_service_goose_version"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal("create migration provider:", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("apply migrations before %s: %v", exclusiveBound, err)
	}
}

// previousMigrations are the migration files whose names sort below the exclusive bound, so a provider
// can stop at the schema one migration left behind.
func previousMigrations(t *testing.T, exclusiveBound string) fstest.MapFS {
	t.Helper()
	files, err := scripts.ReadDir("notifications")
	if err != nil {
		t.Fatal("read notification migrations:", err)
	}
	previous := fstest.MapFS{}
	for _, file := range files {
		if file.Name() >= exclusiveBound {
			continue
		}
		data, err := scripts.ReadFile("notifications/" + file.Name())
		if err != nil {
			t.Fatal("read notification migration", file.Name(), ":", err)
		}
		previous[file.Name()] = &fstest.MapFile{Data: data}
	}
	return previous
}

// The re-key deletes every subscription, because the Sessions that held them never run again, and leaves the
// Session's inbox row, which still holds the lease until the claim machinery goes.
func TestSubscriptionSessionKeyDeletesSubscriptionsAndKeepsInboxes(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	applyUpTo(t.Context(), t, db, "00028_")
	inboxID := uuid.New()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO inbox (id, session_id, last_cursor, acknowledged, covered, expired_through,
		retired, updated_at, next_attempt, claim_until, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'rekeyed-session', 0, 0, 0, 0, false, now(), now(), now(), 'test-identity', 'test-identity-uid')`, inboxID); err != nil {
		t.Fatal("seed inbox:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, inbox_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence)
		VALUES ($1, $2, 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0)`, uuid.New(), inboxID); err != nil {
		t.Fatal("seed subscription:", err)
	}

	applyUpTo(t.Context(), t, db, "00029_")

	var subscriptions, inboxes int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM subscription), (SELECT count(*) FROM inbox WHERE id = $1)`,
		inboxID).Scan(&subscriptions, &inboxes); err != nil {
		t.Fatal(err)
	}
	if subscriptions != 0 || inboxes != 1 {
		t.Fatalf("after the re-key: %d subscriptions, %d inboxes; want 0 and 1", subscriptions, inboxes)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence)
		VALUES ($1, 'rekeyed-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0)`, uuid.New()); err != nil {
		t.Fatal("a subscription keyed by Session ID is refused:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence)
		VALUES ($1, 'no-such-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0)`, uuid.New()); err == nil {
		t.Fatal("a subscription for a Session without an inbox was accepted")
	}
}

func TestSubscriptionOwnerAndLeaseMigrationBackfillsTheOwnerAndDropsTheInboxReference(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	applyUpTo(t.Context(), t, db, "00029_")
	if _, err := db.ExecContext(t.Context(), `INSERT INTO inbox (id, session_id, last_cursor, acknowledged, covered, expired_through,
		retired, updated_at, next_attempt, claim_until, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'owned-session', 0, 0, 0, 0, false, now(), now(), now(), 'test-identity', 'test-identity-uid')`, uuid.New()); err != nil {
		t.Fatal("seed inbox:", err)
	}
	id := uuid.New()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence)
		VALUES ($1, 'owned-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0)`, id); err != nil {
		t.Fatal("seed subscription:", err)
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatal("apply the owner and lease migration:", err)
	}

	var name, uid string
	if err := db.QueryRowContext(t.Context(), `SELECT owner_identity_name, owner_identity_uid FROM subscription WHERE id = $1`, id).Scan(&name, &uid); err != nil {
		t.Fatal(err)
	}
	if name != "test-identity" || uid != "test-identity-uid" {
		t.Fatalf("backfilled owner = %q, %q; want the inbox's", name, uid)
	}
	// The Session no longer needs an inbox row.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'no-inbox-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0, 'test-identity', 'test-identity-uid')`, uuid.New()); err != nil {
		t.Fatal("a subscription for a Session without an inbox is refused:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'unowned-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0, '', '')`, uuid.New()); err == nil {
		t.Fatal("a subscription without an owner Identity was accepted")
	}
}

// The old inbox tables hold nothing the service reads. The migration drops them with whatever rows they still
// hold, and the subscription's own tables survive.
func TestDropInboxTablesDiscardsLeftoverRows(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	applyUpTo(t.Context(), t, db, "00030_")
	inboxID := uuid.New()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO inbox (id, session_id, last_cursor, acknowledged, covered, expired_through,
		retired, updated_at, next_attempt, claim_until, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'leftover-session', 1, 0, 0, 0, false, now(), now(), now(), 'test-identity', 'test-identity-uid')`, inboxID); err != nil {
		t.Fatal("seed inbox:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO entry (inbox_id, cursor, created_at, identity_provider, actions_request_id, actions_sequence)
		VALUES ($1, 1, now(), 'actions', $2, 1)`, inboxID, uuid.New()); err != nil {
		t.Fatal("seed entry:", err)
	}
	subscription := uuid.New()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO subscription (id, session_id, idempotency_key, version, cancelled, expires_at,
		generation, creation_proto, source_provider, actions_after_sequence, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'leftover-session', 'key', 1, false, now() + interval '7 days', 0, '\\x'::bytea, 'actions', 0, 'test-identity', 'test-identity-uid')`, subscription); err != nil {
		t.Fatal("seed subscription:", err)
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatal("drop the inbox tables:", err)
	}

	var remaining, subscriptions int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema()
		AND tablename IN ('inbox', 'entry', 'message', 'notice', 'subscription_match')`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM subscription WHERE id = $1`, subscription).Scan(&subscriptions); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 || subscriptions != 1 {
		t.Fatalf("after the drop: %d inbox tables remain, %d subscriptions; want 0 and 1", remaining, subscriptions)
	}
}
