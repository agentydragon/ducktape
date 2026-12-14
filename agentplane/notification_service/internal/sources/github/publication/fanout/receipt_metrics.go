package fanout

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/metric"
)

type receiptMetrics struct {
	enqueued    metric.Int64Counter
	applied     metric.Int64Counter
	failures    metric.Int64Counter
	publication metric.Float64Histogram
}

// RegisterReceiptMetrics runs before the webhook and worker start. Counters are
// local to this replica. Every replica samples the same durable queue.
func (c *Coordinator) RegisterReceiptMetrics(meter metric.Meter) (metric.Registration, error) {
	const prefix = "agentplane_notifications_github_receipt_queue_"
	enqueued, err := meter.Int64Counter(prefix+"enqueued_total",
		metric.WithDescription("GitHub receipts committed to the queue"))
	if err != nil {
		return nil, err
	}
	applied, err := meter.Int64Counter(prefix+"applied_total",
		metric.WithDescription("Queued GitHub receipts applied and published successfully"))
	if err != nil {
		return nil, err
	}
	failures, err := meter.Int64Counter(prefix+"failures_total",
		metric.WithDescription("Failed attempts to process the GitHub receipt queue, including retries"))
	if err != nil {
		return nil, err
	}
	publication, err := meter.Float64Histogram(prefix+"publication_seconds",
		metric.WithUnit("s"),
		metric.WithDescription("Time from stored GitHub receipt timestamp through successful queued publication, including retries"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600))
	if err != nil {
		return nil, err
	}
	depth, err := meter.Int64ObservableGauge(prefix+"depth",
		metric.WithDescription("GitHub receipts pending publication"))
	if err != nil {
		return nil, err
	}
	oldest, err := meter.Float64ObservableGauge(prefix+"oldest_seconds", metric.WithUnit("s"),
		metric.WithDescription("Age of the GitHub receipt at the head of the queue in delivery position order"))
	if err != nil {
		return nil, err
	}
	registration, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		// Read both gauges in one snapshot. Only the queue head needs a lookup in retained deliveries.
		var pending int64
		var age float64
		err := c.db.QueryRowContext(ctx, `
			SELECT q.depth, greatest(0, extract(epoch FROM now() - d.received_at))::double precision
			FROM (SELECT count(*) AS depth, min(delivery_position) AS head FROM github_delivery_work) q
			LEFT JOIN github_delivery d ON d.position = q.head`).Scan(&pending, &age)
		if err != nil {
			// Omit the gauges without interrupting export of unrelated metrics.
			slog.WarnContext(ctx, "cannot sample GitHub receipt queue", "error", err)
			return nil
		}
		observer.ObserveInt64(depth, pending)
		observer.ObserveFloat64(oldest, age)
		return nil
	}, depth, oldest)
	if err != nil {
		return nil, err
	}
	// Give rate queries a baseline even while all deliveries are processed inline.
	for _, counter := range []metric.Int64Counter{enqueued, applied, failures} {
		counter.Add(context.Background(), 0)
	}
	c.receiptMetrics = &receiptMetrics{enqueued: enqueued, applied: applied, failures: failures, publication: publication}
	return registration, nil
}
