package github

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

var _ sources.Provider = (*Provider)(nil)

// Provider is GitHub as a subscription source: it authorizes a source when a subscription is created, and reads a
// due subscription's deliveries into its Session's mailbox.
//
// Every call to GitHub is made with no lock held. What a call learns is recorded on the shared row it refreshed,
// under a lease that an invalidating event or a takeover cancels, so that however many subscriptions need an
// answer, GitHub is asked once.
type Provider struct {
	client           *client.Client
	fanout           *fanout.Coordinator
	state            *githubstate.State
	appID            int64
	metrics          *reconciliationMetrics
	prRepairInterval time.Duration
	// closedPRRepairInterval spaces the repairs of merged and closed PRs.
	closedPRRepairInterval time.Duration
	prRequestSpacing       time.Duration
	prRequestBurst         int
	apiRetry               protosettings.Backoff
	failureRetry           protosettings.Backoff
}

func NewProvider(client *client.Client, coordinator *fanout.Coordinator, sharedState *githubstate.State, settings *notificationconfig.GitHubApp, failureRetry protosettings.Backoff) (*Provider, error) {
	metrics, err := newDefaultReconciliationMetrics()
	if err != nil {
		return nil, fmt.Errorf("create GitHub reconciliation metrics: %w", err)
	}
	return &Provider{
		client: client, fanout: coordinator, state: sharedState, appID: int64(settings.GetAppId()),
		metrics:                metrics,
		prRepairInterval:       durations.AppPRRepairInterval(settings),
		closedPRRepairInterval: durations.AppClosedPRRepairInterval(settings),
		prRequestSpacing:       time.Hour / time.Duration(settings.GetPrApiRequestsPerHour()),
		prRequestBurst:         int(settings.GetPrApiRequestBurst()),
		apiRetry:               durations.AppPRAPIRetry(settings),
		failureRetry:           failureRetry,
	}, nil
}

// Process reads the deliveries a due GitHub subscription is owed into the claimed Session's mailbox, one page at a time. It
// refreshes the access the subscription was authorized under, and the subject, first; if GitHub cannot be asked
// now, the source is deferred, and the cause shows on the shared row that failed rather than on the subscription.
func (p *Provider) Process(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) (result error) {
	started := time.Now()
	p.metrics.attempt(ctx, started, due.NextSourceCheckAt)
	defer func() {
		p.metrics.finish(ctx, started, reconciliationOutcome(ctx, result))
	}()

	source, sourceOK := due.Source.(sourceadapter.GitHubSource)
	state, stateOK := due.SourceState.(sourceadapter.GitHubDueState)
	if !sourceOK || !stateOK {
		return fmt.Errorf("subscription %s is not a bound GitHub subscription", due.ID)
	}
	if state.Access.AppID != p.appID {
		return &sources.ProviderError{Kind: model.FailureSourceChanged, Message: "GitHub App changed; recreate the subscription"}
	}
	err := p.reconcile(ctx, claim, due, source.Source, state.Access)
	var deferred *githubstate.RefreshDeferredError
	if errors.As(err, &deferred) {
		return &sources.ProviderDeferred{Until: deferred.Until}
	}
	return err
}

func (p *Provider) reconcile(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription, source githubmodel.Source, binding githubstate.AccessKey) error {
	subject, err := githubstate.NewSubjectKey(binding.RepositoryID, source.Subject)
	if err != nil {
		return err
	}
	if subject.Kind == "pull_request" {
		ctx = context.WithValue(ctx, prRequestBudgetKey{}, true)
	}
	base, err := p.refreshAccess(ctx, binding)
	if err != nil {
		return err
	}
	if err := p.refreshSubject(ctx, source, subject, base); err != nil {
		return err
	}
	state, err := p.state.Subject(ctx, subject)
	if err != nil {
		return err
	}
	if state.LastSuccessAt == nil {
		return &githubstate.RefreshDeferredError{Until: time.Now()}
	}
	// The subject refresh above has read the PR's state, so a reopen is seen before these deadlines are set.
	prDelay := p.prRepairDelay(subject, state.Closed)
	retryAt := nextRepair(state.RetryAt, state.LastSuccessAt, prDelay)
	if source.BranchHeadObservationsSelected() {
		// Freshness alone is a cache bound. Schedule another source pass so a missing webhook cannot leave
		// an active branch subscription idle forever. Shared subject leases coalesce overlapping followers.
		nextBranchRefresh := state.LastSuccessAt.Add(p.state.Freshness())
		retryAt = earlierRetryAt(retryAt, &nextBranchRefresh)
	}
	observations := source.CommitObservationSelection()
	for _, selection := range []struct {
		event    githubmodel.EventName
		selected bool
	}{
		{githubmodel.EventCheckRun, observations.CheckRuns},
		{githubmodel.EventStatus, observations.CommitStatuses},
	} {
		if !selection.selected {
			continue
		}
		key := githubstate.CommitRefreshKey{
			AppID: p.appID, InstallationID: base.Key.InstallationID, Subject: subject, Event: selection.event,
		}
		resourceRetry, err := p.refreshCommitResource(ctx, key, base, prDelay)
		if err != nil {
			return err
		}
		retryAt = earlierRetryAt(retryAt, resourceRetry)
	}

	if reviewsSelected(source) {
		reviewRetry, err := p.refreshReviews(ctx, subject, base, prDelay)
		if err != nil {
			return err
		}
		retryAt = earlierRetryAt(retryAt, reviewRetry)
	}

	for _, event := range source.CommentEvents() {
		commentRetry, err := p.refreshComments(ctx, subject, base, event, prDelay)
		if err != nil {
			return err
		}
		retryAt = earlierRetryAt(retryAt, commentRetry)
	}

	filters := source.Filters()
	deliveries, err := p.fanout.Deliveries(ctx, fanout.Match{
		SubscriptionID: due.ID, Subject: subject,
		Filters: filters, Fence: base,
		Observations: observations,
	})
	if err != nil {
		return err
	}
	return p.fanout.Record(ctx, claim, fanout.Recording{
		SubscriptionID: due.ID, Generation: due.Generation,
		Filters: filters, Matched: deliveries, More: len(deliveries) == fanout.DeliveryPageSize,
		Fence: base, Subject: subject, SubjectGeneration: state.Generation, RetryAt: retryAt,
	})
}

// Each selected PR resource contributes its own retry deadline to reconciliation.
func (p *Provider) refreshResource(ctx context.Context, key githubstate.ResourceKey, repairDelay time.Duration, refresh func(context.Context, githubstate.RefreshLease) error) (*time.Time, error) {
	lease, err := p.state.Acquire(ctx, key)
	if err == nil && lease != nil {
		err = refresh(p.budgetOperation(ctx, *lease), *lease)
	}
	var deferred *githubstate.RefreshDeferredError
	if errors.As(err, &deferred) {
		return &deferred.Until, nil
	}
	if err != nil {
		return nil, err
	}
	status, err := p.state.ResourceStatus(ctx, key)
	if err != nil || status == nil {
		return nil, err
	}
	if status.Failure != nil {
		return status.RetryAt, nil
	}
	return nextRepair(status.RetryAt, status.LastSuccessAt, repairDelay), nil
}

func earlierRetryAt(a, b *time.Time) *time.Time {
	if b == nil || (a != nil && !b.Before(*a)) {
		return a
	}
	return b
}
