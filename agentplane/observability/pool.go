package observability

import (
	"context"
	"database/sql"

	"go.opentelemetry.io/otel/metric"
)

// RegisterDatabasePoolMetrics samples one local DB.Stats snapshot per collection.
// The service prefix identifies the pool without SQL, DSNs or request labels.
func RegisterDatabasePoolMetrics(meter metric.Meter, prefix string, stats func() sql.DBStats) (metric.Registration, error) {
	name := prefix + "_database_"
	open, err := meter.Int64ObservableGauge(name+"connections_open",
		metric.WithDescription("Open database pool connections"))
	if err != nil {
		return nil, err
	}
	inUse, err := meter.Int64ObservableGauge(name+"connections_in_use",
		metric.WithDescription("Database pool connections in use"))
	if err != nil {
		return nil, err
	}
	limit, err := meter.Int64ObservableGauge(name+"connections_limit",
		metric.WithDescription("Maximum database pool connections"))
	if err != nil {
		return nil, err
	}
	waits, err := meter.Int64ObservableCounter(name+"pool_waits_total",
		metric.WithDescription("Cumulative waits for a database connection"))
	if err != nil {
		return nil, err
	}
	waitTime, err := meter.Float64ObservableCounter(name+"pool_wait_seconds_total",
		metric.WithDescription("Cumulative time waiting for database connections"), metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		s := stats()
		observer.ObserveInt64(open, int64(s.OpenConnections))
		observer.ObserveInt64(inUse, int64(s.InUse))
		observer.ObserveInt64(limit, int64(s.MaxOpenConnections))
		observer.ObserveInt64(waits, s.WaitCount)
		observer.ObserveFloat64(waitTime, s.WaitDuration.Seconds())
		return nil
	}, open, inUse, limit, waits, waitTime)
}
