package runtimegateway

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	defaultMaxReconnectDelay = 5 * time.Second
	defaultAssignmentTimeout = 30 * time.Second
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
	interval := defaultMaxReconnectDelay
	if config.MaxReconnectDelay != nil {
		interval = config.MaxReconnectDelay.AsDuration()
	}
	timeout := defaultAssignmentTimeout
	if config.AssignmentTimeout != nil {
		timeout = config.AssignmentTimeout.AsDuration()
	}
	heartbeat := 30 * time.Second
	if config.RuntimeHeartbeatTimeout != nil {
		heartbeat = config.RuntimeHeartbeatTimeout.AsDuration()
	}
	if heartbeat <= 0 {
		return settings{}, fmt.Errorf("runtime_heartbeat_timeout must be positive")
	}
	if interval <= 0 || timeout <= 0 || interval >= timeout {
		return settings{}, fmt.Errorf("runtime_gateway requires max_reconnect_delay < assignment_timeout and both must be positive")
	}
	return settings{
		environmentsTLS: environmentsTLS, runnerSecurity: runnerSecurity,
		maxReconnectDelay: interval, assignmentTimeout: timeout, runtimeHeartbeatTimeout: heartbeat,
		environmentsMinConnectTimeout: protosettings.DurationOr(config.GetEnvironmentsMinConnectTimeout(), 20*time.Second),
		httpReadHeaderTimeout:         protosettings.DurationOr(config.GetHttpReadHeaderTimeout(), 10*time.Second),
		shutdownTimeout:               protosettings.DurationOr(config.GetShutdownTimeout(), 5*time.Second),
	}, nil
}
