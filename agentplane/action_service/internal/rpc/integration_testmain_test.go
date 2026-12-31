package rpc

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/actionfixture"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return postgres.RunIntegrationTests(func() int {
			return actionfixture.RunTests(func() int { return kubeapiserver.Run(m, useAPIServer) })
		}, migrations.Up, &integrationDatabase)
	}))
}
