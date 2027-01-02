package main

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/environmentwait"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"google.golang.org/grpc"
)

// grpcEndpoint keeps schema discovery separate from delegated Action execution.
type grpcEndpoint struct {
	connections serviceexec.Connections
	discovery   grpc.ClientConnInterface
	timeout     time.Duration
}

// endpointGroup serves a group through its endpoint. A GRPC group's Actions are the annotated unary methods of its
// service, reflected on each read. Wait groups register hand-written handlers.
func endpointGroup(c config, key string, group *catalog.Group, binding catalog.ServiceBinding, endpoint grpcEndpoint) (worker.Executor, error) {
	if binding.Kind == action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC {
		cache := reflectedSchemaCache(c, key, group, binding.Service, endpoint)
		group.Discover = cache.discover
		return cache, nil
	}
	handlers := serviceexec.NewGroup(endpoint.connections)
	register := history.RegisterWait
	if binding.Kind == action_servicepb.ExecutorKind_EXECUTOR_KIND_ENVIRONMENT_WAIT {
		register = func(group *serviceexec.Group, patternBudget time.Duration) error {
			return environmentwait.RegisterWait(group, patternBudget, endpoint.timeout)
		}
	}
	if err := register(handlers, c.argumentPatternBudget()); err != nil {
		return nil, err
	}
	if err := offer(key, group, handlers, c.actionGroups); err != nil {
		return nil, err
	}
	group.ResolveDirectTools()
	return &staticService{groups: c.actionGroups, snapshot: serviceSnapshot{actions: group.Actions, handlers: handlers}}, nil
}

type staticService struct {
	groups   *catalog.Catalog
	snapshot serviceSnapshot
}

func (s *staticService) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Hold(ctx, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return s.snapshot.attempt(ctx, s.groups, request)
	})
}
