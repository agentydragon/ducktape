package github

import (
	"context"
	"hash/fnv"
	"log/slog"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type prRequestBudgetKey struct{}

type prRequestBudget struct {
	state   *state.State
	metrics *reconciliationMetrics
	lease   state.RefreshLease
	appID   int64
	spacing time.Duration
	burst   int
	// One admission per installation for each leased operation. Continuations still
	// charge their pages one by one and still honor provider backoff.
	started map[int64]bool
}

func (b *prRequestBudget) Take(ctx context.Context, installationID int64) error {
	decision, err := b.state.TakeAPIRequest(ctx, b.appID, installationID, b.spacing, b.burst, b.started[installationID])
	if decision != "" {
		b.metrics.apiRequests.Add(ctx, 1, requestLabels(b.lease.Key.ResourceName(), budgetScope(installationID), decision))
	}
	if err == nil && !b.started[installationID] {
		b.started[installationID] = true
		wait, waitErr := b.state.FinishAPIWait(ctx, b.lease, installationID)
		if waitErr != nil {
			slog.WarnContext(ctx, "Could not measure GitHub PR API wait", "resource", b.lease.Key.ResourceName(), "error", waitErr)
		} else if wait > 0 {
			b.metrics.apiWait.Record(ctx, wait.Seconds(), metric.WithAttributes(attribute.String("resource", b.lease.Key.ResourceName())))
		}
	}
	return err
}

func (b *prRequestBudget) Block(ctx context.Context, installationID int64, until time.Time) error {
	b.metrics.apiRateLimits.Add(ctx, 1, metric.WithAttributes(
		attribute.String("resource", b.lease.Key.ResourceName()), attribute.String("scope", budgetScope(installationID))))
	return b.state.BlockAPIRequests(ctx, b.appID, installationID, until)
}

func (p *Provider) budgetOperation(ctx context.Context, lease state.RefreshLease) context.Context {
	if ctx.Value(prRequestBudgetKey{}) == nil {
		return ctx
	}
	return client.WithRequestBudget(ctx, &prRequestBudget{
		metrics: p.metrics, lease: lease,
		state: p.state, appID: p.appID, spacing: p.prRequestSpacing, burst: p.prRequestBurst, started: make(map[int64]bool),
	})
}

// prRepairDelay staggers distinct PRs over an extra fifth of the interval. Followers
// of the same PR use the same offset, allowing their shared refreshes to coalesce.
// Merged and closed PRs take the longer interval; their webhooks still apply at once.
func (p *Provider) prRepairDelay(subject state.SubjectKey, closed bool) time.Duration {
	if subject.Kind != "pull_request" {
		return 0
	}
	interval := p.prRepairInterval
	if closed {
		interval = p.closedPRRepairInterval
	}
	hash := fnv.New64a()
	_, _ = hash.Write(strconv.AppendInt(nil, subject.RepositoryID, 10))
	_, _ = hash.Write([]byte{':'})
	_, _ = hash.Write([]byte(subject.Key))
	return interval + time.Duration(hash.Sum64()%uint64(interval/5))
}

// nextRepair is the earlier of a pending retry, for its reason, and the periodic repair after the last success.
func nextRepair(retry deadline, lastSuccessAt *time.Time, delay time.Duration) deadline {
	if delay > 0 && lastSuccessAt != nil {
		repairAt := lastSuccessAt.Add(delay)
		return retry.earlier(deadline{at: &repairAt, reason: subscriptionstore.DueRepair})
	}
	return retry
}
