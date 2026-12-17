package samplermetrics

import (
	"context"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// RecoveryStats is one database-wide snapshot, shared by all sampler replicas.
type RecoveryStats struct {
	Recoveries, AbandonedIntents, AbandonedCells, AbandonedProcesses int64
	SuccessfulTurns, RepeatedRecoveries, BlockedSessions             int64
	WaitingSessions, WaitingUnknownAgeSessions                       int64
	OldestWaitingAgeSeconds                                          *float64
}

type RecoveryOperation string

const (
	FailExecution         RecoveryOperation = "fail_execution"
	ReconcileCodeHostLoss RecoveryOperation = "reconcile_code_host_loss"
)

type RecoveryFailureReason string

const (
	RecoveryDeadlineExceeded RecoveryFailureReason = "deadline_exceeded"
	RecoveryCanceled         RecoveryFailureReason = "canceled"
	RecoveryLostOwnership    RecoveryFailureReason = "lost_ownership"
	RecoveryOtherFailure     RecoveryFailureReason = "other"
)

var recoveryOperationFailures = sync.OnceValue(func() metric.Int64Counter {
	return newRecoveryOperationFailures(otel.Meter("agentplane/sampler/recovery"))
})

func newRecoveryOperationFailures(meter metric.Meter) metric.Int64Counter {
	counter := must(meter.Int64Counter("sampler_recovery_operation_failures_total",
		metric.WithDescription("Failed sampler operations that record execution failure or reconcile lost code hosts")))
	ctx := context.Background()
	for _, operation := range []RecoveryOperation{FailExecution, ReconcileCodeHostLoss} {
		for _, reason := range []RecoveryFailureReason{RecoveryDeadlineExceeded, RecoveryCanceled, RecoveryLostOwnership, RecoveryOtherFailure} {
			counter.Add(ctx, 0, recoveryFailureAttributes(operation, reason))
		}
	}
	return counter
}

func recoveryFailureAttributes(operation RecoveryOperation, reason RecoveryFailureReason) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("operation", string(operation)), attribute.String("reason", string(reason)))
}

// RecordRecoveryOperationFailure does not need a working database connection.
func RecordRecoveryOperationFailure(ctx context.Context, operation RecoveryOperation, reason RecoveryFailureReason) {
	recoveryOperationFailures().Add(ctx, 1, recoveryFailureAttributes(operation, reason))
}

func RegisterRecovery(meter metric.Meter, read func(context.Context) (RecoveryStats, error)) (metric.Registration, error) {
	recoveryOperationFailures()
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
	repeated, err := meter.Int64ObservableCounter("sampler_native_recovery_repeated_total",
		metric.WithDescription("Committed automatic native recoveries while the Session still awaits its first successful turn after an earlier recovery"))
	if err != nil {
		return nil, err
	}
	waiting, err := meter.Int64ObservableGauge("sampler_native_recovery_waiting_sessions",
		metric.WithDescription("Sampler Sessions awaiting their first successful turn after automatic native recovery"))
	if err != nil {
		return nil, err
	}
	unknownAge, err := meter.Int64ObservableGauge("sampler_native_recovery_waiting_unknown_age_sessions",
		metric.WithDescription("Waiting Sessions whose automatic native recovery episode began before wait timestamps were recorded"))
	if err != nil {
		return nil, err
	}
	oldestAge, err := meter.Float64ObservableGauge("sampler_native_recovery_oldest_waiting_age_seconds", metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest known wait for a successful turn after automatic native recovery"))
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
		observer.ObserveInt64(repeated, stats.RepeatedRecoveries)
		observer.ObserveInt64(waiting, stats.WaitingSessions)
		observer.ObserveInt64(unknownAge, stats.WaitingUnknownAgeSessions)
		if stats.OldestWaitingAgeSeconds != nil {
			observer.ObserveFloat64(oldestAge, *stats.OldestWaitingAgeSeconds)
		} else if stats.WaitingSessions == 0 {
			observer.ObserveFloat64(oldestAge, 0)
		}
		observer.ObserveInt64(blocked, stats.BlockedSessions)
		return nil
	}, recoveries, abandoned, successes, repeated, waiting, unknownAge, oldestAge, blocked)
}
