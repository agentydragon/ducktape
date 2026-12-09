// Package sessiondelegation runs reviewed Actions on existing Environments, Sessions and retained History.
package sessiondelegation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	sessionclient "github.com/agentydragon/ducktape/agentplane/action_service/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_delegation/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type identityReader interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
}

// Peers is a set of backend clients configured to use the same authority.
type Peers struct {
	Environment environmentpb.EnvironmentServiceClient
	Dispatcher  dispatcherpb.SessionDispatcherClient
	History     historypb.HistoryServiceClient
	Identities  identityReader
}

// ServicePeerRequirements names which direct clients an Action uses with a service profile.
type ServicePeerRequirements struct {
	Environment bool
	Dispatcher  bool
	History     bool
	Identities  bool
}

func RequiredServicePeers(group, action string) ServicePeerRequirements {
	switch group {
	case contract.GroupEnvironments:
		switch action {
		case contract.ActionListEnvironments, contract.ActionGetEnvironment, contract.ActionResumeEnvironment:
			return ServicePeerRequirements{Environment: true}
		}
	case contract.GroupSessions:
		switch action {
		case contract.ActionCreateSession:
			return ServicePeerRequirements{Environment: true, Dispatcher: true, Identities: true}
		case contract.ActionSubmitInput, contract.ActionInterruptTurn, contract.ActionChangeModel, contract.ActionChangeEffort:
			return ServicePeerRequirements{Environment: true, Dispatcher: true}
		case contract.ActionGetSession, contract.ActionObserveInput:
			return ServicePeerRequirements{Dispatcher: true, History: true}
		case contract.ActionReadTurns:
			return ServicePeerRequirements{History: true}
		case contract.ActionCancelInput, contract.ActionDispatcherSession, contract.ActionGetDispatch, contract.ActionListSessions:
			return ServicePeerRequirements{Dispatcher: true}
		}
	case contract.GroupHistory:
		switch action {
		case contract.ActionGetSessionSummary, contract.ActionReadSessionEvents:
			return ServicePeerRequirements{History: true}
		}
	}
	return ServicePeerRequirements{}
}

type Executor struct {
	group     string
	delegated Peers
	service   Peers
	inputs    contract.Inputs
}

type executionPeers struct {
	Peers
	service bool
}

func NewExecutor(
	group string,
	environment environmentpb.EnvironmentServiceClient,
	dispatcher dispatcherpb.SessionDispatcherClient,
	history historypb.HistoryServiceClient,
	patternBudget time.Duration,
) (*Executor, error) {
	return NewExecutorWithProfiles(group, Peers{Environment: environment, Dispatcher: dispatcher, History: history}, Peers{}, patternBudget)
}

func NewExecutorWithProfiles(group string, delegated, service Peers, patternBudget time.Duration) (*Executor, error) {
	inputs, err := contract.NewInputs(patternBudget)
	if err != nil {
		return nil, err
	}
	return &Executor{group: group, delegated: delegated, service: service, inputs: inputs}, nil
}

// SupportsExecutionProfile reports the profile modes this executor can apply to the Action.
func (e *Executor) SupportsExecutionProfile(action string, mode executionprofile.Mode) bool {
	needs := RequiredServicePeers(e.group, action)
	if needs == (ServicePeerRequirements{}) {
		return false
	}
	switch mode {
	case executionprofile.CallerIdentity:
		return true
	case executionprofile.ActionService:
		return (!needs.Environment || e.service.Environment != nil) &&
			(!needs.Dispatcher || e.service.Dispatcher != nil) &&
			(!needs.History || e.service.History != nil) &&
			(!needs.Identities || e.service.Identities != nil)
	default:
		return false
	}
}

// Actions are only the implemented, reviewed operations belonging to this ActionGroup.
func (e *Executor) Actions() map[string]catalog.ActionDefinition {
	switch e.group {
	case contract.GroupEnvironments:
		return e.inputs.EnvironmentActions()
	case contract.GroupSessions:
		return e.inputs.SessionActions()
	case contract.GroupHistory:
		return e.inputs.HistoryActions()
	default:
		return map[string]catalog.ActionDefinition{}
	}
}

func (e *Executor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Hold(ctx, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return e.attempt(ctx, request)
	})
}

func (e *Executor) attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	backendContext, peers, err := e.selectExecution(ctx, request)
	if err != nil {
		var refused *refusal
		if errors.As(err, &refused) {
			return worker.Failed(refused.kind, refused.message), nil
		}
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, err.Error()), nil
	}
	result, err := e.dispatch(backendContext, request, peers)
	var refused *refusal
	var resumeOutcome *resumeOutcomeError
	switch {
	case errors.As(err, &resumeOutcome):
		return resumeOutcome.outcome, nil
	case errors.As(err, &refused):
		return worker.Failed(refused.kind, refused.message), nil
	case errors.Is(err, catalog.ErrInvalidArguments):
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, err.Error()), nil
	case err != nil:
		return store.ExecutionOutcome{}, err
	default:
		return worker.Succeeded(result, nil)
	}
}

// selectExecution chooses the context and every backend client from the admitted authority.
func (e *Executor) selectExecution(ctx context.Context, request store.ExecutionRequest) (context.Context, executionPeers, error) {
	if profile := request.ExecutionProfile; profile != nil {
		if RequiredServicePeers(e.group, request.Action.Name) == (ServicePeerRequirements{}) {
			return nil, executionPeers{}, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action does not support execution profiles")
		}
		switch profile.Mode {
		case executionprofile.CallerIdentity:
		case executionprofile.ActionService:
			if !e.SupportsExecutionProfile(request.Action.Name, profile.Mode) {
				return nil, executionPeers{}, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "the selected service profile is not configured")
			}
			return ctx, executionPeers{Peers: e.service, service: true}, nil
		default:
			return nil, executionPeers{}, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the stored execution profile mode is not supported")
		}
	}
	delegated, err := e.delegatedContext(ctx, request)
	return delegated, executionPeers{Peers: e.delegated}, err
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

func (e *Executor) dispatch(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	switch request.Action.Name {
	case contract.ActionListEnvironments:
		args, err := e.inputs.ListEnvironments.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		var pageToken string
		if args.PageToken != nil {
			pageToken = *args.PageToken
		}
		response, err := peers.Environment.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: uint32(args.Limit), PageToken: pageToken})
		if err != nil {
			return nil, readFailure("Environment Service", err)
		}
		return protoResult(response)
	case contract.ActionResumeEnvironment:
		args, err := e.inputs.ResumeEnvironment.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Environment.ResumeEnvironment(ctx, &environmentpb.ResumeEnvironmentRequest{
			Target: &identitypb.EnvironmentTarget{
				Namespace: args.Target.Namespace,
				Name:      args.Target.Name,
				Uid:       args.Target.UID,
			},
			ResumeToken: args.ResumeToken,
		})
		if err != nil {
			return nil, resumeWriteFailure(err)
		}
		return protoResult(response)
	case "get":
		switch e.group {
		case contract.GroupEnvironments:
			return e.getEnvironment(ctx, request, peers)
		case contract.GroupSessions:
			return e.getSession(ctx, request, peers)
		default:
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor does not expose %q", request.Action.Name)
		}
	case contract.ActionGetSessionSummary:
		return e.getSessionSummary(ctx, request, peers)
	case contract.ActionReadSessionEvents:
		return e.readSessionEvents(ctx, request, peers)
	case contract.ActionCreateSession:
		args, err := e.inputs.CreateSession.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		harness, err := args.Spec.Harness.Proto()
		if err != nil {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s", err)
		}
		if !strings.HasPrefix(args.Spec.Cwd, "/") {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "spec.cwd must be an absolute path")
		}
		identity, err := peers.sandboxIdentity(ctx, request, args.Target)
		if err != nil {
			return nil, err
		}
		request := &dispatcherpb.CreateSessionRequest{
			SessionId:   args.SessionID.String(),
			SetupScript: args.SetupScript,
			Identity:    identity,
			Spec: &sessionpb.SessionSpec{
				Model:           args.Spec.Model,
				Cwd:             strings.ReplaceAll(args.Spec.Cwd, "{session_id}", args.SessionID.String()),
				ReasoningEffort: args.Spec.ReasoningEffort, Instructions: args.AdditionalInstructions,
			},
		}
		target := &sessionpb.ExactEnvironment{Name: args.Target.Name, Uid: args.Target.UID}
		if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
			request.Spec.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: target}}}
		} else {
			request.Spec.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: target, Harness: harness}}}
		}
		response, err := peers.Dispatcher.CreateSession(ctx, request)
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("session", response.GetSession())
	case contract.ActionSubmitInput:
		args, err := e.inputs.SubmitInput.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		if err := peers.checkBrokeredTarget(ctx, args.Target); err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: args.Target.UID, Text: args.Text,
		})
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionObserveInput:
		args, err := e.inputs.ObserveInput.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		result, err := sessionclient.ObserveInput(ctx, peers.Dispatcher, peers.History, sessionclient.ObserveInputRequest{
			SessionID: args.SessionID.String(), CommandID: args.CommandID.String(), WaitSeconds: args.WaitSeconds, ResumeToken: args.ResumeToken,
		})
		if err != nil {
			if status.Code(err) == codes.NotFound {
				result.Dispatch.Kind = "not_observed"
				return result, nil
			}
			// Dispatcher lookup errors are source facts. History errors are captured separately inside
			// ObserveInput's observation projection and return without entering this error path.
			result.Dispatch.Kind = "partial"
			result.Dispatch.Error = sessionclient.NewSourceError(err)
			return result, nil
		}
		return result, nil
	case contract.ActionDispatcherSession:
		args, err := e.inputs.DispatcherSession.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: args.SessionID})
		return rpcReadResult("Session Dispatcher", response, err)
	case contract.ActionListSessions:
		args, err := e.inputs.ListSessions.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{Limit: args.Limit, PageToken: args.PageToken})
		return rpcReadResult("Session Dispatcher", response, err)
	case contract.ActionGetDispatch:
		args, err := e.inputs.GetDispatch.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: args.CommandID})
		return rpcReadResult("Session Dispatcher", response, err)
	case contract.ActionReadTurns:
		args, err := e.inputs.ReadTurns.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		var pageCursor string
		if args.PageCursor != nil {
			pageCursor = *args.PageCursor
		}
		page, err := sessionclient.ReadTurns(ctx, peers.History, sessionclient.ReadTurnsRequest{
			SessionID: args.SessionID, Count: uint32(args.Count), PageCursor: pageCursor,
		})
		if err != nil {
			if status.Code(err) == codes.InvalidArgument {
				return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "History rejected the Session page cursor or count")
			}
			// ReadTurns can return already projected turns alongside a context error. Its coverage
			// error belongs to History, so attach it there and keep the partial page.
			page.Error = sessionclient.NewSourceError(err)
		}
		return page, nil
	case contract.ActionCancelInput:
		args, err := e.inputs.CancelInput.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		receipt, err := peers.Dispatcher.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: args.CommandID.String()})
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND, "no input command exists for this command ID")
			}
			return nil, readFailure("Session Dispatcher", err)
		}
		dispatch := receipt.GetDispatch()
		if dispatch == nil || dispatch.GetCommandId() != args.CommandID.String() || dispatch.GetSessionId() != args.SessionID.String() {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND, "no input command belongs to the supplied Session")
		}
		if dispatch.GetOperation() != commandpb.Operation_OPERATION_SUBMIT_INPUT {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_NOT_INPUT, "command_id does not identify submitted input")
		}
		cancelled, err := peers.Dispatcher.CancelDispatch(ctx, &dispatcherpb.CancelDispatchRequest{CommandId: args.CommandID.String()})
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("dispatch", cancelled.GetDispatch())
	case contract.ActionInterruptTurn:
		args, err := e.inputs.InterruptTurn.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		if err := peers.checkBrokeredTarget(ctx, args.Target); err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: args.Target.UID, TurnId: args.TurnID,
		})
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionChangeModel:
		args, err := e.inputs.ChangeModel.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		if err := peers.checkBrokeredTarget(ctx, args.Target); err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ChangeModel(ctx, &dispatcherpb.ChangeModelRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: args.Target.UID, Model: args.Model,
		})
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionChangeEffort:
		args, err := e.inputs.ChangeEffort.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		if err := peers.checkBrokeredTarget(ctx, args.Target); err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: args.Target.UID, Effort: args.Effort,
		})
		if err != nil {
			return nil, writeFailure("Session Dispatcher", err)
		}
		return protoEnvelope("dispatch", response.GetDispatch())
	default:
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor does not expose %q", request.Action.Name)
	}
}

// checkBrokeredTarget rechecks the exact Environment before a direct Session command. The Dispatcher
// independently fences the write on the expected UID.
func (p executionPeers) checkBrokeredTarget(ctx context.Context, target contract.TargetRef) error {
	if !p.service {
		return nil
	}
	_, err := p.environmentDescriptor(ctx, target)
	return err
}

func (p executionPeers) environmentDescriptor(ctx context.Context, target contract.TargetRef) (*environmentpb.EnvironmentDescriptor, error) {
	response, err := p.Environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{Target: &identitypb.EnvironmentTarget{
		Namespace: target.Namespace, Name: target.Name, Uid: target.UID,
	}})
	if status.Code(err) == codes.NotFound {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "the exact environment incarnation is no longer available")
	}
	if err != nil {
		return nil, readFailure("Environment Service", err)
	}
	if p.service {
		confirmed := response.GetTarget()
		if confirmed.GetNamespace() != target.Namespace || confirmed.GetName() != target.Name || confirmed.GetUid() != target.UID {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "the Environment Service did not confirm the exact target incarnation")
		}
	}
	return response, nil
}

func (e *Executor) getEnvironment(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	args, err := e.inputs.GetEnvironment.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	response, err := peers.environmentDescriptor(ctx, args.Target)
	if err != nil {
		return nil, err
	}
	return protoResult(response)
}

// sandboxIdentity names the Identity the exact target Environment runs as. The Dispatcher rechecks
// the binding and incarnation when committing a new Session.
func (p executionPeers) sandboxIdentity(ctx context.Context, request store.ExecutionRequest, target contract.TargetRef) (*identitypb.Identity, error) {
	descriptor, err := p.environmentDescriptor(ctx, target)
	if err != nil {
		return nil, err
	}
	if !p.service {
		caller, ok := request.Caller.(store.IdentityCaller)
		if !ok {
			return nil, errors.New("the Action caller is not an Identity")
		}
		if descriptor.GetIdentityName() != caller.Identity.Name {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "a Session may only be created on a Sandbox that acts as the calling Identity")
		}
		return &identitypb.Identity{Name: caller.Identity.Name, Uid: caller.Identity.UID}, nil
	}
	name := descriptor.GetIdentityName()
	if name == "" || descriptor.GetObservedState().GetDeletionRequestedAt() != nil {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	response, err := p.Identities.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	if err != nil {
		return nil, readFailure("Policy Service", err)
	}
	identity := response.GetIdentity()
	record := identity.GetIdentity()
	if identity.GetDeletionTimestamp() != nil || record.GetName() != name || record.GetNamespace() != target.Namespace || record.GetUid() == "" {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	return &identitypb.Identity{Name: name, Uid: record.GetUid()}, nil
}

func (e *Executor) getSession(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	args, err := e.inputs.GetSession.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	snapshot, err := sessionclient.GetSession(ctx, peers.Dispatcher, peers.History, args.SessionID)
	if err != nil {
		// GetSession may return facts read before the context ended. Keep those facts and report
		// the aggregate interruption without misattributing it to either source.
		return sessionSnapshotResult{SessionSnapshot: snapshot, ReadError: sessionclient.NewSourceError(err)}, nil
	}
	return sessionSnapshotResult{SessionSnapshot: snapshot}, nil
}

type sessionSnapshotResult struct {
	sessionclient.SessionSnapshot
	ReadError *sessionclient.SourceError `json:"read_error,omitempty"`
}

type refusal struct {
	kind    action_servicepb.ExecutionErrorKind
	message string
}

type resumeOutcomeError struct {
	outcome store.ExecutionOutcome
}

func (e *resumeOutcomeError) Error() string { return "resume returned a terminal execution outcome" }

func (r *refusal) Error() string { return r.message }

func refuse(kind action_servicepb.ExecutionErrorKind, format string, args ...any) error {
	return &refusal{kind: kind, message: fmt.Sprintf(format, args...)}
}

func protoResult(message proto.Message) (json.RawMessage, error) {
	if message == nil {
		return nil, errors.New("backend returned no result message")
	}
	return protojson.MarshalOptions{UseProtoNames: true}.Marshal(message)
}

func protoEnvelope(field string, message proto.Message) (json.RawMessage, error) {
	encoded, err := protoResult(message)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]json.RawMessage{field: encoded})
}

// readFailure is safe to return as a failed Action because reads do not mutate backend state.
func readFailure(source string, err error) error {
	return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "%s read failed: %s", source, status.Convert(err).Code())
}

// writeFailure distinguishes explicit backend refusals from transport/deadline errors whose mutation outcome is unknown.
func writeFailure(source string, err error) error {
	converted := status.Convert(err)
	switch converted.Code() {
	case codes.InvalidArgument:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s rejected the request", source)
	case codes.NotFound:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "%s could not find the requested resource", source)
	case codes.AlreadyExists:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ID_REUSED, "%s reports that a caller ID was used for different work", source)
	case codes.PermissionDenied, codes.Unauthenticated:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED, "%s refused the request", source)
	case codes.FailedPrecondition:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "%s rejected the current resource state", source)
	case codes.ResourceExhausted:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CAPACITY_EXHAUSTED, "%s could not accept the request", source)
	default:
		return fmt.Errorf("%w: %s call outcome is unknown: %w", worker.ErrOutcomeUnknown, source, err)
	}
}

// resumeWriteFailure keeps the lifecycle protobuf details that explain a denial, a bounded retry, or an uncertain
// mutation. A refusal is a failed Execution; an unclassified status keeps the worker's execution_unknown semantics.
func resumeWriteFailure(err error) error {
	converted := status.Convert(err)
	classified := writeFailure("Environment Service", err)
	resume := &action_servicepb.ResumeFailure{GrpcCode: code.Code(converted.Code())}
	failure := &action_servicepb.ExecutionError{Detail: &action_servicepb.ExecutionError_Resume{Resume: resume}}
	state := store.ExecutionFailed
	var refused *refusal
	if errors.As(classified, &refused) {
		failure.Kind, failure.Message = refused.kind, refused.message
	} else {
		state = store.ExecutionUnknown
		failure.Kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN
		failure.Message = "resume outcome is unknown; not replayed"
	}
	for _, detail := range converted.Details() {
		switch typed := detail.(type) {
		case *environmentlifecyclepb.ResumeEligibility:
			resume.ResumeEligibility = typed
		case *environmentlifecyclepb.WakeAssessment:
			resume.WakeAssessment = typed
		}
	}
	return &resumeOutcomeError{outcome: store.ExecutionOutcome{State: state, Error: failure}}
}
