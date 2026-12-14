package github

import (
	"context"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type prRequestBudgetKey struct{}

type prRequestBudget struct {
	state    *state.State
	metrics  *reconciliationMetrics
	resource string
	appID    int64
	spacing  time.Duration
	burst    int
	// One admission per installation for each leased operation. Continuations still
	// charge their pages one by one and still honor provider backoff.
	started map[int64]bool
}

func (b *prRequestBudget) Take(ctx context.Context, installationID int64) error {
	decision, err := b.state.TakeAPIRequest(ctx, b.appID, installationID, b.spacing, b.burst, b.started[installationID])
	if decision != "" {
		b.metrics.apiRequests.Add(ctx, 1, requestLabels(b.resource, budgetScope(installationID), decision))
	}
	if err == nil {
		b.started[installationID] = true
	}
	return err
}

func (b *prRequestBudget) Block(ctx context.Context, installationID int64, until time.Time) error {
	b.metrics.apiRateLimits.Add(ctx, 1, metric.WithAttributes(
		attribute.String("resource", b.resource), attribute.String("scope", budgetScope(installationID))))
	return b.state.BlockAPIRequests(ctx, b.appID, installationID, until)
}

func (p *Provider) budgetOperation(ctx context.Context, key state.RefreshKey) context.Context {
	if ctx.Value(prRequestBudgetKey{}) == nil {
		return ctx
	}
	return client.WithRequestBudget(ctx, &prRequestBudget{
		metrics: p.metrics, resource: key.ResourceName(),
		state: p.state, appID: p.appID, spacing: p.prRequestSpacing, burst: p.prRequestBurst, started: make(map[int64]bool),
	})
}

// prRepairDelay staggers distinct PRs over an extra fifth of the interval. Followers
// of the same PR use the same offset, allowing their shared refreshes to coalesce.
func (p *Provider) prRepairDelay(subject state.SubjectKey) time.Duration {
	if subject.Kind != "pull_request" {
		return 0
	}
	hash := fnv.New64a()
	_, _ = hash.Write(strconv.AppendInt(nil, subject.RepositoryID, 10))
	_, _ = hash.Write([]byte{':'})
	_, _ = hash.Write([]byte(subject.Key))
	return p.prRepairInterval + time.Duration(hash.Sum64()%uint64(p.prRepairInterval/5))
}

func nextRepair(retryAt, lastSuccessAt *time.Time, delay time.Duration) *time.Time {
	if delay > 0 && lastSuccessAt != nil {
		repairAt := lastSuccessAt.Add(delay)
		return earlierRetryAt(retryAt, &repairAt)
	}
	return retryAt
}
