package orchestrationv1

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// submitInput queues user text for a Session and answers with its Dispatch.
func (e *Executor) submitInput(ctx context.Context, backend backendClients, args contract.SubmitInputArgs) (json.RawMessage, error) {
	if err := e.checkCommandPlacement(ctx, backend, args.Sandbox, args.SessionID.String()); err != nil {
		return nil, err
	}
	return dispatchResult(backend.dispatcher.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
		CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), Text: args.Text,
	}))
}

func dispatchResult(response interface{ GetDispatch() *dispatcherpb.Dispatch }, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, dispatcherError(err)
	}
	return serviceexec.ProtoResult(response.GetDispatch())
}

// requireSandbox reads the named incarnation through EnvironmentService, refusing a Sandbox that is gone or is another
// incarnation. A grant is pinned to one incarnation; commands and sessions pass its UID to the Dispatcher, which checks
// the current UID too.
func (e *Executor) requireSandbox(ctx context.Context, backend backendClients, ref contract.SandboxRef) (*environmentpb.EnvironmentDescriptor, error) {
	environment, err := backend.environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		Environment: &environmentpb.EnvironmentSelector{Uid: string(ref.UID)},
	})
	switch {
	case err == nil:
		target := environment.GetTarget()
		if target.GetUid() == string(ref.UID) && target.GetNamespace() == e.binding.Namespace && (ref.Name == "" || target.GetName() == ref.Name) {
			return environment, nil
		}
	case status.Code(err) != codes.NotFound:
		return nil, environmentError("reading the Sandbox", err)
	}
	if ref.Name == "" {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND, "no Sandbox with UID %s exists", ref.UID)
	}
	// GetEnvironment does not tell a same-name replacement from no Sandbox at all.
	replaced, err := e.anyEnvironmentFrom(ctx, backend.environment, func(environment *environmentpb.EnvironmentDescriptor) bool {
		return environment.GetTarget().GetName() == ref.Name
	})
	switch {
	case err != nil:
		return nil, environmentError("listing Sandboxes", err)
	case replaced:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_REPLACED, "Sandbox %q is no longer the incarnation %s", ref.Name, ref.UID)
	}
	return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND, "no Sandbox named %q exists", ref.Name)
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
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "%s: %s", doing, refused.Message())
	}
	return fmt.Errorf("%w: %s: %w", worker.ErrOutcomeUnknown, doing, err)
}

// dispatcherError is err from the Session Dispatcher as the attempt's outcome. A call the Dispatcher refused, or one
// never sent, had no effect and is a refusal; any other failure leaves the outcome unknown.
func dispatcherError(err error) error {
	if bearer.IsTokenFileError(err) {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_DISPATCHER_UNREACHABLE, "the Session Dispatcher was not called: %v", err)
	}
	refused := status.Convert(err)
	switch refused.Code() {
	case codes.NotFound:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND, "%s", refused.Message())
	case codes.AlreadyExists:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ID_REUSED, "%s", refused.Message())
	case codes.InvalidArgument:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s", refused.Message())
	case codes.FailedPrecondition:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "%s", refused.Message())
	case codes.PermissionDenied, codes.Unauthenticated:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_DISPATCHER_REFUSED, "%s", refused.Message())
	}
	return fmt.Errorf("%w: Session Dispatcher: %w", worker.ErrOutcomeUnknown, err)
}

// Previously approved broker requests name an exact Sandbox. Verify that
// restriction against the immutable Session placement before issuing a command.
func (e *Executor) checkCommandPlacement(ctx context.Context, backend backendClients, ref contract.SandboxRef, id string) error {
	if _, err := e.requireSandbox(ctx, backend, ref); err != nil {
		return err
	}
	session, err := backend.dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id})
	if err != nil {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_READ_FAILED, "reading the Session Dispatcher: %v", err)
	}
	placement := sessionplacement.Target(session.GetSession().GetPlacement())
	if ref.Name != "" && placement.GetName() != ref.Name || placement.GetUid() != string(ref.UID) {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SESSION_NOT_FOUND, "Session does not belong to the approved Sandbox")
	}
	return nil
}
