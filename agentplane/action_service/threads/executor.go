// Package threads exposes authored messages under the admitted caller Identity.
package threads

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	_, ok := bindings[action]
	return serviceexec.ServicePeerRequirements{Threads: ok}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	defs := make(map[string]catalog.ActionDefinition, len(bindings))
	for name, b := range bindings {
		def, err := b.Definition(budget)
		if err != nil {
			return nil, err
		}
		defs[name] = def
	}
	dispatch := func(ctx context.Context, r store.ExecutionRequest, p serviceexec.SelectedPeers) (any, error) {
		name := r.Action.Name
		b, ok := bindings[name]
		if !ok {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown Thread action")
		}
		if p.Threads == nil {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "Thread Service is unavailable")
		}
		if err := catalog.DecodeArguments(ctx, defs[name].Arguments, r.Arguments, nil); err != nil {
			return nil, err
		}
		return b.Invoke(ctx, p.Threads, r.Arguments)
	}
	return serviceexec.New(delegated, service, RequiredServicePeers, defs, dispatch), nil
}
