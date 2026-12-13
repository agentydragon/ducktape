package fanout

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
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
		return metrics.Scalars(t, reader)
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
