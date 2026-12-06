package runtimeproxy

import (
	"os"
	"testing"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
)

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int {
		return policyservice.RunTests(func() int { return kubeapiserver.Run(m, useAPIServer) })
	}))
}
