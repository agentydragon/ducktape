package fanout

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func observeReceiptQueue(t *testing.T, c *Coordinator) func() map[string]float64 {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	registration, err := c.RegisterReceiptMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registration.Unregister() })
	return func() map[string]float64 {
		t.Helper()
		var metrics metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &metrics); err != nil {
			t.Fatal(err)
		}
		got := map[string]float64{}
		for _, scope := range metrics.ScopeMetrics {
			for _, m := range scope.Metrics {
				switch data := m.Data.(type) {
				case metricdata.Gauge[int64]:
					got[m.Name] = float64(data.DataPoints[0].Value)
				case metricdata.Gauge[float64]:
					got[m.Name] = data.DataPoints[0].Value
				case metricdata.Sum[int64]:
					got[m.Name] = float64(data.DataPoints[0].Value)
				default:
					t.Fatalf("unexpected %s data %T", m.Name, m.Data)
				}
			}
		}
		return got
	}
}

const queuePrefix = "agentplane_notifications_github_receipt_queue_"

func TestReceiptQueueMetrics(t *testing.T) {
	g := newGitHubFixture(t)
	collect := observeReceiptQueue(t, g.coordinator)
	want := map[string]float64{
		queuePrefix + "depth":          0,
		queuePrefix + "oldest_seconds": 0,
		queuePrefix + "enqueued_total": 0,
		queuePrefix + "applied_total":  0,
		queuePrefix + "failures_total": 0,
	}
	requireEqual(t, collect(), want)
	g.deliver(t, "issues", onIssue(7))
	requireEqual(t, collect(), want)

	first := g.delivery("issues", onIssue(8))
	if created, err := g.coordinator.Receive(t.Context(), first, true); err != nil || !created {
		t.Fatalf("receive = %v, %v", created, err)
	}
	if g.ingest(t, first) {
		t.Fatal("duplicate receipt accepted as new")
	}
	second := g.deliver(t, "issues", onIssue(9)) // Inline during a backlog.
	// Transaction timestamps can disagree with queue order. The head is the first position.
	postgres.Exec(t, g.db, "UPDATE github_delivery SET received_at = now() - interval '1 hour' WHERE delivery_id = $1", first.DeliveryID)
	postgres.Exec(t, g.db, "UPDATE github_delivery SET received_at = now() - interval '2 hours' WHERE delivery_id = $1", second.DeliveryID)
	want[queuePrefix+"enqueued_total"] = 2
	for i := 0; i <= 2; i++ {
		got := collect()
		age := got[queuePrefix+"oldest_seconds"]
		if i < 2 {
			if age < float64(i+1)*3600 || age >= float64(i+2)*3600 {
				t.Fatalf("after %d applications, head age = %v seconds", i, age)
			}
			want[queuePrefix+"oldest_seconds"] = age
		} else {
			want[queuePrefix+"oldest_seconds"] = 0
		}
		want[queuePrefix+"depth"] = float64(2 - i)
		want[queuePrefix+"applied_total"] = float64(i)
		requireEqual(t, got, want)
		if applied, err := g.coordinator.applyNext(t.Context()); err != nil || applied != (i < 2) {
			t.Fatalf("apply = %v, %v", applied, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.coordinator.applyNext(ctx); err == nil {
		t.Fatal("expected cancellation")
	}
	requireEqual(t, collect(), want)

	// Failed samples leave the counters available and omit both gauges.
	if err := g.db.Close(); err != nil {
		t.Fatal(err)
	}
	delete(want, queuePrefix+"depth")
	delete(want, queuePrefix+"oldest_seconds")
	requireEqual(t, collect(), want)
}
