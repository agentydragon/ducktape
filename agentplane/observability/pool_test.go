package observability

import (
	"database/sql"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
)

func TestDatabasePoolMetrics(t *testing.T) {
	for _, prefix := range []string{"sampler", "agentplane_github_observer"} {
		t.Run(prefix, func(t *testing.T) {
			provider, reader := metrics.New(t)
			stats := sql.DBStats{MaxOpenConnections: 16, OpenConnections: 12, InUse: 8, WaitCount: 4, WaitDuration: 3500 * time.Millisecond}
			reads := 0
			registration, err := RegisterDatabasePoolMetrics(provider.Meter("test"), prefix, func() sql.DBStats {
				reads++
				return stats
			})
			if err != nil {
				t.Fatal(err)
			}

			want := map[string]float64{
				prefix + "_database_connections_open":        12,
				prefix + "_database_connections_in_use":      8,
				prefix + "_database_connections_limit":       16,
				prefix + "_database_pool_waits_total":        4,
				prefix + "_database_pool_wait_seconds_total": 3.5,
			}
			if got := metrics.Scalars(t, reader); !maps.Equal(got, want) || reads != 1 {
				t.Fatalf("first export after %d reads = %v, want %v", reads, got, want)
			}
			stats.InUse--
			want[prefix+"_database_connections_in_use"]--
			if got := metrics.Scalars(t, reader); !maps.Equal(got, want) || reads != 2 {
				t.Fatalf("second export after %d reads = %v, want %v", reads, got, want)
			}
			if err := registration.Unregister(); err != nil {
				t.Fatal(err)
			}
			metrics.Collect(t, reader)
			if reads != 2 {
				t.Fatalf("read pool stats after unregistering (%d reads)", reads)
			}
		})
	}
}
