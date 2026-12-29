package sessionstore

import (
	"context"
	"os"
	"testing"
	"time"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

var (
	integrationDatabase *postgres.Database
	integrationMetrics  *sdkmetric.ManualReader
)

func TestMain(m *testing.M) {
	integrationMetrics = sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(integrationMetrics))
	otel.SetMeterProvider(provider)
	code := postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase)
	if err := provider.Shutdown(context.Background()); err != nil {
		panic(err)
	}
	os.Exit(code)
}

// testSettings gives a test Store a deployment's provider timing.
func testSettings() *samplersettings.Settings {
	return &samplersettings.Settings{Settings: testsupport.WithTimeouts(&samplerconfig.Settings{})}
}

func newTestStoreWithDSN(t testing.TB) (*Store, string) {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	store := New(db, 30*time.Second, testSettings())
	store.contextSourceWrites = true
	return store, dsn
}

func newTestStore(t testing.TB) *Store {
	t.Helper()
	store, _ := newTestStoreWithDSN(t)
	return store
}

func claim(t *testing.T, store *Store, session *Session) Owner {
	t.Helper()
	owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func claimedSession(t *testing.T) (*Store, *Session, Owner) {
	t.Helper()
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	return store, session, claim(t, store, session)
}

func expireLease(t *testing.T, store *Store, session *Session) {
	t.Helper()
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_conversation SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, session.ConversationID); err != nil {
		t.Fatal(err)
	}
}
