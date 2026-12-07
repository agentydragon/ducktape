package subscriptionstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestSubscriptionCreationUsesTypedStorageAndEnforcesConstraints(t *testing.T) {
	g := newIsolatedFixture(t, defaultQuotas())
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM subscription`); got != 0 {
		t.Fatalf("fresh database has %d subscriptions, want none", got)
	}

	creation := g.body("typed-creation-final-schema")
	subscription := g.subscribe(t, creation)
	var protoBytes []byte
	var provider string
	if err := g.db.QueryRowContext(t.Context(), `SELECT creation_proto, source_provider FROM subscription WHERE id = $1`, subscription.ID).
		Scan(&protoBytes, &provider); err != nil {
		t.Fatal(err)
	}
	if len(protoBytes) == 0 || provider != "actions" {
		t.Fatalf("stored typed subscription creation has %d protobuf bytes and provider %q", len(protoBytes), provider)
	}
	stored, err := g.GetSubscription(t.Context(), g.incarnation(), subscription.ID)
	if err != nil || stored.ID != subscription.ID || !sourceadapter.SourcesEqual(stored.Source, creation.Source) {
		t.Fatalf("typed-only read = %+v, %v; want original subscription source %+v", stored, err, creation.Source)
	}
	if replay, err := g.Subscribe(t.Context(), g.incarnation(), creation, sourceadapter.ActionsAuthorization{}); err != nil || replay.ID != subscription.ID {
		t.Fatalf("idempotent replay = %+v, %v; want %s", replay, err, subscription.ID)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM subscription WHERE session_id = $1`, subscription.SessionID); got != 1 {
		t.Fatalf("rows after replay = %d, want one", got)
	}
	for _, assignment := range []string{"source_provider = 'unknown'", "creation_proto = NULL", "source_provider = NULL", "actions_after_sequence = NULL"} {
		t.Run(assignment, func(t *testing.T) {
			_, err := g.db.ExecContext(t.Context(), "UPDATE subscription SET "+assignment+" WHERE id = $1", subscription.ID)
			postgres.RequireIntegrityViolation(t, err)
		})
	}
}
