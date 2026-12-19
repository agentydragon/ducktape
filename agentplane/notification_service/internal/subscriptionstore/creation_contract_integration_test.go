package subscriptionstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestSubscriptionCreationUsesTypedStorageAndEnforcesConstraints(t *testing.T) {
	g := newIsolatedFixture(t)
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM subscription`); got != 0 {
		t.Fatalf("fresh database has %d subscriptions, want none", got)
	}

	source := actionsSource()
	subscription := g.follow(t, source)
	var protoBytes []byte
	var provider string
	if err := g.db.QueryRowContext(t.Context(), `SELECT creation_proto, source_provider FROM subscription WHERE id = $1`, subscription.ID).
		Scan(&protoBytes, &provider); err != nil {
		t.Fatal(err)
	}
	if len(protoBytes) == 0 || provider != "actions" {
		t.Fatalf("stored typed subscription creation has %d protobuf bytes and provider %q", len(protoBytes), provider)
	}
	if !sourceadapter.SourcesEqual(subscription.Source, source) {
		t.Fatalf("typed-only read = %+v; want original subscription source %+v", subscription, source)
	}
	for _, assignment := range []string{"source_provider = 'unknown'", "creation_proto = NULL", "source_provider = NULL", "actions_after_sequence = NULL"} {
		t.Run(assignment, func(t *testing.T) {
			postgres.RejectWrite(t, g.db, "UPDATE subscription SET "+assignment+" WHERE id = $1", subscription.ID)
		})
	}
}
