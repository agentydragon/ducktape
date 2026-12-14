package migrations

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestSharedMailboxEventsUpgradeAndConcurrentAppend(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 46)
	postgres.Exec(t, db, `INSERT INTO session (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value)
		SELECT id, 'sandbox', gen_random_uuid(), '', now(), now(), 1
		FROM unnest(ARRAY['sharing-old-a','sharing-old-b','sharing-new-a','sharing-new-b',
			'sharing-payload','sharing-key','sharing-provider']) AS ids(id);
		INSERT INTO session_mailbox (session_id) SELECT session_id FROM session WHERE session_id LIKE 'sharing-%'`)

	const appendEvent = `INSERT INTO mailbox_entry
		(session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
		VALUES ($1, 1, 1, $2, $3, ARRAY[$4::text], $5)`
	for _, sub := range []string{"old-a", "old-b"} {
		postgres.Exec(t, db, appendEvent, "sharing-"+sub, "github", "historical", sub, []byte(`{"id":1}`))
		postgres.Exec(t, db, `INSERT INTO mailbox_entry (session_id, cursor, kind, message_id, sender_identity_name,
			sender_identity_uid, sender_sandbox, idempotency_key, body)
			VALUES ($1, 2, 2, gen_random_uuid(), 'sender', 'uid', 'box', 'same', 'same message')`, "sharing-"+sub)
	}
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	oldID := mailboxContentID(t, db, "sharing-old-a", 1)
	if mailboxContentID(t, db, "sharing-old-b", 1) != oldID {
		t.Fatal("equal pre-upgrade events did not converge on one content row")
	}
	messageA := mailboxContentID(t, db, "sharing-old-a", 2)
	messageB := mailboxContentID(t, db, "sharing-old-b", 2)
	if messageA == messageB {
		t.Fatal("direct messages shared content")
	}
	assertMailboxSubscriptions(t, db, "sharing-old-a", "{old-a}")
	assertMailboxSubscriptions(t, db, "sharing-old-b", "{old-b}")

	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, sub := range []string{"new-a", "new-b"} {
		go func() {
			<-start
			_, err := db.ExecContext(t.Context(), appendEvent, "sharing-"+sub, "github", "concurrent", sub, []byte("same bytes"))
			errs <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent append: %v", err)
		}
	}
	concurrentID := mailboxContentID(t, db, "sharing-new-a", 1)
	if mailboxContentID(t, db, "sharing-new-b", 1) != concurrentID {
		t.Fatal("concurrent equal events did not share content")
	}
	assertMailboxSubscriptions(t, db, "sharing-new-a", "{new-a}")
	assertMailboxSubscriptions(t, db, "sharing-new-b", "{new-b}")
	postgres.Exec(t, db, `UPDATE mailbox_entry SET subscription_ids='{extra,new-a}'
		WHERE session_id='sharing-new-a' AND cursor=1`)
	assertMailboxSubscriptions(t, db, "sharing-new-a", "{extra,new-a}")
	assertMailboxSubscriptions(t, db, "sharing-new-b", "{new-b}")
	if mailboxContentID(t, db, "sharing-new-a", 1) != concurrentID {
		t.Fatal("subscription update replaced shared content")
	}

	variants := []struct {
		session, provider, key string
		payload                []byte
	}{
		{"sharing-payload", "github", "historical", []byte(`{"id":2}`)},
		{"sharing-key", "github", "other-key", []byte(`{"id":1}`)},
		{"sharing-provider", "gitlab", "historical", []byte(`{"id":1}`)},
	}
	seen := map[string]bool{oldID: true}
	for _, variant := range variants {
		postgres.Exec(t, db, appendEvent, variant.session, variant.provider, variant.key, "sub", variant.payload)
		id := mailboxContentID(t, db, variant.session, 1)
		if seen[id] {
			t.Fatalf("distinct event tuple reused content %s", id)
		}
		seen[id] = true
	}

	postgres.Exec(t, db, "DELETE FROM session_mailbox WHERE session_id='sharing-old-a'")
	if !mailboxContentExists(t, db, oldID) || mailboxContentExists(t, db, messageA) || !mailboxContentExists(t, db, messageB) {
		t.Fatal("mailbox deletion reclaimed shared or retained private content incorrectly")
	}
	postgres.Exec(t, db, "DELETE FROM session_mailbox WHERE session_id='sharing-old-b'")
	if mailboxContentExists(t, db, oldID) {
		t.Fatal("final delivery deletion left shared event content behind")
	}
}

func mailboxContentID(t *testing.T, db *sql.DB, session string, cursor int64) string {
	t.Helper()
	var id string
	if err := db.QueryRowContext(t.Context(), `SELECT content_id::text FROM mailbox_delivery WHERE session_id=$1 AND cursor=$2`, session, cursor).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func mailboxContentExists(t *testing.T, db *sql.DB, id string) bool {
	t.Helper()
	return postgres.Count(t, db, "SELECT count(*) FROM mailbox_content WHERE content_id=$1::uuid", id) == 1
}

func assertMailboxSubscriptions(t *testing.T, db *sql.DB, session, want string) {
	t.Helper()
	var got string
	if err := db.QueryRowContext(t.Context(), "SELECT subscription_ids::text FROM mailbox_entry WHERE session_id=$1 AND kind=1", session).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("%s subscriptions = %s, want %s", session, got, want)
	}
}
