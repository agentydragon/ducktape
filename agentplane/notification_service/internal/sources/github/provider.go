package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/settings"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

var _ sources.Provider = (*Provider)(nil)

// Provider is GitHub as a subscription source: it authorizes a source when a subscription is created, and reads a
// due subscription's deliveries into its Session's mailbox.
//
// Every call to GitHub is made with no lock held. What a call learns is recorded on the shared row it refreshed,
// under a lease that an invalidating event or a takeover cancels, so that however many subscriptions need an
// answer, GitHub is asked once.
type Provider struct {
	client                *client.Client
	fanout                *fanout.Coordinator
	state                 *githubstate.State
	appID                 int64
	metrics               *reconciliationMetrics
	branchRefreshInterval time.Duration
	prRepairInterval      time.Duration
	prRequestSpacing      time.Duration
	prRequestBurst        int
}

func NewProvider(client *client.Client, coordinator *fanout.Coordinator, sharedState *githubstate.State, settings settings.Settings) (*Provider, error) {
	metrics, err := newDefaultReconciliationMetrics()
	if err != nil {
		return nil, fmt.Errorf("create GitHub reconciliation metrics: %w", err)
	}
	return &Provider{
		client: client, fanout: coordinator, state: sharedState, appID: settings.AppID,
		metrics:               metrics,
		branchRefreshInterval: time.Duration(settings.FreshnessSeconds) * time.Second,
		prRepairInterval:      settings.PRRepairInterval(),
		prRequestSpacing:      time.Hour / time.Duration(settings.PRAPIRequestsPerHour),
		prRequestBurst:        settings.PRAPIRequestBurst,
	}, nil
}

// Process reads the deliveries a due GitHub subscription is owed into the claimed Session's mailbox, one page at a time. It
// refreshes the access the subscription was authorized under, and the subject, first; if GitHub cannot be asked
// now, the source is deferred, and the cause shows on the shared row that failed rather than on the subscription.
func (p *Provider) Process(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) (result error) {
	started := time.Now()
	if p.metrics != nil {
		p.metrics.attempt(ctx, started, due.NextSourceCheckAt)
	}
	defer func() {
		outcome := reconciliationOutcome(ctx, result)
		if p.metrics != nil {
			p.metrics.finish(ctx, started, outcome)
		}
		if outcome == "error" {
			slog.WarnContext(ctx, "GitHub subscription reconciliation failed",
				"outcome", outcome,
				"error_type", fmt.Sprintf("%T", result),
				"duration_seconds", time.Since(started).Seconds(),
			)
		}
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
	prDelay := p.prRepairDelay(subject)
	if prDelay > 0 {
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
	var retryAt *time.Time

	// A commit of the subject in another repository is owed only under that repository's current grant.
	grants, err := p.state.RevisionGrants(ctx, binding.AppID, subject)
	if err != nil {
		return err
	}
	fences := []githubstate.AccessFence{base}
	for _, grant := range grants {
		fence, err := p.refreshAccess(ctx, grant)
		var deferred *githubstate.RefreshDeferredError
		if errors.As(err, &deferred) {
			// The page is made again once the grant may be refreshed.
			retryAt = earlierRetryAt(retryAt, &deferred.Until)
			continue
		}
		if err != nil {
			return err
		}
		fences = append(fences, fence)
	}
	repairAt, err := p.earliestFenceExpiry(ctx, fences)
	if err != nil {
		return err
	}
	retryAt = earlierRetryAt(retryAt, nextRepair(state.RetryAt, state.LastSuccessAt, prDelay))
	if source.BranchHeadObservationsSelected() {
		// Freshness alone is a cache bound. Schedule another source pass so a missing webhook cannot leave
		// an active branch subscription idle forever. Shared subject leases coalesce overlapping followers.
		nextBranchRefresh := state.LastSuccessAt.Add(p.branchRefreshInterval)
		retryAt = earlierRetryAt(retryAt, &nextBranchRefresh)
	}
	for _, selection := range []struct {
		event    githubmodel.EventName
		selected bool
	}{
		{githubmodel.EventCheckRun, source.CheckRunObservationsSelected()},
		{githubmodel.EventStatus, source.CommitStatusObservationsSelected()},
	} {
		if !selection.selected {
			continue
		}
		key := githubstate.CommitRefreshKey{
			AppID: p.appID, InstallationID: base.Key.InstallationID, Subject: subject, Event: selection.event,
		}
		resourceRetry, err := p.refreshCommitResource(ctx, key, fences)
		if err != nil {
			return err
		}
		retryAt = earlierRetryAt(retryAt, resourceRetry)
	}

	if reviewsSelected(source) {
		reviewRetry, err := p.refreshReviews(ctx, subject, base)
		if err != nil {
			return err
		}
		retryAt = earlierRetryAt(retryAt, reviewRetry)
	}

	deliveries, err := p.fanout.Deliveries(ctx, fanout.Match{
		SubscriptionID: due.ID, AppID: binding.AppID, Subject: subject,
		Filters: source.Filters(), Fences: fences,
		ObserveCheckRuns:      source.CheckRunObservationsSelected(),
		ObserveCommitStatuses: source.CommitStatusObservationsSelected(),
	})
	if err != nil {
		return err
	}
	return p.fanout.Record(ctx, claim, fanout.Recording{
		SubscriptionID: due.ID, Version: due.Version, Generation: due.Generation,
		Matched: deliveries, More: len(deliveries) == fanout.DeliveryPageSize,
		Fences: fences, Subject: subject, SubjectGeneration: state.Generation, RepairAt: repairAt, RetryAt: retryAt,
	})
}

// Each selected PR resource contributes its own retry deadline to reconciliation.
func (p *Provider) refreshResource(ctx context.Context, key githubstate.ResourceKey, subject githubstate.SubjectKey, refresh func(context.Context, githubstate.RefreshLease) error) (*time.Time, error) {
	lease, err := p.state.Acquire(ctx, key)
	if err == nil && lease != nil {
		err = refresh(p.budgetOperation(ctx), *lease)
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
	return nextRepair(status.RetryAt, status.LastSuccessAt, p.prRepairDelay(subject)), nil
}

func (p *Provider) earliestFenceExpiry(ctx context.Context, fences []githubstate.AccessFence) (time.Time, error) {
	var earliest time.Time
	for _, fence := range fences {
		validUntil, err := p.state.ValidUntil(ctx, fence.Key)
		if err != nil {
			return time.Time{}, err
		}
		if earliest.IsZero() || validUntil.Before(earliest) {
			earliest = validUntil
		}
	}
	return earliest, nil
}

func earlierRetryAt(a, b *time.Time) *time.Time {
	if b == nil || (a != nil && !b.Before(*a)) {
		return a
	}
	return b
}
