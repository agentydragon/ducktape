package state

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestBranchObservationCounterUsesOnlyBoundedWebhookOutcomes(t *testing.T) {
	reader := metrics.Global(t)
	seen, missing := true, false
	countBranchObservation(t.Context(), &seen)
	countBranchObservation(t.Context(), &missing)
	countBranchObservation(t.Context(), nil)
	item, ok := metrics.Collect(t, reader)["agentplane_notifications_github_branch_observations_total"]
	if !ok {
		t.Fatal("branch observation counter was not recorded")
	}

	sum, ok := item.Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 3 {
		t.Fatalf("counter = %#v, want three outcome points", item.Data)
	}
	got := map[string]int64{}
	for _, point := range sum.DataPoints {
		if point.Attributes.Len() != 1 {
			t.Fatalf("metric has unbounded attributes: %v", point.Attributes)
		}
		value, ok := point.Attributes.Value(attribute.Key("webhook"))
		if !ok {
			t.Fatalf("missing webhook outcome: %v", point.Attributes)
		}
		got[value.AsString()] += point.Value
	}
	for _, outcome := range []string{"seen", "not_seen_at_poll", "unknown"} {
		if got[outcome] != 1 {
			t.Errorf("%s = %d, want one", outcome, got[outcome])
		}
	}
}
