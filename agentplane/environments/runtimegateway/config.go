package runtimegateway

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

const (
	defaultReportInterval = 5 * time.Second
	defaultReportTimeout  = 30 * time.Second
)

type settings struct {
	environmentsTLS *peertls.ClientTLS
	runnerSecurity  peertls.Security
	reportInterval  time.Duration
	reportTimeout   time.Duration
}

func validateSettings(config *environmentsconfig.RuntimeGatewaySettings) (settings, error) {
	if config == nil {
		return settings{}, fmt.Errorf("runtime_gateway settings are required")
	}
	environmentsTLS := peertls.ClientTLSFromConfig(config.GetEnvironmentsTls())
	if err := environmentsTLS.ValidateCaller(peertls.RuntimeProxyURI); err != nil {
		return settings{}, fmt.Errorf("environments_tls: %w", err)
	}
	if environmentsTLS.ServerURI != peertls.SandboxControllerURI {
		return settings{}, fmt.Errorf("environments_tls.server_uri must be %q", peertls.SandboxControllerURI)
	}
	runnerSecurity := peertls.SecurityFromConfig(config.GetRunnerSecurity())
	if err := runnerSecurity.Validate(); err != nil {
		return settings{}, fmt.Errorf("runner_security: %w", err)
	}
	if runnerSecurity.Mode != peertls.MutualTLS {
		return settings{}, fmt.Errorf("runner_security must use mutual TLS for authenticated observations")
	}
	interval := defaultReportInterval
	if config.ReportInterval != nil {
		interval = config.ReportInterval.AsDuration()
	}
	timeout := defaultReportTimeout
	if config.ReportTimeout != nil {
		timeout = config.ReportTimeout.AsDuration()
	}
	if interval <= 0 || timeout <= 0 || interval >= timeout {
		return settings{}, fmt.Errorf("runtime_gateway requires report_interval < report_timeout and both must be positive")
	}
	return settings{
		environmentsTLS: environmentsTLS, runnerSecurity: runnerSecurity,
		reportInterval: interval, reportTimeout: timeout,
	}, nil
}
