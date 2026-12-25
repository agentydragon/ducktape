package state_test

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, migrations.Up, &integrationDatabase))
}
