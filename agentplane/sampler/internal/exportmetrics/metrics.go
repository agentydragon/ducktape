// Package exportmetrics publishes low-cardinality History export queue gauges.
package exportmetrics

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/metric"
)

// Backlog is the aggregate journal queue state observed from the Sampler
// database. The metrics intentionally contain no Session identifiers.
type Backlog struct {
	PendingSessions int64
	PendingEntries  int64
}

// Register publishes the current History export backlog when the meter
// collects. Read must return the aggregate state for the configured target.
func Register(meter metric.Meter, read func(context.Context) (Backlog, error)) (metric.Registration, error) {
	sessions, err := meter.Int64ObservableGauge("sampler_history_export_pending_sessions",
		metric.WithDescription("Sessions with journal entries not yet covered by a completed History snapshot"))
	if err != nil {
		return nil, err
	}
	entries, err := meter.Int64ObservableGauge("sampler_history_export_pending_entries",
		metric.WithDescription("Journal entries not yet covered by a completed History snapshot"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		backlog, err := read(ctx)
		if err != nil {
			// A callback error suppresses unrelated metrics from the same periodic reader.
			slog.WarnContext(ctx, "cannot sample History export backlog", "error", err)
			return nil
		}
		observer.ObserveInt64(sessions, backlog.PendingSessions)
		observer.ObserveInt64(entries, backlog.PendingEntries)
		return nil
	}, sessions, entries)
}
