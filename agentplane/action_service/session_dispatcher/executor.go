package sessions

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
)

func NewExecutor(delegated, service serviceexec.Peers, patternBudget time.Duration) (*serviceexec.Executor, error) {
	bindings, err := serviceexec.Bindings(delegated.Descriptor(&dispatcherpb.SessionDispatcherService_ServiceDesc), "sessions")
	if err != nil {
		return nil, err
	}
	watch, err := contract.GitHubWatch(patternBudget)
	if err != nil {
		return nil, err
	}
	actions := map[string]catalog.ActionDefinition{watch.Name(): watch.Definition()}
	base := serviceexec.New(delegated, service, RequiredServicePeers, actions, func(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
		args, err := watch.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		return githubWatch(ctx, peers, args)
	})
	return serviceexec.AddBindings(base, patternBudget, bindings, func(p serviceexec.SelectedPeers) grpc.ClientConnInterface { return p.Dispatcher })
}

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	if action == contract.ActionGitHubWatch {
		return serviceexec.ServicePeerRequirements{CallerOnly: true}
	}
	return serviceexec.ServicePeerRequirements{Dispatcher: true}
}

// TODO: Split get_github_watch into generated PR and branch reads once the Observer
// can verify the delegated caller's active subscription and match the observed subject.
// A subscription ID alone must never authorize either read.
func githubWatch(ctx context.Context, peers serviceexec.SelectedPeers, args contract.GitHubWatchArgs) (any, error) {
	if peers.Service || peers.Dispatcher == nil || peers.Observations == nil {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "GitHub watch reads require caller delegation and GitHub Observer")
	}
	id := args.SubscriptionID.String()
	read, err := dispatcherpb.NewSessionDispatcherServiceClient(peers.Dispatcher).GetSubscription(ctx, &dispatcherpb.GetSubscriptionRequest{SessionId: args.SessionID, SubscriptionId: id})
	if err != nil {
		return serviceexec.RPCReadResult("Session Dispatcher", nil, err)
	}
	sub := read.GetSubscription()
	if sub.GetSessionId() != args.SessionID || sub.GetSubscriptionId() != id || sub.GetCancelled() || !sub.GetAccepted() || !sub.GetExpiresAt().AsTime().After(time.Now()) {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "no active watch")
	}
	return readObservation(ctx, peers, sub)
}

func readObservation(ctx context.Context, peers serviceexec.SelectedPeers, sub *dispatcherpb.MailboxSubscription) (any, error) {
	id := sub.GetSubscriptionId()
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
