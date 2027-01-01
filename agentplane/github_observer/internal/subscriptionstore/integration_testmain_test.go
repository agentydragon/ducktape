package subscriptionstore

import (
	"database/sql"
	"os"
	"testing"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, migrations.Up, &integrationDatabase))
}

// fixture is a Store over the shared database, for an Identity no other test uses.
type fixture struct {
	*Store
	db       *sql.DB
	identity model.Identity
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	return fixtureForDatabase(postgres.Open(t, integrationDatabase.URL))
}

func newIsolatedFixture(t *testing.T) fixture {
	t.Helper()
	return fixtureForDatabase(postgres.Open(t, integrationDatabase.Clone(t)))
}

func fixtureForDatabase(db *sql.DB) fixture {
	return fixture{
		Store: New(db, transaction.New(db)), db: db,
		identity: model.Identity{Name: "identity-" + uuid.NewString(), UID: uuid.NewString()},
	}
}

func (f fixture) owner() Owner {
	return Owner{Identity: f.identity}
}

var testAccess = githubstate.AccessKey{AppID: 1, InstallationID: 2, RepositoryID: 3}

func testSource() githubmodel.Source {
	return githubmodel.Source{
		Repository: "test-owner/test-repo",
		Subject:    githubmodel.BranchSubject{Name: "test-" + uuid.NewString()},
	}
}

// follow binds a new Dispatcher watch of the source with a week's lease.
func (f fixture) follow(t *testing.T, source githubmodel.Source) Subscription {
	t.Helper()
	id := uuid.New()
	if err := f.Follow(t.Context(), id, f.owner(), source, testAccess, time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	return f.get(t, id)
}

func (f fixture) get(t *testing.T, id uuid.UUID) Subscription {
	t.Helper()
	subscription, err := f.ProviderSubscription(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if subscription == nil {
		t.Fatalf("watch %s has no stored status", id)
	}
	return *subscription
}

// expire ends the watch's lease, as a Dispatcher that stops refreshing it does.
func (f fixture) expire(t *testing.T, id uuid.UUID) {
	t.Helper()
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, id)
}
