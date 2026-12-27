package sessiondispatcher

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/environments"
	envcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type executor struct{ inputs contract.Inputs }

func NewExecutor(delegated, service serviceexec.Peers, patternBudget time.Duration) (*serviceexec.Executor, error) {
	inputs, err := contract.NewInputs(patternBudget)
	if err != nil {
		return nil, err
	}
	e := executor{inputs: inputs}
	return serviceexec.New(delegated, service, RequiredServicePeers, inputs.SessionActions(), e.dispatch), nil
}

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	switch action {
	case contract.ActionGitHubWatch:
		return serviceexec.ServicePeerRequirements{CallerOnly: true}
	case contract.ActionCreateSession:
		return serviceexec.ServicePeerRequirements{Environment: true, Dispatcher: true, Identities: true}
	case contract.ActionAttachSession:
		return serviceexec.ServicePeerRequirements{Environment: true, Dispatcher: true}
	case contract.ActionSubmitInput, contract.ActionInterruptTurn, contract.ActionChangeModel, contract.ActionChangeEffort:
		return serviceexec.ServicePeerRequirements{Dispatcher: true}
	case contract.ActionCancelInput, contract.ActionDispatcherSession, contract.ActionGetDispatch, contract.ActionListSessions:
		return serviceexec.ServicePeerRequirements{Dispatcher: true}
	}
	return serviceexec.ServicePeerRequirements{}
}

func (e *executor) dispatch(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	switch request.Action.Name {
	case contract.ActionCreateSession:
		args, err := e.inputs.CreateSession.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		harness, err := args.Spec.Harness.Proto()
		if err != nil {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s", err)
		}
		if !strings.HasPrefix(args.Spec.Cwd, "/") {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "spec.cwd must be an absolute path")
		}
		identity, err := environmentIdentity(ctx, peers, request, args.Target, args.ExecutionIdentity)
		if err != nil {
			return nil, err
		}
		target := &sessionpb.ExactEnvironment{Name: args.Target.Name, Uid: args.Target.UID}
		request := &dispatcherpb.CreateSessionRequest{
			SessionId:   args.SessionID.String(),
			SetupScript: args.SetupScript,
			Identity:    identity,
			Spec: &sessionpb.SessionSpec{
				Placement:       sessionplacement.ForHarness(harness, target),
				Model:           args.Spec.Model,
				Cwd:             strings.ReplaceAll(args.Spec.Cwd, "{session_id}", args.SessionID.String()),
				ReasoningEffort: args.Spec.ReasoningEffort, Instructions: args.AdditionalInstructions,
			},
		}
		response, err := peers.Dispatcher.CreateSession(ctx, request)
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("session", response.GetSession())
	case contract.ActionAttachSession:
		args, err := e.inputs.AttachSession.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		if args.Name == "" {
			destination, err := environments.Descriptor(ctx, peers, envcontract.TargetRef{UID: args.UID.String()})
			if err != nil {
				return nil, err
			}
			args.Name = destination.GetName()
		}
		response, err := peers.Dispatcher.AttachSession(ctx, &dispatcherpb.AttachSessionRequest{
			SessionId: args.SessionID.String(), ExpectedGeneration: args.Generation,
			Destination: &sessionpb.ExactEnvironment{Name: args.Name, Uid: args.UID.String()},
		})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("session", response.GetSession())
	case contract.ActionSubmitInput:
		args, err := e.inputs.SubmitInput.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), Text: args.Text,
		})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionDispatcherSession:
		args, err := e.inputs.DispatcherSession.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: args.SessionID})
		return serviceexec.RPCReadResult("Session Dispatcher", response, err)
	case contract.ActionListSessions:
		args, err := e.inputs.ListSessions.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{Limit: args.Limit, PageToken: args.PageToken})
		return serviceexec.RPCReadResult("Session Dispatcher", response, err)
	case contract.ActionGitHubWatch:
		args, err := e.inputs.GitHubWatch.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		return githubWatch(ctx, peers, args)
	case contract.ActionGetDispatch:
		args, err := e.inputs.GetDispatch.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: args.CommandID})
		return serviceexec.RPCReadResult("Session Dispatcher", response, err)
	case contract.ActionCancelInput:
		args, err := e.inputs.CancelInput.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		receipt, err := peers.Dispatcher.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: args.CommandID.String()})
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND, "no input command exists for this command ID")
			}
			return nil, serviceexec.ReadFailure("Session Dispatcher", err)
		}
		dispatch := receipt.GetDispatch()
		if dispatch == nil || dispatch.GetCommandId() != args.CommandID.String() || dispatch.GetSessionId() != args.SessionID.String() {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND, "no input command belongs to the supplied Session")
		}
		if dispatch.GetOperation() != commandpb.Operation_OPERATION_SUBMIT_INPUT {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_NOT_INPUT, "command_id does not identify submitted input")
		}
		cancelled, err := peers.Dispatcher.CancelDispatch(ctx, &dispatcherpb.CancelDispatchRequest{CommandId: args.CommandID.String()})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("dispatch", cancelled.GetDispatch())
	case contract.ActionInterruptTurn:
		args, err := e.inputs.InterruptTurn.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), TurnId: args.TurnID,
		})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionChangeModel:
		args, err := e.inputs.ChangeModel.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ChangeModel(ctx, &dispatcherpb.ChangeModelRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), Model: args.Model,
		})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("dispatch", response.GetDispatch())
	case contract.ActionChangeEffort:
		args, err := e.inputs.ChangeEffort.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		response, err := peers.Dispatcher.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{
			CommandId: args.CommandID.String(), SessionId: args.SessionID.String(), Effort: args.Effort,
		})
		if err != nil {
			return nil, serviceexec.WriteFailure("Session Dispatcher", err)
		}
		return serviceexec.ProtoEnvelope("dispatch", response.GetDispatch())
	default:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor does not expose %q", request.Action.Name)
	}
}

// environmentIdentity names the Identity the exact target Environment runs as. The Dispatcher rechecks
// the binding and incarnation when committing a new Session.
func environmentIdentity(ctx context.Context, p serviceexec.SelectedPeers, request store.ExecutionRequest, target envcontract.TargetRef, named *contract.ExecutionIdentity) (*identitypb.Identity, error) {
	// Dispatcher validates the exact placement and execution Identity at commit.
	// No additional Environment read grant is needed for an explicit pair.
	if named != nil && !p.Service {
		return &identitypb.Identity{Name: named.Name, Uid: named.UID.String()}, nil
	}
	descriptor, err := environments.Descriptor(ctx, p, target)
	if err != nil {
		return nil, err
	}
	if !p.Service {
		caller, ok := request.Caller.(store.IdentityCaller)
		if !ok {
			return nil, errors.New("the Action caller is not an Identity")
		}
		if descriptor.GetIdentityName() != caller.Identity.Name || descriptor.GetIdentityUid() != caller.Identity.UID {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "a Session may only be created on a Sandbox that acts as the calling Identity")
		}
		return &identitypb.Identity{Name: caller.Identity.Name, Uid: caller.Identity.UID}, nil
	}
	name := descriptor.GetIdentityName()
	if name == "" || descriptor.GetIdentityUid() == "" || descriptor.GetObservedState().GetDeletionRequestedAt() != nil {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	response, err := p.Identities.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	if err != nil {
		return nil, serviceexec.ReadFailure("Policy Service", err)
	}
	identity := response.GetIdentity()
	record := identity.GetIdentity()
	if identity.GetDeletionTimestamp() != nil || record.GetName() != name || record.GetUid() != descriptor.GetIdentityUid() {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment has no live execution Identity")
	}
	if named != nil && (named.Name != "" && named.Name != name || named.UID.String() != record.GetUid()) {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "the target Environment does not run as the requested Identity")
	}
	return &identitypb.Identity{Name: name, Uid: record.GetUid()}, nil
}

// githubWatch requires the caller Identity. Dispatcher authorizes the recorded
// Identity; only the separate Observer connection uses the Actions SVID.
func githubWatch(ctx context.Context, peers serviceexec.SelectedPeers, args contract.GitHubWatchArgs) (any, error) {
	if peers.Service || peers.Dispatcher == nil || peers.Observations == nil {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "GitHub watch reads require caller delegation and GitHub Observer")
	}
	id := args.SubscriptionID.String()
	read, err := peers.Dispatcher.GetSubscription(ctx, &dispatcherpb.GetSubscriptionRequest{SessionId: args.SessionID, SubscriptionId: id})
	if err != nil {
		return serviceexec.RPCReadResult("Session Dispatcher", nil, err)
	}
	sub := read.GetSubscription()
	if sub.GetSessionId() != args.SessionID || sub.GetSubscriptionId() != id || sub.GetCancelled() || !sub.GetAccepted() || !sub.GetExpiresAt().AsTime().After(time.Now()) {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "no active watch")
	}
	source := sub.GetSource().GetGithub()
	subject := source.GetSubject()
	switch {
	case subject.GetPullRequest() != nil:
		observed, err := peers.Observations.GetPullRequest(ctx, &readspb.GetPullRequestRequest{SubscriptionId: id})
		if err != nil {
			return serviceexec.RPCReadResult("GitHub Observer", nil, err)
		}
		pr := observed.GetPullRequest()
		if strings.EqualFold(pr.GetRepository(), source.GetRepository()) && pr.GetNumber() == int64(subject.GetPullRequest().GetNumber()) {
			return serviceexec.ProtoEnvelope("pull_request", pr)
		}
	case subject.GetBranch() != nil:
		observed, err := peers.Observations.GetBranch(ctx, &readspb.GetBranchRequest{SubscriptionId: id})
		if err != nil {
			return serviceexec.RPCReadResult("GitHub Observer", nil, err)
		}
		branch := observed.GetBranch()
		if strings.EqualFold(branch.GetRepository(), source.GetRepository()) && branch.GetBranch() == subject.GetBranch().GetName() {
			return serviceexec.ProtoEnvelope("branch", branch)
		}
	default:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "expected a GitHub pull request or branch subscription")
	}
	return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "GitHub observation does not match the watch")
}
