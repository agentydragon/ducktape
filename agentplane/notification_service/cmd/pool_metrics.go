package main

import (
	"context"
	"database/sql"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// registerDatabasePoolMetrics samples database/sql's local counters; it does not
// execute SQL and does not expose DSNs, SQL statements, or per-request labels.
func registerDatabasePoolMetrics(meter metric.Meter, stats func() sql.DBStats) (metric.Registration, error) {
	open, err := meter.Int64ObservableGauge("agentplane_notifications_database_connections_open", metric.WithDescription("Open database pool connections"))
	if err != nil {
		return nil, err
	}
	inUse, err := meter.Int64ObservableGauge("agentplane_notifications_database_connections_in_use", metric.WithDescription("Database pool connections in use"))
	if err != nil {
		return nil, err
	}
	limit, err := meter.Int64ObservableGauge("agentplane_notifications_database_connections_limit", metric.WithDescription("Maximum database pool connections"))
	if err != nil {
		return nil, err
	}
	waits, err := meter.Int64ObservableCounter("agentplane_notifications_database_pool_waits_total", metric.WithDescription("Cumulative waits for a database connection"))
	if err != nil {
		return nil, err
	}
	waitTime, err := meter.Float64ObservableCounter("agentplane_notifications_database_pool_wait_seconds_total", metric.WithDescription("Cumulative time waiting for database connections"), metric.WithUnit("s"))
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
		return nil, fmt.Errorf("register notification database pool metrics: %w", err)
	}
	return registration, nil
}
