package samplermetrics

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// RecoveryStats is one database-wide snapshot, shared by all sampler replicas.
type RecoveryStats struct {
	Recoveries, AbandonedIntents, AbandonedCells, AbandonedProcesses int64
	SuccessfulTurns, BlockedSessions                                 int64
}

func RegisterRecovery(meter metric.Meter, read func(context.Context) (RecoveryStats, error)) (metric.Registration, error) {
	recoveries, err := meter.Int64ObservableCounter("sampler_native_recoveries_total",
		metric.WithDescription("Committed automatic recoveries after uncertain native execution"))
	if err != nil {
		return nil, err
	}
	abandoned, err := meter.Int64ObservableCounter("sampler_native_recovery_abandonments_total",
		metric.WithDescription("Intents, cells and processes abandoned by automatic native recovery"))
	if err != nil {
		return nil, err
	}
	successes, err := meter.Int64ObservableCounter("sampler_native_recovery_successful_turns_total",
		metric.WithDescription("First successful turn in a Session after one or more automatic native recoveries"))
	if err != nil {
		return nil, err
	}
	blocked, err := meter.Int64ObservableGauge("sampler_blocked_sessions",
		metric.WithDescription("Sampler Sessions currently marked blocked"))
	if err != nil {
		return nil, err
	}
	intent := metric.WithAttributes(attribute.String("kind", "intent"))
	cell := metric.WithAttributes(attribute.String("kind", "cell"))
	process := metric.WithAttributes(attribute.String("kind", "process"))
	return meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		stats, err := read(ctx)
		if err != nil {
			// A failed database read must not suppress unrelated metrics.
			slog.WarnContext(ctx, "cannot sample native recovery metrics", "error", err)
			return nil
		}
		observer.ObserveInt64(recoveries, stats.Recoveries)
		observer.ObserveInt64(abandoned, stats.AbandonedIntents, intent)
		observer.ObserveInt64(abandoned, stats.AbandonedCells, cell)
		observer.ObserveInt64(abandoned, stats.AbandonedProcesses, process)
		observer.ObserveInt64(successes, stats.SuccessfulTurns)
		observer.ObserveInt64(blocked, stats.BlockedSessions)
		return nil
	}, recoveries, abandoned, successes, blocked)
}
