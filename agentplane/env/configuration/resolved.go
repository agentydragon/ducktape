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
	StateDir                    string
	SessionReconcileConcurrency int
	Launch                      *envconfig.Launch
	// HarnessStoreUID is the optional HarnessStore Volume UID in the binary launch file.
	HarnessStoreUID string
	// PlatformInstructions are the configured instructions, trimmed.
	PlatformInstructions       string
	HarnessEnvironment         map[string]string
	Claude, Codex              *harness.LaunchConfig
	SystemdLauncher            *supervision.SystemdLauncher
	Supervision                string
	ExecutionBackend           *backend.Config
	CodexAppServerReadiness    codexappserver.Readiness
	CodexTurnDiffNotifications bool
	CodexConfig                map[string]any
	WorkspaceRoot              string
	DebugCheckpoint            *session.DebugCheckpointConfig
}

func ValidateControlIdentity(control *envconfig.EnvironmentRuntimeControl, environment *envconfig.Sandbox) error {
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
	return ValidateControlURI(environment, identity)
}

// ValidateControlURI binds both file-based and Workload API identities to the
// launch. Old launch files pinned only the registration's namespace and name.
func ValidateControlURI(environment *envconfig.Sandbox, identity string) error {
	workload, err := workloadid.Parse(identity)
	if err != nil {
		return fmt.Errorf("Environment Runtime control certificate: %w", err)
	}
	pin, legacy := environment.GetControlUri(), environment.GetNamespace()
	if workload.Name != environment.GetName() || (pin == "" && legacy == "") ||
		(pin != "" && pin != identity) || (legacy != "" && legacy != workload.Namespace) {
		return errors.New("Environment Runtime control certificate does not match the launch")
	}
	return nil
}

// LegacyExecutionNamespace checks destinations from pre-upgrade samplers
// against the launch credential, never against a caller-selected scope.
func LegacyExecutionNamespace(environment *envconfig.Sandbox) string {
	if pin := environment.GetControlUri(); pin != "" {
		id, err := workloadid.Parse(pin)
		if err != nil {
			return ""
		}
		return id.Namespace
	}
	return environment.GetNamespace()
}
