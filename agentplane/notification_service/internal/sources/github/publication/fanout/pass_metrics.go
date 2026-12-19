package fanout

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// PassOutcome is how a worker's read of a due GitHub subscription ended.
type PassOutcome string

const (
	// PassEmpty checkpointed a page that delivered nothing.
	PassEmpty PassOutcome = "empty"
	// PassDelivered checkpointed a page that appended at least one entry.
	PassDelivered PassOutcome = "delivered"
	// PassLapsed found its access or subject read stale and rescheduled the subscription at once.
	PassLapsed PassOutcome = "lapsed"
	// PassDeferred ended deferred: before a page, or at a checkpoint whose grants moved.
	PassDeferred PassOutcome = "deferred"
	// PassFailed recorded a source failure.
	PassFailed PassOutcome = "failed"
)

// deliveryClock is the start a delivery latency is measured from.
type deliveryClock string

const (
	// clockReceived is when the webhook was stored.
	clockReceived deliveryClock = "received"
	// clockProviderUpdate is the updated_at GitHub sent on the event's object.
	clockProviderUpdate deliveryClock = "provider_update"
)

type passMetrics struct {
	passes    metric.Int64Counter
	latencies metric.Float64Histogram
}

// RegisterPassMetrics runs before workers start. Its instruments are local to this replica.
func (c *Coordinator) RegisterPassMetrics(meter metric.Meter) error {
	passes, err := meter.Int64Counter("agentplane_notifications_github_passes_total",
		metric.WithDescription("Worker reads of due GitHub subscriptions by why the subscription was due and how the read ended"))
	if err != nil {
		return err
	}
	latencies, err := meter.Float64Histogram("agentplane_notifications_github_delivery_latency_seconds",
		metric.WithUnit("s"),
		metric.WithDescription("Time from a webhook delivery's clock until its Session mailbox append, for checkpointed pages"),
		metric.WithExplicitBucketBoundaries(.1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600, 1800, 3600, 7200))
	if err != nil {
		return err
	}
	c.passMetrics = &passMetrics{passes: passes, latencies: latencies}
	return nil
}

// RecordPass counts one worker read. Record counts checkpointed and lapsed pages; the provider counts reads that
// end deferred or failed.
func (c *Coordinator) RecordPass(ctx context.Context, reason subscriptionstore.DueReason, outcome PassOutcome) {
	if c.passMetrics == nil {
		return
	}
	c.passMetrics.passes.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		attribute.String("reason", string(reason)), attribute.String("outcome", string(outcome))))
}

// recordDeliveryLatency measures an appended webhook delivery once its page has checkpointed.
func (c *Coordinator) recordDeliveryLatency(ctx context.Context, delivery Delivery, appendedAt time.Time) {
	if c.passMetrics == nil {
		return
	}
	family := attribute.String("family", githubEventFamily(string(delivery.Event.Event)).String())
	ctx = context.WithoutCancel(ctx)
	c.passMetrics.latencies.Record(ctx, appendedAt.Sub(delivery.ReceivedAt).Seconds(),
		metric.WithAttributes(family, attribute.String("clock", string(clockReceived))))
	if delivery.ProviderUpdatedAt != nil {
		c.passMetrics.latencies.Record(ctx, appendedAt.Sub(*delivery.ProviderUpdatedAt).Seconds(),
			metric.WithAttributes(family, attribute.String("clock", string(clockProviderUpdate))))
	}
}
