package dispatcher

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
)

func TestMain(m *testing.M) { os.Exit(policyservice.RunTests(m.Run)) }
