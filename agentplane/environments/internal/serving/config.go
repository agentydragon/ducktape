// Package serving composes EnvironmentService independently of leader-only reconciliation.
package serving

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
)

// Validate checks what config.proto cannot express in an `environment_service` block protovalidate has checked.
func Validate(settings *environmentsconfig.EnvironmentService) error {
	if metrics := settings.GetResourceMetrics(); metrics != nil {
		if err := resourcemetrics.ValidateURL(metrics.GetUrl()); err != nil {
			return fmt.Errorf("resource_metrics: %w", err)
		}
	}
	if delegation := settings.GetServiceDelegation(); delegation != nil {
		// delegation.proto leaves repeated actors to the shared Go check.
		if err := auth.ServiceDelegationFromConfig(delegation).Validate(); err != nil {
			return fmt.Errorf("service_delegation: %w", err)
		}
	}
	if proxy := settings.GetRuntimeProxy(); proxy != nil {
		timing := reportTiming(proxy)
		if timing.Interval >= timing.Timeout || timing.Timeout >= timing.Retention {
			return fmt.Errorf("runtime_proxy requires report_interval < report_timeout < report_retention")
		}
		if err := peertls.SecurityFromConfig(proxy.GetRunnerSecurity()).Validate(); err != nil {
			return fmt.Errorf("runtime_proxy.runner_security: %w", err)
		}
	}
	_, err := runtimeconfig.CatalogFromConfig(settings.GetRuntimeCatalog())
	return err
}

func reportTiming(proxy *environmentsconfig.RuntimeProxy) recordstore.ReportTiming {
	timing := recordstore.DefaultReportTiming()
	if v := proxy.GetReportInterval(); v != nil {
		timing.Interval = v.AsDuration()
	}
	if v := proxy.GetReportTimeout(); v != nil {
		timing.Timeout = v.AsDuration()
	}
	if v := proxy.GetReportRetention(); v != nil {
		timing.Retention = v.AsDuration()
	}
	return timing
}
