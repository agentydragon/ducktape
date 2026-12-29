// Package serviceexec runs a service-specific Action under one admitted authority.
package serviceexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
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
	actions     map[string]catalog.ActionDefinition
	handlers    map[string]Handler
	definitions map[string]catalog.ActionDefinition
}

type Handler func(context.Context, grpc.ClientConnInterface, json.RawMessage) (any, error)

func NewGroup(connections Connections) *Group {
	return &Group{
		connections: connections, actions: map[string]catalog.ActionDefinition{}, handlers: map[string]Handler{},
		definitions: map[string]catalog.ActionDefinition{},
	}
}

func (g *Group) Register(name string, def catalog.ActionDefinition, run Handler) error {
	if _, exists := g.handlers[name]; exists {
		return fmt.Errorf("duplicate action %s", name)
	}
	g.actions[name] = def
	g.handlers[name] = run
	g.definitions[name] = def
	return nil
}

// RegisterAlias adds an execution name for an existing Action without publishing another discovery entry.
func (g *Group) RegisterAlias(alias, canonical string) error {
	if alias == canonical {
		return nil
	}
	if _, exists := g.handlers[alias]; exists {
		return fmt.Errorf("duplicate action alias %s", alias)
	}
	definition, exists := g.actions[canonical]
	if !exists {
		return fmt.Errorf("cannot alias unknown action %s", canonical)
	}
	run := g.handlers[canonical]
	g.handlers[alias] = run
	g.definitions[alias] = definition
	return nil
}

func (g *Group) dispatch(ctx context.Context, r store.ExecutionRequest, c grpc.ClientConnInterface) (any, error) {
	name := r.Action.Name
	run, ok := g.handlers[name]
	if !ok {
		return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown action %q", name)
	}
	if c == nil {
		return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "service unavailable")
	}
	if err := catalog.DecodeArguments(ctx, g.definitions[name].Arguments, r.Arguments, nil); err != nil {
		return nil, err
	}
	return run(ctx, c, r.Arguments)
}

func (g *Group) Actions() map[string]catalog.ActionDefinition { return g.actions }

// CanDelegate reports whether unprofiled and caller_identity requests have a caller connection.
func (g *Group) CanDelegate() bool { return g.connections.Delegated != nil }

func (g *Group) SupportsExecutionProfile(action string, mode executionprofile.Mode) bool {
	_, ok := g.actions[action]
	return ok && ((mode == executionprofile.CallerIdentity && g.CanDelegate()) || (mode == executionprofile.ActionService && g.connections.Service != nil))
}

func (g *Group) Attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	return Attempt(ctx, request, g.selectExecution, g.dispatch)
}

// Attempt keeps failures selecting authority separate from errors after dispatch,
// when an unclassified failure may mean the operation took effect.
func Attempt[Backend any](
	ctx context.Context, request store.ExecutionRequest,
	selectBackend func(context.Context, store.ExecutionRequest) (context.Context, Backend, error),
	dispatch func(context.Context, store.ExecutionRequest, Backend) (any, error),
) (store.ExecutionOutcome, error) {
	backendContext, peers, err := selectBackend(ctx, request)
	if err != nil {
		var refused *Refusal
		if errors.As(err, &refused) {
			return worker.Failed(refused.Kind, refused.Message), nil
		}
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, err.Error()), nil
	}
	result, err := dispatch(backendContext, request, peers)
	var refused *Refusal
	var outcomeError *OutcomeError
	switch {
	case errors.As(err, &outcomeError):
		return outcomeError.Outcome, nil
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
	if profile := request.ExecutionProfile; profile != nil {
		switch profile.Mode {
		case executionprofile.CallerIdentity:
		case executionprofile.ActionService:
			return ctx, g.connections.Service, nil
		default:
			return nil, nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the stored execution profile mode is not supported")
		}
	}
	if !g.CanDelegate() {
		return nil, nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action has no delegated connection")
	}
	delegated, err := delegatedContext(ctx, request)
	return delegated, g.connections.Delegated, err
}

// delegatedContext names the request's recorded Identity incarnation as the effective caller of every
// backend call. Retained ServiceAccount Actions fail closed; they are never re-attributed to an Identity.
func delegatedContext(ctx context.Context, request store.ExecutionRequest) (context.Context, error) {
	if request.RequestID == uuid.Nil || request.ExecutionID == uuid.Nil {
		return nil, errors.New("the Action correlation identity is incomplete")
	}
	envelope := &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
		RequestId: request.RequestID.String(), ExecutionId: request.ExecutionID.String(),
	}}}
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
	return workloadgrpc.WithDelegation(ctx, envelope)
}
