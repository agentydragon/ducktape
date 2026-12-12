package state

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestBranchObservationCounterUsesOnlyBoundedWebhookOutcomes(t *testing.T) {
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	otel.SetMeterProvider(provider)
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})
	seen, missing := true, false
	countBranchObservation(t.Context(), &seen)
	countBranchObservation(t.Context(), &missing)
	countBranchObservation(t.Context(), nil)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			if item.Name != "agentplane_notifications_github_branch_observations_total" {
				continue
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
			return
		}
	}
	t.Fatal("branch observation counter was not recorded")
}
