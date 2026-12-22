// Package serviceexec runs a service-specific Action under one admitted authority.
package serviceexec

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	threadspb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type IdentityReader interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
}

// Peers is a set of backend clients configured to use the same authority.
type Peers struct {
	Environment environmentpb.EnvironmentServiceClient
	Dispatcher  dispatcherpb.SessionDispatcherClient
	Threads     threadspb.ThreadServiceClient
	History     historypb.HistoryServiceClient
	Identities  IdentityReader

	// Observations uses the Actions SVID only after a delegated Dispatcher ownership check.
	Observations readspb.GitHubObservationsClient
}

// ServicePeerRequirements names which direct clients an Action uses with a service profile.
type ServicePeerRequirements struct {
	CallerOnly  bool
	Environment bool
	Dispatcher  bool
	Threads     bool
	History     bool
	Identities  bool
}

type Executor struct {
	delegated, service Peers
	requirements       func(string) ServicePeerRequirements
	actions            map[string]catalog.ActionDefinition
	dispatch           func(context.Context, store.ExecutionRequest, SelectedPeers) (any, error)
}

func New(
	delegated, service Peers,
	requirements func(string) ServicePeerRequirements,
	actions map[string]catalog.ActionDefinition,
	dispatch func(context.Context, store.ExecutionRequest, SelectedPeers) (any, error),
) *Executor {
	return &Executor{delegated: delegated, service: service, requirements: requirements, actions: actions, dispatch: dispatch}
}

func (e *Executor) Actions() map[string]catalog.ActionDefinition { return e.actions }

type SelectedPeers struct {
	Peers
	Service bool
}

// SupportsExecutionProfile reports the profile modes this executor can apply to the Action.
func (e *Executor) SupportsExecutionProfile(action string, mode executionprofile.Mode) bool {
	needs := e.requirements(action)
	if needs == (ServicePeerRequirements{}) {
		return false
	}
	switch mode {
	case executionprofile.CallerIdentity:
		return true
	case executionprofile.ActionService:
		return !needs.CallerOnly && !needs.Threads && (!needs.Environment || e.service.Environment != nil) &&
			(!needs.Dispatcher || e.service.Dispatcher != nil) &&
			(!needs.History || e.service.History != nil) &&
			(!needs.Identities || e.service.Identities != nil)
	default:
		return false
	}
}

func (e *Executor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Hold(ctx, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return e.Attempt(ctx, request)
	})
}

// Attempt runs one execution while Execute holds the worker lease.
func (e *Executor) Attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	return Attempt(ctx, request, e.selectExecution, e.dispatch)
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
		outcome, err := worker.Succeeded(result, nil)
		if typed, ok := result.(*actionresult.RPCResult); ok && err == nil {
			outcome.RPCResult = typed
		}
		return outcome, err
	}
}

// selectExecution chooses the context and every backend client from the admitted authority.
func (e *Executor) selectExecution(ctx context.Context, request store.ExecutionRequest) (context.Context, SelectedPeers, error) {
	if profile := request.ExecutionProfile; profile != nil {
		if e.requirements(request.Action.Name) == (ServicePeerRequirements{}) {
			return nil, SelectedPeers{}, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action does not support execution profiles")
		}
		switch profile.Mode {
		case executionprofile.CallerIdentity:
		case executionprofile.ActionService:
			if !e.SupportsExecutionProfile(request.Action.Name, profile.Mode) {
				return nil, SelectedPeers{}, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "the selected service profile is not configured")
			}
			return ctx, SelectedPeers{Peers: e.service, Service: true}, nil
		default:
			return nil, SelectedPeers{}, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the stored execution profile mode is not supported")
		}
	}
	delegated, err := e.delegatedContext(ctx, request)
	return delegated, SelectedPeers{Peers: e.delegated}, err
}

// delegatedContext names the request's recorded Identity incarnation as the effective caller of every
// backend call. Retained ServiceAccount Actions fail closed; they are never re-attributed to an Identity.
func (e *Executor) delegatedContext(ctx context.Context, request store.ExecutionRequest) (context.Context, error) {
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
		if caller.Identity.Name == "" || caller.Identity.UID == "" {
			return nil, errors.New("the admitted caller Identity is incomplete")
		}
		envelope.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{
			Name: caller.Identity.Name, Uid: caller.Identity.UID,
		}}
	default:
		return nil, errors.New("the request was recorded for a kind of caller this release does not know")
	}
	return workloadgrpc.WithDelegation(ctx, envelope)
}
