// Package services wires the service Action groups used by the worker and its tests.
package services

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Peer struct {
	Key    string
	Config *actionconfig.ServicePeer
}

type Service struct {
	API *grpc.ServiceDesc
	// Caller carries delegated calls. A service that never acts as the caller has only Direct.
	Caller, Direct Peer
	registerLocal  func(*serviceexec.Group, time.Duration) error
}

// Reflection is the peer that describes the service's methods.
func (s Service) Reflection() Peer {
	if s.Caller.Key == "" {
		return s.Direct
	}
	return s.Caller
}

// ByGroup follows the settings.service_group constraint. Only delegated calls may
// fall back to the Dispatcher when there is no dedicated Environment endpoint.
func ByGroup(s *actionconfig.Settings) map[string]Service {
	dispatcher := Peer{"session_delegation_dispatcher", s.GetSessionDelegationDispatcher()}
	environment := Peer{"environment_service", s.GetEnvironmentService()}
	delegatedEnvironment := environment
	if environment.Config == nil {
		delegatedEnvironment = dispatcher
	}
	// Settings always have a policy_service. It is an Action peer only with a deadline.
	policy := Peer{Key: "policy_service"}
	if timeout := s.GetPolicyActionTimeout(); timeout != nil {
		peer := s.GetPolicyService()
		policy.Config = &actionconfig.ServicePeer{Target: new(peer.GetTarget()), Tls: peer.GetTls(), RequestTimeout: timeout}
	}
	return map[string]Service{
		"policy":       {API: &policypb.PolicyService_ServiceDesc, Direct: policy},
		"environments": {API: &environmentpb.EnvironmentService_ServiceDesc, Caller: delegatedEnvironment, Direct: environment},
		"sessions":     {API: &dispatcherpb.SessionDispatcherService_ServiceDesc, Caller: dispatcher, Direct: Peer{"session_service_dispatcher", s.GetSessionServiceDispatcher()}},
		"threads":      {API: &threadspb.ThreadService_ServiceDesc, Caller: Peer{"thread_service", s.GetThreadService()}},
		"history":      {API: &historypb.HistoryService_ServiceDesc, Caller: Peer{"session_delegation_history", s.GetSessionDelegationHistory()}, Direct: Peer{"session_service_history", s.GetSessionServiceHistory()}, registerLocal: history.RegisterWait},
	}
}

func (s Service) Compile(key string, descriptor protoreflect.ServiceDescriptor, connections serviceexec.Connections, budget time.Duration) (*serviceexec.Group, error) {
	handlers := serviceexec.NewGroup(connections)
	if err := handlers.AddUnaryMethods(descriptor, key, budget); err != nil {
		return nil, err
	}
	if s.registerLocal != nil {
		if err := s.registerLocal(handlers, budget); err != nil {
			return nil, err
		}
	}
	return handlers, nil
}
