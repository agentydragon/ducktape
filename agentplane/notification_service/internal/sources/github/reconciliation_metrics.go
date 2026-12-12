package github

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	reconciliationMeterName = "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github"

	reconciliationAttemptsMetric   = "notification.github.subscription.reconciliation.attempts"
	reconciliationCompletedMetric  = "notification.github.subscription.reconciliation.completed"
	reconciliationDurationMetric   = "notification.github.subscription.reconciliation.duration"
	reconciliationStartDelayMetric = "notification.github.subscription.reconciliation.start_delay"
)

// reconciliationMetrics records due GitHub subscription reads, not webhook arrivals or branch-head observations.
// Its only metric attribute has a fixed outcome set; repository and subscription details stay out of dimensions.
type reconciliationMetrics struct {
	attempts   metric.Int64Counter
	completed  metric.Int64Counter
	duration   metric.Float64Histogram
	startDelay metric.Float64Histogram
}

func newReconciliationMetrics(meter metric.Meter) (*reconciliationMetrics, error) {
	metrics := &reconciliationMetrics{}
	var err error
	if metrics.attempts, err = meter.Int64Counter(
		reconciliationAttemptsMetric,
		metric.WithDescription("Number of due GitHub subscription reconciliation attempts started."),
		metric.WithUnit("{attempt}"),
	); err != nil {
		return nil, err
	}
	if metrics.completed, err = meter.Int64Counter(
		reconciliationCompletedMetric,
		metric.WithDescription("Number of due GitHub subscription reconciliations completed by outcome."),
		metric.WithUnit("{reconciliation}"),
	); err != nil {
		return nil, err
	}
	if metrics.duration, err = meter.Float64Histogram(
		reconciliationDurationMetric,
		metric.WithDescription("Elapsed time spent processing a due GitHub subscription reconciliation."),
		metric.WithUnit("s"),
	); err != nil {
		return nil, err
	}
	if metrics.startDelay, err = meter.Float64Histogram(
		reconciliationStartDelayMetric,
		metric.WithDescription("Elapsed time between a due GitHub subscription's scheduled attempt and worker processing start."),
		metric.WithUnit("s"),
	); err != nil {
		return nil, err
	}
	return metrics, nil
}

func newDefaultReconciliationMetrics() (*reconciliationMetrics, error) {
	return newReconciliationMetrics(otel.Meter(reconciliationMeterName))
}

func (m *reconciliationMetrics) attempt(ctx context.Context, started time.Time, scheduledAt *time.Time) {
	if m == nil {
		return
	}
	m.attempts.Add(ctx, 1)
	if scheduledAt == nil {
		return
	}
	delay := started.Sub(*scheduledAt).Seconds()
	if delay < 0 {
		// A small clock difference between PostgreSQL and the serving process must not create negative delay.
		delay = 0
	}
	m.startDelay.Record(ctx, delay)
}

func (m *reconciliationMetrics) finish(ctx context.Context, started time.Time, outcome string) {
	if m == nil {
		return
	}
	m.completed.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	m.duration.Record(ctx, time.Since(started).Seconds())
}

func reconciliationOutcome(ctx context.Context, err error) string {
	if err == nil {
		return "success"
	}
	var deferred *sources.ProviderDeferred
	if errors.As(err, &deferred) {
		return "deferred"
	}
	if errors.Is(err, subscriptionstore.ErrClaimLost) {
		return "superseded"
	}
	if errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
		return "canceled"
	}
	return "error"
}
