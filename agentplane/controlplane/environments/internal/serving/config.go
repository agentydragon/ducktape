// Package serving composes EnvironmentService independently of per-Environment reconciliation.
package serving

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resourcemetrics"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Validate checks what config.proto cannot express in an `environment_service` block protovalidate has checked.
func Validate(settings *environmentsconfig.EnvironmentService) error {
	if err := directServiceMethods(settings.GetServiceCallerMethods()).Validate(); err != nil {
		return fmt.Errorf("service_caller_methods: %w", err)
	}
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
		if err := peertls.SecurityFromConfig(proxy.GetRunnerSecurity()).Validate(); err != nil {
			return fmt.Errorf("runtime_proxy.runner_security: %w", err)
		}
	}
	if after := settings.GetGrantedCreateIdleSuspendAfter(); after != nil {
		duration := after.AsDuration()
		if duration <= 0 || duration < settings.GetMinimumIdleSuspendAfter().AsDuration() ||
			!proto.Equal(after, durationpb.New(duration)) {
			return fmt.Errorf("granted_create_idle_suspend_after must be positive, at least minimum_idle_suspend_after (%s), and representable", settings.GetMinimumIdleSuspendAfter().AsDuration())
		}
	}
	_, err := runtimeconfig.CatalogFromConfig(settings.GetRuntimeCatalog())
	return err
}

func directServiceMethods(config *environmentsconfig.ServiceCallerMethods) environmentservice.DirectServiceMethods {
	methods := make(environmentservice.DirectServiceMethods, len(config.GetCallers()))
	for caller, grant := range config.GetCallers() {
		methods[caller] = grant.GetMethods()
	}
	return methods
}
