package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPoolMetricsSampleDatabaseStats(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	stats := sql.DBStats{MaxOpenConnections: 16, OpenConnections: 12, InUse: 8, WaitCount: 4, WaitDuration: 3 * time.Second}
	registration, err := registerDatabasePoolMetrics(provider.Meter("test"), func() sql.DBStats { return stats })
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			switch value := item.Data.(type) {
			case metricdata.Gauge[int64]:
				if len(value.DataPoints) != 1 || value.DataPoints[0].Attributes.Len() != 0 {
					t.Fatalf("bad gauge: %#v", value)
				}
				got[item.Name] = float64(value.DataPoints[0].Value)
			case metricdata.Sum[int64]:
				if len(value.DataPoints) != 1 || value.DataPoints[0].Attributes.Len() != 0 {
					t.Fatalf("bad counter: %#v", value)
				}
				got[item.Name] = float64(value.DataPoints[0].Value)
			case metricdata.Sum[float64]:
				if len(value.DataPoints) != 1 || value.DataPoints[0].Attributes.Len() != 0 {
					t.Fatalf("bad counter: %#v", value)
				}
				got[item.Name] = value.DataPoints[0].Value
			}
		}
	}
	want := map[string]float64{"agentplane_notifications_database_connections_open": 12, "agentplane_notifications_database_connections_in_use": 8, "agentplane_notifications_database_connections_limit": 16, "agentplane_notifications_database_pool_waits_total": 4, "agentplane_notifications_database_pool_wait_seconds_total": 3}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
}
