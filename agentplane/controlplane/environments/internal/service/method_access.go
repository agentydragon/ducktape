package service

import (
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

// DirectServiceMethods assigns exact EnvironmentService RPCs to each service SVID. Workload
// admission and effective-Identity delegation do not acquire these service grants.
type DirectServiceMethods map[string][]string

func (m DirectServiceMethods) Validate() error {
	return m.validate(environmentMethodNames())
}

func (m DirectServiceMethods) validate(known map[string]struct{}) error {
	for _, caller := range slices.Sorted(maps.Keys(m)) {
		if !peertls.IsServiceURI(caller) {
			return fmt.Errorf("unsupported service SPIFFE ID %q", caller)
		}
		methods := m[caller]
		if len(methods) == 0 {
			return fmt.Errorf("service %q must list at least one RPC", caller)
		}
		seen := make(map[string]struct{}, len(methods))
		for _, method := range methods {
			if _, ok := known[method]; !ok {
				return fmt.Errorf("service %q: unknown EnvironmentService RPC %q", caller, method)
			}
			if _, duplicate := seen[method]; duplicate {
				return fmt.Errorf("service %q: repeated EnvironmentService RPC %q", caller, method)
			}
			seen[method] = struct{}{}
		}
	}
	return nil
}

func environmentMethodNames() map[string]struct{} {
	desc := &environmentpb.EnvironmentService_ServiceDesc
	methods := make(map[string]struct{}, len(desc.Methods)+len(desc.Streams))
	for _, method := range desc.Methods {
		methods["/"+desc.ServiceName+"/"+method.MethodName] = struct{}{}
	}
	for _, stream := range desc.Streams {
		methods["/"+desc.ServiceName+"/"+stream.StreamName] = struct{}{}
	}
	return methods
}

func (m DirectServiceMethods) Methods(resolver *auth.SVIDResolver) (auth.Methods, error) {
	known := environmentMethodNames()
	if err := m.validate(known); err != nil {
		return nil, err
	}
	direct := make(map[string][]string)
	for caller, names := range m {
		for _, name := range names {
			direct[name] = append(direct[name], caller)
		}
	}
	methods := make(auth.Methods, len(known))
	for name := range known {
		admit := auth.Services
		if resolver != nil && admitsWorkload(name) {
			admit = auth.AnySubject(resolver).AllowServiceCallers
		}
		rule, err := admit(direct[name])
		if err != nil {
			return nil, fmt.Errorf("EnvironmentService RPC %q: %w", name, err)
		}
		methods[name] = rule
	}
	return methods, nil
}

func admitsWorkload(method string) bool {
	switch method {
	case environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
		environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
		environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName,
		environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName,
		environmentpb.EnvironmentService_CreateEnvironment_FullMethodName,
		environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName,
		environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName,
		environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName,
		environmentpb.EnvironmentService_CreateVolume_FullMethodName,
		environmentpb.EnvironmentService_DeleteVolume_FullMethodName,
		environmentpb.EnvironmentService_GetStoragePool_FullMethodName,
		environmentpb.EnvironmentService_ListStoragePools_FullMethodName:
		return true
	default:
		return false
	}
}
