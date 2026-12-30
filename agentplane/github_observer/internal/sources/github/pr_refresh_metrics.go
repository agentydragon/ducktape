package github

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	pendingPairsMetric            = "agentplane_github_observer_mergeability_pending"
	oldestPendingMetric           = "agentplane_github_observer_mergeability_oldest_pending_seconds"
	prRefreshOutstandingMetric    = "agentplane_github_observer_pr_refresh_outstanding"
	prRefreshOldestSuccessMetric  = "agentplane_github_observer_pr_refresh_oldest_success_seconds"
	prRefreshWithoutSuccessMetric = "agentplane_github_observer_pr_refresh_without_success"
	prAPIBudgetLagMetric          = "agentplane_github_observer_pr_api_budget_lag_seconds"
)

// RegisterPRRefreshMetrics samples the same shared rows on every replica.
// Unregister the callback before closing the database.
func (p *Provider) RegisterPRRefreshMetrics(meter metric.Meter) (metric.Registration, error) {
	outstanding, err := meter.Int64ObservableGauge(prRefreshOutstandingMetric,
		metric.WithDescription("Selected active PR resources that need a successful refresh."),
		metric.WithUnit("{resource}"),
	)
	if err != nil {
		return nil, err
	}
	oldestSuccess, err := meter.Float64ObservableGauge(prRefreshOldestSuccessMetric,
		metric.WithDescription("Age of the oldest retained successful refresh among selected active PR resources."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, err
	}
	withoutSuccess, err := meter.Int64ObservableGauge(prRefreshWithoutSuccessMetric,
		metric.WithDescription("Selected active PR resources with no retained successful refresh."),
		metric.WithUnit("{resource}"),
	)
	if err != nil {
		return nil, err
	}
	budgetLag, err := meter.Float64ObservableGauge(prAPIBudgetLagMetric,
		metric.WithDescription("How far the App's PR API budget clock runs ahead of now: seconds of requests already queued, 0 when idle."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, err
	}
	pending, err := meter.Int64ObservableGauge(pendingPairsMetric,
		metric.WithDescription("Distinct actively followed open PR pairs awaiting their first conclusive mergeability result."))
	if err != nil {
		return nil, err
	}
	oldestPending, err := meter.Float64ObservableGauge(oldestPendingMetric,
		metric.WithDescription("Age of the oldest actively followed open PR pair awaiting mergeability."), metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		if lag, err := p.state.PRAPIBudgetLag(ctx, p.appID); err != nil {
			slog.WarnContext(ctx, "cannot sample GitHub PR API budget lag", "error", err)
		} else {
			observer.ObserveFloat64(budgetLag, lag.Seconds())
		}
		sample, err := p.state.PRRefreshHealth(ctx, p.appID, selectedPRResources)
		if err != nil {
			// A partial scrape would mix snapshots or preserve stale series. Omit this callback's observations instead.
			slog.WarnContext(ctx, "cannot sample GitHub PR refresh health", "error", err)
			return nil
		}
		observer.ObserveInt64(pending, sample.PendingPairs)
		if sample.PendingPairs > 0 {
			observer.ObserveFloat64(oldestPending, sample.OldestPending.Seconds())
		}
		for _, resource := range prRefreshResources {
			attributes := metric.WithAttributes(attribute.String("resource", resource))
			observer.ObserveInt64(outstanding, sample.Resources[resource].Outstanding, attributes)
			observer.ObserveInt64(withoutSuccess, sample.Resources[resource].WithoutSuccess, attributes)
			if age := sample.Resources[resource].OldestSuccessAge; age != nil {
				observer.ObserveFloat64(oldestSuccess, age.Seconds(), attributes)
			}
		}
		return nil
	}, outstanding, oldestSuccess, withoutSuccess, budgetLag, pending, oldestPending)
}

func selectedPRResources(id uuid.UUID, encoded []byte) (map[githubmodel.EventName]bool, error) {
	creation, err := sourceadapter.DecodeStoredSubscriptionCreation(id, encoded, "github")
	if err != nil {
		return nil, err
	}
	source, ok := creation.Source.(sourceadapter.GitHubSource)
	if !ok {
		return nil, fmt.Errorf("subscription %s has no GitHub source", id)
	}
	if _, ok := source.Subject.(githubmodel.PullRequestSubject); !ok {
		return nil, fmt.Errorf("subscription %s has no pull request subject", id)
	}
	ci := source.CommitObservationSelection()
	selected := map[githubmodel.EventName]bool{
		githubmodel.EventCheckRun:          ci.CheckRuns,
		githubmodel.EventStatus:            ci.CommitStatuses,
		githubmodel.EventPullRequestReview: reviewsSelected(source.Source),
	}
	for _, event := range source.CommentEvents() {
		selected[event] = true
	}
	return selected, nil
}
