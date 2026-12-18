package rpc

import (
	"context"
	"sync"
	"testing"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// fakeGitHub authorizes every source under one access unless it fails.
type fakeGitHub struct {
	mu      sync.Mutex
	access  githubstate.AccessKey
	err     error
	sources []githubmodel.Source
}

func (g *fakeGitHub) Authorize(_ context.Context, source githubmodel.Source) (githubstate.AccessKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sources = append(g.sources, source)
	return g.access, g.err
}

func (g *fakeGitHub) failWith(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

type testServer struct {
	store         *subscriptionstore.Store
	github        *fakeGitHub
	identity      *identitypb.Identity
	notifications *Notifications
}

func newServer(t *testing.T) testServer {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	if _, err := db.ExecContext(t.Context(), `TRUNCATE subscription CASCADE`); err != nil {
		t.Fatal(err)
	}
	server := testServer{
		store:    subscriptionstore.New(db, transaction.New(db), subscriptionstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64}),
		github:   &fakeGitHub{access: githubstate.AccessKey{AppID: 11, InstallationID: 22, RepositoryID: 33}},
		identity: &identitypb.Identity{Name: "test", Uid: "test-uid"},
	}
	server.notifications = NewNotifications(Options{Store: server.store, GitHub: server.github, RequestTimeout: 30 * time.Second})
	return server
}
