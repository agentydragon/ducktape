package migrations

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/google/uuid"
)

// The re-key deletes every subscription, because the Sessions that held them never run again, and leaves the
// Session's inbox row, which still holds the lease until the claim machinery goes.
func TestSubscriptionSessionKeyDeletesSubscriptionsAndKeepsInboxes(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	migratetest.UpTo(t, db, schema, 27)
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

	migratetest.UpTo(t, db, schema, 28)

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
	migratetest.UpTo(t, db, schema, 28)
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
	migratetest.UpTo(t, db, schema, 29)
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
