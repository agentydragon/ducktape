package service

import (
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

// Callers grants direct service access at the RPC boundary. Handlers independently
// check the matching role before returning inventory or making a mutation. Operators
// may resume and suspend any Environment. Managers and the Action Service may also change settings.
type Callers struct {
	Readers            []string
	Managers           []string
	VolumeManagers     []string
	DirectCreators     []string
	Deleters           []string
	Operators          []string
	WakeExecutors      []string
	StoragePoolWriters []string
	IdentityBinders    []string
}

// Methods admits workload Identities only for inventory, runtime diagnostics, resume, and suspend with its settings.
// Reading the Identity registration behind an Environment requires a service certificate.
func (c Callers) Methods(resolver *auth.SVIDResolver) (auth.Methods, error) {
	readers, err := auth.Services(c.Readers)
	if err != nil {
		return nil, fmt.Errorf("environment readers: %w", err)
	}
	managers, err := auth.Services(c.Managers)
	if err != nil {
		return nil, fmt.Errorf("environment managers: %w", err)
	}
	volumeServices := slices.Concat(c.Managers, c.VolumeManagers)
	slices.Sort(volumeServices)
	volumeManagers, err := auth.Services(slices.Compact(volumeServices))
	if err != nil {
		return nil, fmt.Errorf("volume managers: %w", err)
	}
	wake, err := auth.Services(c.WakeExecutors)
	if err != nil {
		return nil, fmt.Errorf("wake executors: %w", err)
	}
	allowWorkload := auth.Services
	if resolver != nil {
		allowWorkload = auth.AnySubject(resolver).AllowServiceCallers
	}
	resume, err := allowWorkload(c.Operators)
	if err != nil {
		return nil, fmt.Errorf("environment operators: %w", err)
	}
	suspenders := slices.Concat(c.Managers, c.Operators)
	slices.Sort(suspenders)
	suspend, err := allowWorkload(slices.Compact(suspenders))
	if err != nil {
		return nil, fmt.Errorf("environment suspenders: %w", err)
	}
	managerAndActions := slices.Concat(c.Managers, []string{peertls.ActionsURI})
	slices.Sort(managerAndActions)
	managerAndActions = slices.Compact(managerAndActions)
	configure, err := allowWorkload(managerAndActions)
	if err != nil {
		return nil, fmt.Errorf("environment managers: %w", err)
	}
	creators := slices.Concat(c.Managers, c.DirectCreators)
	slices.Sort(creators)
	create, err := auth.Services(slices.Compact(creators))
	if err != nil {
		return nil, fmt.Errorf("environment creators: %w", err)
	}
	deleteServices := slices.Concat(c.Managers, c.Deleters)
	slices.Sort(deleteServices)
	deleters, err := auth.Services(slices.Compact(deleteServices))
	if err != nil {
		return nil, fmt.Errorf("environment deleters: %w", err)
	}
	binderServices := slices.Concat(c.Managers, c.IdentityBinders)
	slices.Sort(binderServices)
	binders, err := auth.Services(slices.Compact(binderServices))
	if err != nil {
		return nil, fmt.Errorf("Identity binders: %w", err)
	}
	poolServices := slices.Concat(c.Managers, c.StoragePoolWriters)
	slices.Sort(poolServices)
	poolServices = slices.Compact(poolServices)
	poolManagers, err := auth.Services(poolServices)
	if err != nil {
		return nil, fmt.Errorf("storage pool managers: %w", err)
	}
	poolReaders, err := allowWorkload(poolServices)
	if err != nil {
		return nil, err
	}
	poolListers, err := allowWorkload(managerAndActions)
	if err != nil {
		return nil, err
	}
	diagnostics, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return nil, err
	}
	watchers, err := auth.Services([]string{peertls.AppURI, peertls.RuntimeProxyURI})
	if err != nil {
		return nil, err
	}
	inventory, err := allowWorkload(c.Readers)
	if err != nil {
		return nil, err
	}
	return auth.Methods{
		environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName:         diagnostics,
		environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName: diagnostics,
		environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName:             inventory,
		environmentpb.EnvironmentService_WatchRuntimeDiagnostics_FullMethodName:           diagnostics,
		environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName:           watchers,
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName:                  inventory,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName:                 inventory,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName:                    inventory,
		environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName:              inventory,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName:                  inventory,
		environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName:      readers,
		environmentpb.EnvironmentService_WatchEnvironmentIdentityRecord_FullMethodName:    readers,
		environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName:                 resume,
		environmentpb.EnvironmentService_WakeEnvironment_FullMethodName:                   wake,
		environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName:                suspend,
		environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName:                 deleters,
		environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName:          configure,
		environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName:         configure,
		environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName:            binders,
		environmentpb.EnvironmentService_CreateEnvironment_FullMethodName:                 create,
		environmentpb.EnvironmentService_CreateStoragePool_FullMethodName:                 poolManagers,
		environmentpb.EnvironmentService_GetStoragePool_FullMethodName:                    poolReaders,
		environmentpb.EnvironmentService_ListStoragePools_FullMethodName:                  poolListers,
		environmentpb.EnvironmentService_UpdateStoragePool_FullMethodName:                 poolManagers,
		environmentpb.EnvironmentService_DeleteStoragePool_FullMethodName:                 poolManagers,
		environmentpb.EnvironmentService_CreateVolume_FullMethodName:                      volumeManagers,
		environmentpb.EnvironmentService_GetVolume_FullMethodName:                         volumeManagers,
		environmentpb.EnvironmentService_ListVolumes_FullMethodName:                       volumeManagers,
		environmentpb.EnvironmentService_WatchVolumes_FullMethodName:                      managers,
		environmentpb.EnvironmentService_DeleteVolume_FullMethodName:                      volumeManagers,
	}, nil
}
