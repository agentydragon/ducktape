package notificationprovider

import (
	"context"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const watchPrefix = "agentplane_notification_provider_"

type watchMetrics struct {
	labels               metric.MeasurementOption
	ready, pending       metric.Int64Gauge
	age                  metric.Float64Gauge
	disconnects, retries metric.Int64Counter
}

func newWatchMetrics(provider string) (*watchMetrics, error) {
	meter := otel.Meter("agentplane/subscriptions/notificationprovider")
	m := &watchMetrics{labels: metric.WithAttributes(attribute.String("provider", provider))}
	var err error
	if m.ready, err = meter.Int64Gauge(watchPrefix + "watch_ready"); err != nil {
		return nil, err
	}
	if m.pending, err = meter.Int64Gauge(watchPrefix + "pending"); err != nil {
		return nil, err
	}
	if m.age, err = meter.Float64Gauge(watchPrefix+"oldest_pending_seconds", metric.WithUnit("s")); err != nil {
		return nil, err
	}
	if m.disconnects, err = meter.Int64Counter(watchPrefix + "disconnects_total"); err != nil {
		return nil, err
	}
	if m.retries, err = meter.Int64Counter(watchPrefix + "retries_total"); err != nil {
		return nil, err
	}
	return m, nil
}

// Sample on snapshot completion and each lease refresh, on the watch goroutine.
// Pending values are only meaningful while ready; never report a partial snapshot.
func (m *watchMetrics) sample(ctx context.Context, active map[string]*pb.ProviderSubscription, now time.Time) {
	var pending int64
	oldest := now
	for _, w := range active {
		if w.Accepted || !w.ExpiresAt.AsTime().After(now) {
			continue
		}
		pending++
		if created := w.CreatedAt; created != nil && created.AsTime().Before(oldest) {
			oldest = created.AsTime()
		}
	}
	m.pending.Record(ctx, pending, m.labels)
	m.age.Record(ctx, now.Sub(oldest).Seconds(), m.labels)
	m.ready.Record(ctx, 1, m.labels)
}
