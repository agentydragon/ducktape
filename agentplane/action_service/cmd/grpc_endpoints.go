package main

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// grpcEndpoint is one grpc_endpoints peer. Reflection reads and ACTION_SERVICE calls go on the Action Service's own
// SVID; CALLER_IDENTITY calls carry the delegation envelope on the Delegated connection. timeout bounds each
// reflection read.
type grpcEndpoint struct {
	connections serviceexec.Connections
	timeout     time.Duration
}

// endpointGroup serves a group through its endpoint. A GRPC group's Actions are the annotated unary methods of its
// service, reflected on each read; a HISTORY_WAIT group runs the hand-written waits.
func endpointGroup(c config, key string, group *catalog.Group, binding catalog.ServiceBinding, endpoint grpcEndpoint) *schemaCache {
	budget := c.argumentPatternBudget()
	if binding.Kind == action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY_WAIT {
		compile := func(protoreflect.ServiceDescriptor) (*serviceexec.Group, error) {
			handlers := serviceexec.NewGroup(endpoint.connections)
			return handlers, history.RegisterWait(handlers, budget)
		}
		return reflectedSchemaCache(c, key, group, "", compile, endpoint.timeout, nil)
	}
	compile := func(descriptor protoreflect.ServiceDescriptor) (*serviceexec.Group, error) {
		handlers := serviceexec.NewGroup(endpoint.connections)
		return handlers, handlers.AddUnaryMethods(descriptor, budget)
	}
	return reflectedSchemaCache(c, key, group, binding.Service, compile, endpoint.timeout, endpoint.connections.Service)
}
