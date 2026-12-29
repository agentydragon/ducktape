package github

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

// Each commit resource has its own deadline and error state. Pending mergeability retries do not accelerate
// either read, and a classified failure in one resource does not stop the other's observations or raw activity.
func (p *Provider) refreshCommitResource(ctx context.Context, key githubstate.CommitRefreshKey, base githubstate.AccessFence, repairDelay time.Duration) (deadline, error) {
	return p.refreshResource(ctx, key, repairDelay, func(ctx context.Context, lease githubstate.RefreshLease) error {
		switch key.Event {
		case githubmodel.EventCheckRun:
			return refreshCommitObservations(ctx, p, key, lease, base, p.client.CheckRuns, p.state.CompleteCheckRuns)
		case githubmodel.EventStatus:
			return refreshCommitObservations(ctx, p, key, lease, base, p.client.CommitStatuses, p.state.CompleteCommitStatuses)
		default:
			return fmt.Errorf("unsupported commit resource %q", key.Event)
		}
	})
}

// The lease pins the PR head. Read that SHA through the subscribed repository even on a cross-repository PR.
func refreshCommitObservations[T any](ctx context.Context, p *Provider, key githubstate.CommitRefreshKey, lease githubstate.RefreshLease, base githubstate.AccessFence,
	read func(context.Context, observation.HeadRevision, int64) ([]T, error),
	complete func(context.Context, githubstate.RefreshLease, githubstate.AccessFence, []T) error,
) error {
	name, err := p.state.RepositoryName(ctx, key.Subject.RepositoryID)
	if err != nil {
		return p.refreshFailed(ctx, lease, err)
	}
	revision := observation.HeadRevision{Repository: observation.Repository{ID: key.Subject.RepositoryID, Name: name}, SHA: lease.HeadSHA}
	observations, err := read(ctx, revision, key.InstallationID)
	if err != nil {
		return p.refreshFailed(ctx, lease, err)
	}
	return complete(ctx, lease, base, observations)
}
