package runtimeproxy

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
)

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int { return kubeapiserver.Run(m, useAPIServer) }))
}
