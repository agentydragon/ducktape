package github

import (
	"context"
	"fmt"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

// Each commit resource has its own deadline and error state. Pending mergeability retries do not accelerate
// either read, and a classified failure in one resource does not stop the other's observations or raw activity.
func (p *Provider) refreshCommitResource(ctx context.Context, key githubstate.CommitRefreshKey, fences []githubstate.AccessFence) (*time.Time, error) {
	return p.refreshResource(ctx, key, key.Subject, func(ctx context.Context, lease githubstate.RefreshLease) error {
		switch key.Event {
		case githubmodel.EventCheckRun:
			return refreshCommitObservations(ctx, p, key, lease, fences, p.client.CheckRuns, p.state.CompleteCheckRuns)
		case githubmodel.EventStatus:
			return refreshCommitObservations(ctx, p, key, lease, fences, p.client.CommitStatuses, p.state.CompleteCommitStatuses)
		default:
			return fmt.Errorf("unsupported commit resource %q", key.Event)
		}
	})
}

// Read every covered copy of the head before committing any observations under this resource's lease.
func refreshCommitObservations[T any](ctx context.Context, p *Provider, key githubstate.CommitRefreshKey, lease githubstate.RefreshLease, fences []githubstate.AccessFence,
	read func(context.Context, githubmodel.HeadRevision, int64) ([]T, error),
	complete func(context.Context, githubstate.RefreshLease, []githubstate.AccessFence, []T) error,
) error {
	revisions, err := p.state.CommitTargets(ctx, key.Subject)
	if err != nil {
		return p.refreshFailed(ctx, lease, err)
	}
	var observations []T
	for _, revision := range revisions {
		installation, ok := key.InstallationFor(revision.Repository.ID, fences)
		if !ok {
			continue
		}
		batch, err := read(ctx, revision, installation)
		if err != nil {
			return p.refreshFailed(ctx, lease, err)
		}
		observations = append(observations, batch...)
	}
	return complete(ctx, lease, fences, observations)
}
