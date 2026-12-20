package migrations

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func insertActionsSubscription(t *testing.T, db *sql.DB, id uuid.UUID, sessionID string) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO subscription
		(id, idempotency_key, version, cancelled, expires_at, generation, actions_after_sequence,
		 creation_proto, source_provider, session_id, owner_identity_name, owner_identity_uid)
		VALUES ($1, $2, 1, false, now() + interval '1 day', 0, 0, 'fixture', 'actions', $3, 'owner', 'uid')`,
		id, id.String(), sessionID)
	postgres.Exec(t, db, `INSERT INTO github_subscription_observation (subscription_id, event, sequence)
		VALUES ($1, 'check_run', 1)`, id)
	postgres.Exec(t, db, `INSERT INTO github_branch_subscription_checkpoint (subscription_id, version)
		VALUES ($1, 1)`, id)
}

func TestLegacySubscriptionDeletionKeepsDispatcherWatches(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 50)
	legacy, dispatcher := uuid.New(), uuid.New()
	insertActionsSubscription(t, db, legacy, "legacy-session")
	insertActionsSubscription(t, db, dispatcher, "dispatcher:"+dispatcher.String())

	migratetest.UpTo(t, db, schema, 51)

	for table, column := range map[string]string{
		"subscription":                          "id",
		"github_subscription_observation":       "subscription_id",
		"github_branch_subscription_checkpoint": "subscription_id",
	} {
		total := postgres.Count(t, db, `SELECT count(*) FROM `+table)
		kept := postgres.Count(t, db, `SELECT count(*) FROM `+table+` WHERE `+column+` = $1`, dispatcher)
		if total != 1 || kept != 1 {
			t.Fatalf("%s rows after migration = %d, Dispatcher rows = %d; want only the Dispatcher watch's row", table, total, kept)
		}
	}
}
