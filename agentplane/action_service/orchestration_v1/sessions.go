package orchestrationv1

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// createSession asks Dispatcher to create a Session and returns its current resource state.
// As in App creation, `{session_id}` in the working directory becomes the Session's ID.
func (e *Executor) createSession(ctx context.Context, backend backendClients, caller store.Caller, args contract.CreateSessionArgs) (json.RawMessage, error) {
	environment, err := e.requireSandbox(ctx, backend, args.Sandbox)
	if err != nil {
		return nil, err
	}
	identity, err := e.sandboxIdentity(ctx, backend, caller, args.Sandbox.Name, environment)
	if err != nil {
		return nil, err
	}
	request := &dispatcherpb.CreateSessionRequest{
		SessionId: args.SessionID.String(), SetupScript: args.SetupScript, Identity: identity,
		Spec: &sessionpb.SessionSpec{
			Model:           args.Spec.Model,
			Cwd:             strings.ReplaceAll(args.Spec.Cwd, "{session_id}", args.SessionID.String()),
			ReasoningEffort: args.Spec.ReasoningEffort, Instructions: args.Spec.Instructions,
		},
	}
	target := &sessionpb.ExactEnvironment{Name: args.Sandbox.Name, Uid: string(args.Sandbox.UID)}
	harness := sessionpb.Harness(sessionpb.Harness_value[string(args.Spec.Harness)])
	if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
		request.Spec.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: target}}}
	} else {
		request.Spec.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: target, Harness: harness}}}
	}
	response, err := backend.dispatcher.CreateSession(ctx, request)
	if err != nil {
		return nil, dispatcherError(err)
	}
	return protoResult(response.GetSession())
}

// sandboxIdentity is the exact Identity incarnation the named Sandbox's Environment names now, which is the Identity a
// Session created on it runs as. The Dispatcher checks the same fact again; this read only names it.
func (e *Executor) sandboxIdentity(ctx context.Context, backend backendClients, caller store.Caller, sandbox string, environment *environmentpb.EnvironmentDescriptor) (*identitypb.Identity, error) {
	if environment.IdentityName == nil {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "Sandbox %q names no Identity to run a Session as", sandbox)
	}
	name := environment.GetIdentityName()
	if backend.callerIdentity != nil {
		if name != backend.callerIdentity.GetName() {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "a caller_identity profile may create a Session only on a Sandbox that acts as the calling Identity")
		}
		identityCaller, ok := caller.(store.IdentityCaller)
		if !ok || identityCaller.Identity.Name != name || identityCaller.Identity.UID != backend.callerIdentity.GetUid() {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, "the admitted caller Identity is incomplete or changed")
		}
		// Dispatcher rechecks that this exact Identity is still the Sandbox's live execution Identity and that the
		// caller has bind_session before it accepts or materializes the new Session.
		return &identitypb.Identity{Name: name, Uid: backend.callerIdentity.GetUid()}, nil
	}
	response, err := e.policy.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
	if err != nil {
		return nil, policyError("reading the Identity of Sandbox "+sandbox, err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED)
	}
	identity := response.GetIdentity()
	if identity.GetDeletionTimestamp() != nil || identity.GetIdentity().GetUid() == "" {
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "Identity %q of Sandbox %q is being deleted", name, sandbox)
	}
	return &identitypb.Identity{Name: name, Uid: identity.GetIdentity().GetUid()}, nil
}

// submitInput queues user text for a Session and answers with its Dispatch.
func (e *Executor) submitInput(ctx context.Context, backend backendClients, args contract.SubmitInputArgs) (json.RawMessage, error) {
	if _, err := e.requireSandbox(ctx, backend, args.Sandbox); err != nil {
		return nil, err
	}
	response, err := backend.dispatcher.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
		CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: string(args.Sandbox.UID), Text: args.Text,
	})
	if err != nil {
		return nil, dispatcherError(err)
	}
	return protoResult(response.GetDispatch())
}

// interruptTurn queues an exact-turn interrupt and answers with its Dispatch.
func (e *Executor) interruptTurn(ctx context.Context, backend backendClients, args contract.InterruptTurnArgs) (json.RawMessage, error) {
	if _, err := e.requireSandbox(ctx, backend, args.Sandbox); err != nil {
		return nil, err
	}
	answer, err := backend.dispatcher.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{
		CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: string(args.Sandbox.UID), TurnId: args.TurnID,
	})
	if err != nil {
		return nil, dispatcherError(err)
	}
	return protoResult(answer.GetDispatch())
}

// changeModel queues a Session model change and answers with its Dispatch.
func (e *Executor) changeModel(ctx context.Context, backend backendClients, args contract.ChangeModelArgs) (json.RawMessage, error) {
	if _, err := e.requireSandbox(ctx, backend, args.Sandbox); err != nil {
		return nil, err
	}
	response, err := backend.dispatcher.ChangeModel(ctx, &dispatcherpb.ChangeModelRequest{
		CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: string(args.Sandbox.UID), Model: args.Model,
	})
	if err != nil {
		return nil, dispatcherError(err)
	}
	return protoResult(response.GetDispatch())
}

// changeReasoningEffort queues a Session reasoning-effort change and answers with its Dispatch.
func (e *Executor) changeReasoningEffort(ctx context.Context, backend backendClients, args contract.ChangeReasoningEffortArgs) (json.RawMessage, error) {
	if _, err := e.requireSandbox(ctx, backend, args.Sandbox); err != nil {
		return nil, err
	}
	response, err := backend.dispatcher.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{
		CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), ExpectedSandboxUid: string(args.Sandbox.UID), Effort: args.Effort,
	})
	if err != nil {
		return nil, dispatcherError(err)
	}
	return protoResult(response.GetDispatch())
}

// requireSandbox reads the named incarnation through EnvironmentService, refusing a Sandbox that is gone or is another
// incarnation. A grant is pinned to one incarnation; commands and sessions pass its UID to the Dispatcher, which checks
// the current UID too.
func (e *Executor) requireSandbox(ctx context.Context, backend backendClients, ref contract.SandboxRef) (*environmentpb.EnvironmentDescriptor, error) {
	environment, err := backend.environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		Target: &identitypb.EnvironmentTarget{Namespace: e.binding.Namespace, Name: ref.Name, Uid: string(ref.UID)},
	})
	switch {
	case err == nil:
		return environment, nil
	case status.Code(err) != codes.NotFound:
		return nil, environmentError("reading the Sandbox", err)
	}
	// GetEnvironment does not tell a same-name replacement from no Sandbox at all.
	replaced, err := e.anyEnvironmentFrom(ctx, backend.environment, func(environment *environmentpb.EnvironmentDescriptor) bool {
		return environment.GetTarget().GetName() == ref.Name
	})
	switch {
	case err != nil:
		return nil, environmentError("listing Sandboxes", err)
	case replaced:
		return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_REPLACED, "Sandbox %q is no longer the incarnation %s", ref.Name, ref.UID)
	}
	return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND, "no Sandbox named %q exists", ref.Name)
}

// environmentPage is how many Environments one ListEnvironments call asks for, the most EnvironmentService answers.
const environmentPage = 100

// anyEnvironment reports whether any Environment EnvironmentService lists matches, reading page after page until one
// does or none is left.
func (e *Executor) anyEnvironment(ctx context.Context, match func(*environmentpb.EnvironmentDescriptor) bool) (bool, error) {
	return e.anyEnvironmentFrom(ctx, e.environment, match)
}

func (e *Executor) anyEnvironmentFrom(ctx context.Context, environmentClient environmentpb.EnvironmentServiceClient, match func(*environmentpb.EnvironmentDescriptor) bool) (bool, error) {
	request := &environmentpb.ListEnvironmentsRequest{Limit: environmentPage}
	for {
		page, err := environmentClient.ListEnvironments(ctx, request)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(page.GetItems(), match) {
			return true, nil
		}
		if request.PageToken = page.GetNextPageToken(); request.PageToken == "" {
			return false, nil
		}
	}
}

// environmentError is err from EnvironmentService as the attempt's outcome. A request it refused had no effect, and is
// a refusal; any other failure leaves the attempt's outcome unknown, even a read's, as an attempt that has written can
// stop at a later read.
func environmentError(doing string, err error) error {
	switch refused := status.Convert(err); refused.Code() {
	case codes.InvalidArgument, codes.PermissionDenied, codes.Unauthenticated:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "%s: %s", doing, refused.Message())
	}
	return fmt.Errorf("%w: %s: %w", worker.ErrOutcomeUnknown, doing, err)
}

// dispatcherError is err from the Session Dispatcher as the attempt's outcome. A call the Dispatcher refused, or one
// never sent, had no effect and is a refusal; any other failure leaves the outcome unknown.
func dispatcherError(err error) error {
	if bearer.IsTokenFileError(err) {
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_DISPATCHER_UNREACHABLE, "the Session Dispatcher was not called: %v", err)
	}
	refused := status.Convert(err)
	switch refused.Code() {
	case codes.NotFound:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND, "%s", refused.Message())
	case codes.AlreadyExists:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ID_REUSED, "%s", refused.Message())
	case codes.InvalidArgument:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s", refused.Message())
	case codes.FailedPrecondition:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "%s", refused.Message())
	case codes.PermissionDenied, codes.Unauthenticated:
		return refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_DISPATCHER_REFUSED, "%s", refused.Message())
	}
	return fmt.Errorf("%w: Session Dispatcher: %w", worker.ErrOutcomeUnknown, err)
}

// protoResult is message as an Action result, a JSON object with the proto field names.
func protoResult(message proto.Message) (json.RawMessage, error) {
	return protojson.MarshalOptions{UseProtoNames: true}.Marshal(message)
}
