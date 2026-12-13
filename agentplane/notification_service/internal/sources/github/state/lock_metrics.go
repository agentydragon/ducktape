package state

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	lockWaitOnce sync.Once
	lockWait     metric.Float64Histogram
)

// recordLockWait measures acquisition, including failed attempts. No repository,
// delivery, query, or error text is used as a metric attribute.
func recordLockWait(ctx context.Context, operation transaction.Operation, elapsed time.Duration, err error) {
	lockWaitOnce.Do(func() {
		var initErr error
		lockWait, initErr = newLockWaitHistogram(otel.Meter("agentplane/notification_service/github"))
		if initErr != nil {
			slog.Warn("cannot create GitHub lock wait metric", "error", initErr)
		}
	})
	if lockWait == nil {
		return
	}
	outcome := "acquired"
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		outcome = "deadline"
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
		outcome = "canceled"
	case err != nil:
		outcome = "error"
	}
	lockWait.Record(context.WithoutCancel(ctx), elapsed.Seconds(), metric.WithAttributes(
		attribute.String("operation", operation.String()), attribute.String("outcome", outcome)))
}

func newLockWaitHistogram(meter metric.Meter) (metric.Float64Histogram, error) {
	return meter.Float64Histogram(
		"agentplane_notifications_github_lock_wait_seconds",
		metric.WithDescription("Time spent acquiring the shared GitHub state advisory lock by transaction operation"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20),
	)
}
