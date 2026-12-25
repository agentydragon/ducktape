package dispatcher

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/servicetest"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(servicetest.RunTests(func() int {
		return policyservice.RunTests(func() int { return postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase) })
	}))
}
