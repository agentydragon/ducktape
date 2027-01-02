package migrations

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/sourcecodec"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestBaselineRejectsUnknownObjectsInFreshDatabase(t *testing.T) {
	db := openMigrationDatabase(t)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE unrecognized_data (value text); INSERT INTO unrecognized_data VALUES ('keep')`); err != nil {
		t.Fatal(err)
	}
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("baseline accepted an unrecognized database")
	}
	var value string
	if err := db.QueryRowContext(t.Context(), `SELECT value FROM unrecognized_data`).Scan(&value); err != nil || value != "keep" {
		t.Fatalf("unrecognized data changed: %q, %v", value, err)
	}
}

func TestBaselineRejectsSchemaWithoutHistory(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM "+gooseTable+" WHERE version_id>0"); err != nil {
		t.Fatal(err)
	}
	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "unrecognized objects") {
		t.Fatalf("history-less schema error = %v", err)
	}
}

func openMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func TestBackfillSessionInterests(t *testing.T) {
	const inbox = "test-inbox"
	const target = "3deecbd8-908a-411a-a624-21e6a36a3db4"
	const statusChanged = notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED
	const turnEnded = notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_ENDED
	for _, tc := range []struct {
		name, provider string
		source         *notificationspb.Source
		want           []notificationspb.SessionEventName
		cancelled      bool
	}{
		{"legacy", "sessions", sessionSource(target), []notificationspb.SessionEventName{statusChanged}, false},
		{"cancelled", "sessions", sessionSource(target), []notificationspb.SessionEventName{statusChanged}, true},
		{"explicit", "sessions", sessionSource(target, turnEnded), []notificationspb.SessionEventName{turnEnded}, false},
		{"other provider", "actions", &notificationspb.Source{Provider: &notificationspb.Source_Actions{
			Actions: &notificationspb.ActionsSource{RequestId: target},
		}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openMigrationDatabase(t)
			provider, err := Provider(db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := provider.UpTo(ctx, 95); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO session_record (session_id, environment_uid, spec, created_at, updated_at, state_value)
				VALUES ($1, gen_random_uuid(), '', now(), now(), 1),
				       ($2, gen_random_uuid(), '', now(), now(), 1)`, inbox, target); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `
				INSERT INTO session_mailbox (session_id) VALUES ($1) ON CONFLICT DO NOTHING`, inbox); err != nil {
				t.Fatal(err)
			}
			wire, err := proto.Marshal(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			var id, expiresAt string
			err = db.QueryRowContext(ctx, `
				INSERT INTO mailbox_subscription (session_id, provider, provider_spiffe_id, source_spec, expires_at, cancelled_at, creation_key, lifetime_days)
				VALUES ($1, $2, 'test-provider', $3, now() + interval '1 day',
				        CASE WHEN $4::bool THEN now() END, $5, 1)
				RETURNING subscription_id::text, expires_at::text`, inbox, tc.provider, wire, tc.cancelled, tc.name).Scan(&id, &expiresAt)
			if err != nil {
				t.Fatal(err)
			}
			if tc.provider == "sessions" {
				if _, err := db.ExecContext(ctx, `
					INSERT INTO session_subscription (subscription_id, watched_session_id, observed_version, observed_status)
					VALUES ($1, $2, 23, 'test-checkpoint')`, id, target); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := provider.UpTo(ctx, 96); err != nil {
				t.Fatal(err)
			}
			var stored []byte
			var gotExpiry, creationKey string
			var cancelled bool
			if err := db.QueryRowContext(ctx, `
				SELECT source_spec, expires_at::text, creation_key, cancelled_at IS NOT NULL
				FROM mailbox_subscription WHERE subscription_id = $1`, id).Scan(&stored, &gotExpiry, &creationKey, &cancelled); err != nil {
				t.Fatal(err)
			}
			if gotExpiry != expiresAt || creationKey != tc.name || cancelled != tc.cancelled {
				t.Fatalf("subscription metadata changed: expiry %s, key %q, cancelled %t", gotExpiry, creationKey, cancelled)
			}
			if tc.provider != "sessions" {
				if !bytes.Equal(wire, stored) {
					t.Fatal("other provider's source changed")
				}
				return
			}
			_, canonical, err := sourcecodec.Canonical(sessionSource(target, tc.want...))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(stored, canonical) {
				t.Fatalf("stored source bytes %x do not match canonical bytes %x", stored, canonical)
			}
			var version int64
			var checkpoint string
			err = db.QueryRowContext(ctx, `
				SELECT observed_version, convert_from(observed_status, 'UTF8')
				FROM session_subscription WHERE subscription_id = $1`, id).Scan(&version, &checkpoint)
			if err != nil || version != 23 || checkpoint != "test-checkpoint" {
				t.Fatalf("checkpoint changed: %d %q: %v", version, checkpoint, err)
			}
		})
	}
}

func sessionSource(id string, events ...notificationspb.SessionEventName) *notificationspb.Source {
	return &notificationspb.Source{Provider: &notificationspb.Source_Session{
		Session: &notificationspb.SessionSource{SessionId: id, Events: events},
	}}
}
