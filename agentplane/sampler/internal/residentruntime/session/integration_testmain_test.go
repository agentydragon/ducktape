package session

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase))
}

func admitProviderCommand(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, sessionID, commandID string, compact bool) {
	t.Helper()
	if compact {
		if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}}}, peertls.SessionsURI, nil); err != nil {
			t.Fatal(err)
		}
	} else {
		storetest.AdmitInput(t, store, sessionID, commandID, "provider retry fixture")
	}
	command, err := store.NextCommand(t.Context(), owner, sessionID)
	if err != nil || command == nil || command.ID != commandID {
		t.Fatalf("next provider command=%v err=%v", command, err)
	}
	if _, err := store.PrepareSamplingContext(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
}

func advanceFixture(t *testing.T, runtime *Driver, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session) (sessionstore.TurnResult, error) {
	t.Helper()
	state, err := runtime.store.ReadAdvance(t.Context(), owner, session.ID, live != nil)
	if err != nil {
		return "", err
	}
	if len(state.Interrupts) != 0 {
		t.Fatalf("unexpected interrupt before fixture advance: %v", state.Interrupts)
	}
	return runtime.advance(t.Context(), owner, live, session, state)
}
