package samplermetrics

import (
	"context"
	"database/sql"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// RegisterDatabasePoolMetrics samples database/sql's local pool counters. It
// does not execute SQL or attach request-specific attributes.
func RegisterDatabasePoolMetrics(meter metric.Meter, stats func() sql.DBStats) (metric.Registration, error) {
	open, err := meter.Int64ObservableGauge("sampler_database_connections_open",
		metric.WithDescription("Open sampler database pool connections"))
	if err != nil {
		return nil, err
	}
	inUse, err := meter.Int64ObservableGauge("sampler_database_connections_in_use",
		metric.WithDescription("Sampler database pool connections in use"))
	if err != nil {
		return nil, err
	}
	limit, err := meter.Int64ObservableGauge("sampler_database_connections_limit",
		metric.WithDescription("Maximum sampler database pool connections"))
	if err != nil {
		return nil, err
	}
	waits, err := meter.Int64ObservableCounter("sampler_database_pool_waits_total",
		metric.WithDescription("Cumulative waits for a sampler database connection"))
	if err != nil {
		return nil, err
	}
	waitTime, err := meter.Float64ObservableCounter("sampler_database_pool_wait_seconds_total",
		metric.WithDescription("Cumulative time waiting for sampler database connections"), metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	registration, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		s := stats()
		observer.ObserveInt64(open, int64(s.OpenConnections))
		observer.ObserveInt64(inUse, int64(s.InUse))
		observer.ObserveInt64(limit, int64(s.MaxOpenConnections))
		observer.ObserveInt64(waits, s.WaitCount)
		observer.ObserveFloat64(waitTime, s.WaitDuration.Seconds())
		return nil
	}, open, inUse, limit, waits, waitTime)
	if err != nil {
		return nil, fmt.Errorf("register sampler database pool metrics: %w", err)
	}
	return registration, nil
}
