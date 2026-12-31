// Package serviceexec runs a service-specific Action under one admitted authority.
package serviceexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type Connections struct {
	Delegated grpc.ClientConnInterface
	Service   grpc.ClientConnInterface
}

// Group shares authority selection and argument validation across local handlers
// and reflected methods. A handler may make any number of calls as that authority.
type Group struct {
	connections Connections
	actions     map[string]boundAction
}

type boundAction struct {
	definition catalog.ActionDefinition
	run        Handler
}

type Handler func(context.Context, grpc.ClientConnInterface, json.RawMessage) (any, error)

func NewGroup(connections Connections) *Group {
	return &Group{connections: connections, actions: map[string]boundAction{}}
}

func (g *Group) Register(name string, def catalog.ActionDefinition, run Handler) error {
	if _, exists := g.actions[name]; exists {
		return fmt.Errorf("duplicate action %s", name)
	}
	g.actions[name] = boundAction{definition: def, run: run}
	return nil
}

func (g *Group) dispatch(ctx context.Context, r store.ExecutionRequest, c grpc.ClientConnInterface) (any, error) {
	name := r.Action.Name
	action, ok := g.actions[name]
	if !ok {
		return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown action %q", name)
	}
	if c == nil {
		return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "service unavailable")
	}
	if err := catalog.DecodeArguments(ctx, action.definition.Arguments, r.Arguments, nil); err != nil {
		return nil, err
	}
	return action.run(ctx, c, r.Arguments)
}

func (g *Group) Actions() map[string]catalog.ActionDefinition {
	definitions := make(map[string]catalog.ActionDefinition, len(g.actions))
	for name, action := range g.actions {
		definitions[name] = action.definition
	}
	return definitions
}

func (g *Group) SupportsExecutionProfile(action string, mode action_servicepb.ExecutionProfileMode) bool {
	_, ok := g.actions[action]
	return ok && (mode == action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY || (mode == action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE && g.connections.Service != nil))
}

// Attempt distinguishes authority selection failures from ambiguous errors after dispatch.
func (g *Group) Attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	backendContext, conn, err := g.selectExecution(ctx, request)
	if err != nil {
		var refused *Refusal
		if errors.As(err, &refused) {
			return worker.Failed(refused.Kind, refused.Message), nil
		}
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, err.Error()), nil
	}
	result, err := g.dispatch(backendContext, request, conn)
	var refused *Refusal
	switch {
	case errors.As(err, &refused):
		return worker.Failed(refused.Kind, refused.Message), nil
	case errors.Is(err, catalog.ErrInvalidArguments):
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, err.Error()), nil
	case err != nil:
		return store.ExecutionOutcome{}, err
	default:
		return worker.Succeeded(result, nil)
	}
}

func (g *Group) selectExecution(ctx context.Context, request store.ExecutionRequest) (context.Context, grpc.ClientConnInterface, error) {
	if request.ActingIdentityUID != nil && request.ExecutionProfile.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
		return nil, nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "a named Identity requires caller Identity mode")
	}
	if profile := request.ExecutionProfile; profile != nil {
		switch profile.GetMode() {
		case action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY:
		case action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE:
			return ctx, g.connections.Service, nil
		default:
			return nil, nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the stored execution profile mode is not supported")
		}
	}
	delegated, err := delegatedContext(ctx, request)
	return delegated, g.connections.Delegated, err
}

func delegatedContext(ctx context.Context, request store.ExecutionRequest) (context.Context, error) {
	envelope, err := delegationEnvelope(request)
	if err != nil {
		return nil, err
	}
	return workloadgrpc.WithDelegation(ctx, envelope)
}

// delegationEnvelope uses the named Identity when selected and otherwise the recorded caller.
func delegationEnvelope(request store.ExecutionRequest) (*delegationpb.Delegation, error) {
	if request.RequestID == uuid.Nil || request.ExecutionID == uuid.Nil {
		return nil, errors.New("the Action correlation identity is incomplete")
	}
	envelope := &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
		RequestId: request.RequestID.String(), ExecutionId: request.ExecutionID.String(),
	}}}
	if uid := request.ActingIdentityUID; uid != nil {
		if request.ExecutionProfile.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
			return nil, errors.New("a named Identity requires caller Identity mode")
		}
		envelope.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: *uid}}
		return envelope, nil
	}
	switch caller := request.Caller.(type) {
	case store.ServiceAccountCaller:
		return nil, errors.New("the recorded ServiceAccount caller cannot be delegated; reattribute or replay is not allowed")
	case store.IdentityCaller:
		if caller.Identity.UID == "" {
			return nil, errors.New("the admitted caller Identity is incomplete")
		}
		envelope.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{
			Uid: caller.Identity.UID,
		}}
	default:
		return nil, errors.New("the request was recorded for a kind of caller this release does not know")
	}
	return envelope, nil
}
