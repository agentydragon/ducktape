package github

import (
	"testing"
	"time"

	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing" // Shared fake API package defines the test App ID.
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPassesAndDeliveryLatencyNameWhyEachReadWasDue(t *testing.T) {
	h := newHarness(t)
	meterProvider, reader := metrics.New(t)
	if err := h.provider.fanout.RegisterPassMetrics(meterProvider.Meter("test")); err != nil {
		t.Fatal(err)
	}
	h.follow(pullRequestSource(7))
	claim := h.claim()
	h.reconcileAll(claim)

	updated := time.Now().Add(-30 * time.Second).UTC()
	payload := comment(7)
	payload["comment"] = map[string]any{"body": "kept verbatim", "updated_at": updated.Format(time.RFC3339)}
	h.ingest("issue_comment", payload)
	h.reconcile(claim)

	collected := metrics.Collect(t, reader)
	passes := map[string]int64{}
	sum, ok := collected["agentplane_notifications_github_passes_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("passes = %#v", collected["agentplane_notifications_github_passes_total"].Data)
	}
	for _, point := range sum.DataPoints {
		reason, _ := point.Attributes.Value("reason")
		outcome, _ := point.Attributes.Value("outcome")
		passes[reason.AsString()+"/"+outcome.AsString()] += point.Value
	}
	if passes["wake/delivered"] != 1 {
		t.Fatalf("passes = %v, want the comment's wake to deliver once", passes)
	}
	var follows int64
	for key, n := range passes {
		if len(key) > 7 && key[:7] == "follow/" {
			follows += n
		}
	}
	if follows != 1 {
		t.Fatalf("passes = %v, want one first read of the new subscription", passes)
	}

	latency, ok := collected["agentplane_notifications_github_delivery_latency_seconds"].Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("latency = %#v", collected["agentplane_notifications_github_delivery_latency_seconds"].Data)
	}
	clocks := map[string]metricdata.HistogramDataPoint[float64]{}
	for _, point := range latency.DataPoints {
		clock, _ := point.Attributes.Value("clock")
		clocks[clock.AsString()] = point
	}
	received, provider := clocks["received"], clocks["provider_update"]
	if received.Count != 1 || provider.Count != 1 {
		t.Fatalf("latency points = %v, want one delivery measured from both clocks", clocks)
	}
	if received.Sum < 0 || received.Sum > 30 || provider.Sum < 30 || provider.Sum < received.Sum {
		t.Fatalf("received latency %v, provider latency %v: want the provider clock 30s earlier", received.Sum, provider.Sum)
	}
}

func TestSubscriptionAndBudgetGaugesSampleStoredState(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	h.reconcile(h.claim())
	postgres.Exec(t, h.db, `UPDATE github_pull_request SET state = 'MERGED' WHERE number = 7`)
	h.follow(pullRequestSource(9))
	expired := h.follow(pullRequestSource(10))
	postgres.Exec(t, h.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, expired.ID)
	postgres.Exec(t, h.db, `
		INSERT INTO github_pr_api_budget (app_id, installation_id, request_clock) VALUES ($1, $2, now() + interval '40 seconds')
		ON CONFLICT (app_id, installation_id) DO UPDATE SET request_clock = excluded.request_clock`,
		fixture.AppID, baseInstallation)

	meterProvider, reader := metrics.New(t)
	watches, err := h.store.RegisterWatchMetrics(meterProvider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer watches.Unregister()
	refresh, err := h.provider.RegisterPRRefreshMetrics(meterProvider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer refresh.Unregister()
	collected := metrics.Collect(t, reader)

	live := map[string]int64{}
	for _, point := range collected["agentplane_notifications_subscriptions"].Data.(metricdata.Gauge[int64]).DataPoints {
		live[attributeText(point.Attributes, "provider")+"/"+attributeText(point.Attributes, "subject_kind")+"/"+attributeText(point.Attributes, "pr_state")] = point.Value
	}
	requireEqual(t, live, map[string]int64{"github/pull_request/merged": 1, "github/pull_request/unknown": 1})
	stored := collected["agentplane_notifications_expired_subscriptions"].Data.(metricdata.Gauge[int64]).DataPoints
	if len(stored) != 1 || stored[0].Value != 1 || attributeText(stored[0].Attributes, "provider") != "github" {
		t.Fatalf("expired subscriptions = %v, want one GitHub row", stored)
	}

	lag := collected[prAPIBudgetLagMetric].Data.(metricdata.Gauge[float64]).DataPoints
	if len(lag) != 1 || lag[0].Value < 30 || lag[0].Value > 40 {
		t.Fatalf("budget lag = %v, want about 40s of queued requests", lag)
	}
}

func attributeText(set attribute.Set, key attribute.Key) string {
	value, _ := set.Value(key)
	return value.AsString()
}
