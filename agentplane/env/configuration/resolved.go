package configuration

import (
	"crypto/x509"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/session"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"go.uber.org/zap/zapcore"
)

// Resolved is the Runtime's configuration composed from the configuration file, the launch file and the
// Runtime's own environment.
type Resolved struct {
	LogLevel                    zapcore.Level
	Control                     *envconfig.EnvironmentRuntimeControl
	ModelConfigTarget           *string
	StateDir, RuntimeDir        string
	SessionReconcileConcurrency int
	Launch                      *envconfig.Launch
	// HarnessStoreUID is the HarnessStore Volume UID beside the launch file; empty without one.
	HarnessStoreUID string
	// PlatformInstructions are the configured instructions, trimmed.
	PlatformInstructions             string
	HarnessEnvironment               map[string]string
	Claude, Codex                    *harness.LaunchConfig
	SystemdLauncher                  *supervision.SystemdLauncher
	Supervision                      string
	ExecutionBackend                 *backend.Config
	CodexAppServerReadiness          codexappserver.Readiness
	CodexTurnDiffNotifications       bool
	CodexConfig                      map[string]any
	WorkspaceRoot, InitializationCwd string
	DebugCheckpoint                  *session.DebugCheckpointConfig
}

func ValidateControlIdentity(control *envconfig.EnvironmentRuntimeControl, sandbox *envconfig.Sandbox) error {
	security := environmentruntimetransport.SecurityFromConfig(control.GetSecurity())
	if err := security.Validate(); err != nil {
		return fmt.Errorf("Environment Runtime control security: %w", err)
	}
	if security.Mode == environmentruntimetransport.Insecure {
		return nil
	}
	if security.TLS.WorkloadAPISocket != "" {
		// Runtime owns the bounded Workload API source and validates the local
		// identity after opening that shared source during composition.
		return nil
	}
	identity, err := security.TLS.LocalIdentity(x509.ExtKeyUsageServerAuth)
	if err != nil {
		return fmt.Errorf("Environment Runtime control certificate: %w", err)
	}
	workload, err := workloadid.Parse(identity)
	if err != nil {
		return fmt.Errorf("Environment Runtime control certificate: %w", err)
	}
	// The Sandbox's WorkloadCredential takes its name; the credential ID tells incarnations apart.
	if workload.Namespace != sandbox.GetNamespace() || workload.Name != sandbox.GetName() {
		return errors.New("Environment Runtime control certificate does not name the configured Sandbox namespace and name")
	}
	return nil
}
