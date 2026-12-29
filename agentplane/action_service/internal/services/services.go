// Package services wires the service Action groups used by the worker and its tests.
package services

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Peer struct {
	Key    string
	Config *actionconfig.ServicePeer
}

// Service is a reflected API or a hand-written group (nil API).
type Service struct {
	API            *grpc.ServiceDesc
	Caller, Direct Peer
	registerLocal  func(*serviceexec.Group, time.Duration) error
}

// ByGroup follows the settings.service_group constraint. Only delegated calls may
// fall back to the Dispatcher when there is no dedicated Environment endpoint.
func ByGroup(s *actionconfig.Settings) map[string]Service {
	dispatcher := Peer{"session_delegation_dispatcher", s.GetSessionDelegationDispatcher()}
	environment := Peer{"environment_service", s.GetEnvironmentService()}
	historyCaller := Peer{"session_delegation_history", s.GetSessionDelegationHistory()}
	historyDirect := Peer{"session_service_history", s.GetSessionServiceHistory()}
	delegatedEnvironment := environment
	if environment.Config == nil {
		delegatedEnvironment = dispatcher
	}
	return map[string]Service{
		"environments": {API: &environmentpb.EnvironmentService_ServiceDesc, Caller: delegatedEnvironment, Direct: environment},
		"sessions":     {API: &dispatcherpb.SessionDispatcherService_ServiceDesc, Caller: dispatcher, Direct: Peer{"session_service_dispatcher", s.GetSessionServiceDispatcher()}},
		"threads":      {API: &threadspb.ThreadService_ServiceDesc, Caller: Peer{"thread_service", s.GetThreadService()}},
		// CLEANUP(added 2026-12-29): drop history's registerLocal once the deployed settings offer wait_for_turn only
		// under history_wait.
		"history":      {API: &historypb.HistoryService_ServiceDesc, Caller: historyCaller, Direct: historyDirect, registerLocal: history.RegisterWait},
		"history_wait": {Caller: historyCaller, Direct: historyDirect, registerLocal: history.RegisterWait},
	}
}

// Compile takes the reflected descriptor of s.API, or nil for a hand-written group.
func (s Service) Compile(key string, descriptor protoreflect.ServiceDescriptor, connections serviceexec.Connections, budget time.Duration) (*serviceexec.Group, error) {
	handlers := serviceexec.NewGroup(connections)
	if (descriptor == nil) != (s.API == nil) {
		return nil, fmt.Errorf("ActionGroup %s: pass a descriptor exactly when the group reflects an API", key)
	}
	if descriptor != nil {
		if err := handlers.AddUnaryMethods(descriptor, key, budget); err != nil {
			return nil, err
		}
	}
	if s.registerLocal != nil {
		if err := s.registerLocal(handlers, budget); err != nil {
			return nil, err
		}
	}
	return handlers, nil
}
