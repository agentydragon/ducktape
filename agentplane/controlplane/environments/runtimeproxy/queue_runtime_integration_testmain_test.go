package runtimeproxy

import (
	"os"
	"testing"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int {
		return policyservice.RunTests(func() int {
			return postgres.RunIntegrationTests(func() int {
				return kubeapiserver.Run(m, useAPIServer)
			}, migrations.Up, &integrationDatabase)
		})
	}))
}
