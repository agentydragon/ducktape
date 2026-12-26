package state_test

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

const (
	testFreshness      = 10 * time.Minute
	testRepositoryName = "test-owner/test-repo"
	forkName           = "test-fork-owner/test-repo"
)

var commitA = strings.Repeat("a", 40)

// Each fixture has a cloned PostgreSQL database and only GitHub source rows:
// no subscription, destination, or dependency on the subscription store.
type fixture struct {
	db                            *sql.DB
	state                         *githubstate.State
	app, installation, repository int64
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	g := fixture{db: db, state: githubstate.New(db, transaction.New(db), testFreshness, protosettings.Backoff{Initial: 5 * time.Second, Max: 5 * time.Second, Multiplier: 1, MaxAttempts: 1}, publication.Adapter{}), app: 1, installation: 2, repository: 3}
	if err := g.state.Grant(t.Context(), g.access(), testRepositoryName); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g fixture) access() githubstate.AccessKey {
	return githubstate.AccessKey{AppID: g.app, InstallationID: g.installation, RepositoryID: g.repository}
}

func (g fixture) subject(t *testing.T, number int64) githubstate.SubjectKey {
	t.Helper()
	key := githubstate.SubjectKey{RepositoryID: g.repository, Kind: "pull_request", Key: fmt.Sprint(number)}
	postgres.Exec(t, g.db, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		VALUES ($1, $2, $3, 0) ON CONFLICT DO NOTHING`, key.RepositoryID, key.Kind, key.Key)
	return key
}

func (g fixture) status(t *testing.T, subject githubstate.SubjectKey) githubstate.Status {
	t.Helper()
	status, err := githubstate.LoadStatus(t.Context(), sqlcdb.New(g.db), g.app, g.installation, subject)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func (g fixture) fork(offset int64) githubmodel.Repository {
	return githubmodel.Repository{ID: g.repository + offset, Name: forkName}
}

func (g fixture) invalidateInstallation(t *testing.T) {
	t.Helper()
	payload := []byte(`{"action":"suspend"}`)
	digest := sha256.Sum256(append([]byte("installation\x00"), payload...))
	err := transaction.New(g.db).Run(t.Context(), func(tx transaction.Tx) error {
		created, err := githubstate.ReceiveTx(t.Context(), tx, githubstate.Ingest{
			AppID: g.app, InstallationID: g.installation, DeliveryID: uuid.New(),
			Event: "installation", Digest: digest[:], Payload: payload,
		})
		if err == nil && !created {
			return errors.New("installation invalidation reused a delivery")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func requireDeferredAcquire(t *testing.T, g fixture, key githubstate.RefreshKey) *githubstate.RefreshDeferredError {
	t.Helper()
	lease, err := g.state.Acquire(t.Context(), key)
	if lease != nil {
		t.Fatalf("got lease %+v, want it deferred", lease)
	}
	return statetest.RequireDeferred(t, err)
}
