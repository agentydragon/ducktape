package main

import (
	"database/sql"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
)

func TestPoolMetricsSampleDatabaseStats(t *testing.T) {
	provider, reader := metrics.New(t)
	stats := sql.DBStats{MaxOpenConnections: 16, OpenConnections: 12, InUse: 8, WaitCount: 4, WaitDuration: 3 * time.Second}
	registration, err := registerDatabasePoolMetrics(provider.Meter("test"), func() sql.DBStats { return stats })
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	got := metrics.Scalars(t, reader)
	want := map[string]float64{
		"agentplane_notifications_database_connections_open":        12,
		"agentplane_notifications_database_connections_in_use":      8,
		"agentplane_notifications_database_connections_limit":       16,
		"agentplane_notifications_database_pool_waits_total":        4,
		"agentplane_notifications_database_pool_wait_seconds_total": 3,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("pool metrics = %v, want %v", got, want)
	}
}
