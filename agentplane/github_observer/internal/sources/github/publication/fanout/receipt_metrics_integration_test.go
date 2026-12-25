package fanout

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func observeReceiptQueue(t *testing.T, c *Coordinator) func() map[string]float64 {
	t.Helper()
	provider, reader := metrics.New(t)
	registration, err := c.RegisterReceiptMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registration.Unregister() })
	return func() map[string]float64 {
		t.Helper()
		export := metrics.Collect(t, reader)
		const name = queuePrefix + "publication_seconds"
		latency, observed := export[name]
		delete(export, name)
		values := metrics.ScalarValues(t, export)
		if observed {
			points := latency.Data.(metricdata.Histogram[float64]).DataPoints
			if latency.Unit != "s" || len(points) != 1 || points[0].Attributes.Len() != 0 {
				t.Fatalf("unexpected publication latency histogram: %+v", latency)
			}
			values[name+"_count"] = float64(points[0].Count)
			values[name+"_sum"] = points[0].Sum
		}
		return values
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

	first := g.delivery("issues", onIssue(8))
	if created, err := g.coordinator.Receive(t.Context(), first); err != nil || !created {
		t.Fatalf("receive = %v, %v", created, err)
	}
	if g.ingest(t, first) {
		t.Fatal("duplicate receipt accepted as new")
	}
	second := g.delivery("issues", onIssue(9))
	if created, err := g.coordinator.Receive(t.Context(), second); err != nil || !created {
		t.Fatalf("receive = %v, %v", created, err)
	}
	// Transaction timestamps can disagree with queue order. The head is the first position.
	postgres.Exec(t, g.db, "UPDATE github_delivery SET received_at = now() - interval '1 hour' WHERE delivery_id = $1", first.DeliveryID)
	postgres.Exec(t, g.db, "UPDATE github_delivery SET received_at = now() - interval '2 hours' WHERE delivery_id = $1", second.DeliveryID)
	want[queuePrefix+"enqueued_total"] = 2
	for i, publishedHours := range []float64{0, 1, 3} {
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
		if i > 0 {
			// Completed receipts were backdated by one and two hours. Pending work contributes nothing.
			sum := got[queuePrefix+"publication_seconds_sum"]
			if sum < publishedHours*3600 || sum >= (publishedHours+1)*3600 {
				t.Fatalf("after %d publications, cumulative latency = %v seconds", i, sum)
			}
			want[queuePrefix+"publication_seconds_count"] = float64(i)
			want[queuePrefix+"publication_seconds_sum"] = sum
		}
		want[queuePrefix+"depth"] = float64(2 - i)
		want[queuePrefix+"applied_total"] = float64(i)
		requireEqual(t, got, want)
		if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || applied != (i < 2) {
			t.Fatalf("apply = %v, %v", applied, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.coordinator.ApplyNextReceipt(ctx); err == nil {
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
