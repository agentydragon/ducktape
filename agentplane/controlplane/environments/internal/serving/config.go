// Package serving composes EnvironmentService independently of per-Environment reconciliation.
package serving

import (
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resourcemetrics"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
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
		if err := peertls.SecurityFromConfig(proxy.GetRunnerSecurity()).Validate(); err != nil {
			return fmt.Errorf("runtime_proxy.runner_security: %w", err)
		}
	}
	_, err := runtimeconfig.CatalogFromConfig(settings.GetRuntimeCatalog())
	return err
}

// serviceCallers indexes validated grants once for RPC admission, resource
// checks and wake policy. The two settings formats are mutually exclusive.
func serviceCallers(s *environmentsconfig.EnvironmentService) environmentservice.Callers {
	if len(s.GetServiceGrants()) == 0 {
		return environmentservice.Callers{
			Readers:            s.GetServiceReaders(),
			Managers:           s.GetServiceManagers(),
			DirectCreators:     s.GetDirectCreators(),
			Deleters:           s.GetServiceDeleters(),
			Operators:          s.GetServiceOperators(),
			WakeRequesters:     s.GetWakeServiceCallers(),
			WakeExecutors:      s.GetWakeExecutors(),
			VolumeManagers:     s.GetVolumeManagers(),
			StoragePoolWriters: s.GetStoragePoolWriters(),
		}
	}
	byRole := map[environmentsconfig.ServiceGrant_Role][]string{}
	for _, id := range slices.Sorted(maps.Keys(s.GetServiceGrants())) {
		for _, role := range s.GetServiceGrants()[id].GetRoles() {
			byRole[role] = append(byRole[role], id)
		}
	}
	return environmentservice.Callers{
		Readers:            byRole[environmentsconfig.ServiceGrant_READER],
		Managers:           byRole[environmentsconfig.ServiceGrant_MANAGER],
		DirectCreators:     byRole[environmentsconfig.ServiceGrant_DIRECT_CREATOR],
		Deleters:           byRole[environmentsconfig.ServiceGrant_DELETER],
		Operators:          byRole[environmentsconfig.ServiceGrant_RESUMER],
		WakeRequesters:     byRole[environmentsconfig.ServiceGrant_WAKE_REQUESTER],
		WakeExecutors:      byRole[environmentsconfig.ServiceGrant_WAKE_EXECUTOR],
		VolumeManagers:     byRole[environmentsconfig.ServiceGrant_VOLUME_MANAGER],
		StoragePoolWriters: byRole[environmentsconfig.ServiceGrant_STORAGE_POOL_WRITER],
	}
}
