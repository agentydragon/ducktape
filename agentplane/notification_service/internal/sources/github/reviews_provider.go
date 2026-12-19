package github

import (
	"context"
	"slices"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

func reviewsSelected(source githubmodel.Source) bool {
	if _, ok := source.Subject.(githubmodel.PullRequestSubject); !ok {
		return false
	}
	return slices.ContainsFunc(source.Filters(), func(filter githubmodel.EventFilter) bool {
		return filter.Event == githubmodel.EventPullRequestReview
	})
}

// Review API failures have their own durable deadline and do not stop ordinary webhook or lifecycle delivery.
func (p *Provider) refreshReviews(ctx context.Context, subject githubstate.SubjectKey, fence githubstate.AccessFence, repairDelay time.Duration) (*time.Time, error) {
	key := githubstate.ReviewRefreshKey{AppID: p.appID, InstallationID: fence.Key.InstallationID, Subject: subject}
	return p.refreshResource(ctx, key, repairDelay, func(ctx context.Context, lease githubstate.RefreshLease) error {
		name, err := p.state.RepositoryName(ctx, subject.RepositoryID)
		if err != nil {
			return err
		}
		reviews, err := p.client.PullRequestReviews(ctx, name, int(githubstate.PRNumber(subject)), fence.Key.InstallationID)
		if err != nil {
			return p.refreshFailed(ctx, lease, err)
		}
		return p.state.CompleteReviews(ctx, lease, fence, reviews)
	})
}

// Only unfiltered comment categories select repair. Each endpoint owns its own
// lease and retry deadline, sharing the PR budget with reviews and checks.
func (p *Provider) refreshComments(ctx context.Context, subject githubstate.SubjectKey, fence githubstate.AccessFence, event githubmodel.EventName, repairDelay time.Duration) (*time.Time, error) {
	key := githubstate.CommentRefreshKey{
		ReviewRefreshKey: githubstate.ReviewRefreshKey{AppID: p.appID, InstallationID: fence.Key.InstallationID, Subject: subject},
		Event:            event,
	}
	return p.refreshResource(ctx, key, repairDelay, func(ctx context.Context, lease githubstate.RefreshLease) error {
		name, err := p.state.RepositoryName(ctx, subject.RepositoryID)
		if err != nil {
			return err
		}
		since, err := p.state.CommentSince(ctx, key, p.prRepairInterval)
		if err != nil {
			return err
		}
		comments, err := p.client.PullRequestComments(ctx, name, int(githubstate.PRNumber(subject)), key.InstallationID, event, since)
		if err != nil {
			return p.refreshFailed(ctx, lease, err)
		}
		count, err := p.state.CompleteComments(ctx, lease, fence, since, comments)
		if err == nil {
			p.metrics.comments(ctx, string(event), count)
		}
		return err
	})
}
