package runtimegateway

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

type settings struct {
	environmentsTLS               *peertls.ClientTLS
	runnerSecurity                peertls.Security
	maxReconnectDelay             time.Duration
	assignmentTimeout             time.Duration
	runtimeHeartbeatTimeout       time.Duration
	environmentsMinConnectTimeout time.Duration
	httpReadHeaderTimeout         time.Duration
	shutdownTimeout               time.Duration
}

func validateSettings(config *environmentsconfig.RuntimeGatewaySettings) (settings, error) {
	if config == nil {
		return settings{}, fmt.Errorf("runtime_gateway settings are required")
	}
	environmentsTLS := peertls.ClientTLSFromConfig(config.GetEnvironmentsTls())
	if err := environmentsTLS.ValidateCaller(peertls.RuntimeProxyURI); err != nil {
		return settings{}, fmt.Errorf("environments_tls: %w", err)
	}
	if environmentsTLS.ServerURI != peertls.EnvironmentControllerURI && environmentsTLS.ServerURI != peertls.SessionDispatcherURI {
		return settings{}, fmt.Errorf("environments_tls.server_uri must be %q or %q", peertls.EnvironmentControllerURI, peertls.SessionDispatcherURI)
	}
	runnerSecurity := peertls.SecurityFromConfig(config.GetRunnerSecurity())
	if err := runnerSecurity.Validate(); err != nil {
		return settings{}, fmt.Errorf("runner_security: %w", err)
	}
	if runnerSecurity.Mode != peertls.MutualTLS {
		return settings{}, fmt.Errorf("runner_security must use mutual TLS for authenticated observations")
	}
	interval := config.GetMaxReconnectDelay().AsDuration()
	timeout := config.GetAssignmentTimeout().AsDuration()
	heartbeat := config.GetRuntimeHeartbeatTimeout().AsDuration()
	if heartbeat <= 0 {
		return settings{}, fmt.Errorf("runtime_heartbeat_timeout must be positive")
	}
	if interval <= 0 || timeout <= 0 || interval >= timeout {
		return settings{}, fmt.Errorf("runtime_gateway requires max_reconnect_delay < assignment_timeout and both must be positive")
	}
	return settings{
		environmentsTLS: environmentsTLS, runnerSecurity: runnerSecurity,
		maxReconnectDelay: interval, assignmentTimeout: timeout, runtimeHeartbeatTimeout: heartbeat,
		environmentsMinConnectTimeout: config.GetEnvironmentsMinConnectTimeout().AsDuration(),
		httpReadHeaderTimeout:         config.GetHttpReadHeaderTimeout().AsDuration(),
		shutdownTimeout:               config.GetShutdownTimeout().AsDuration(),
	}, nil
}
