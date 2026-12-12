package state

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestLockWaitRecordsSuccessAndCanceledWaits(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	var err error
	lockWait, err = newLockWaitHistogram(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	lockWaitOnce.Do(func() {})
	recordLockWait(t.Context(), 2*time.Second, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	recordLockWait(ctx, 10*time.Second, context.DeadlineExceeded)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			if item.Name != "agentplane_notifications_github_lock_wait_seconds" {
				continue
			}
			hist, ok := item.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("unexpected metric: %#v", item.Data)
			}
			for _, point := range hist.DataPoints {
				if point.Attributes.Len() != 1 {
					t.Fatalf("unexpected attributes: %v", point.Attributes)
				}
				outcome, ok := point.Attributes.Value(attribute.Key("outcome"))
				if !ok || point.Count != 1 {
					t.Fatalf("unexpected point: %#v", point)
				}
				got[outcome.AsString()] = point.Sum
			}
		}
	}
	if got["acquired"] != 2 || got["deadline"] != 10 {
		t.Fatalf("wait outcomes: %v", got)
	}
}
