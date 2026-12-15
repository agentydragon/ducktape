package linkage

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestObserveRecordsOAuthTokenRequestHistogram(t *testing.T) {
	reader := metrics.Global(t)
	observe("exchange", "rejected", time.Now().Add(-250*time.Millisecond))

	item, ok := metrics.Collect(t, reader)[tokenRequestDurationMetricName]
	if !ok {
		t.Fatalf("metric %q was not recorded", tokenRequestDurationMetricName)
	}

	if item.Unit != "s" {
		t.Errorf("OAuth token request unit = %q, want seconds", item.Unit)
	}
	histogram, ok := item.Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("OAuth token request data type = %T, want histogram", item.Data)
	}
	if len(histogram.DataPoints) != 1 {
		t.Fatalf("OAuth token request data points = %d, want 1", len(histogram.DataPoints))
	}
	dataPoint := histogram.DataPoints[0]
	if dataPoint.Count != 1 || dataPoint.Sum < 0.2 {
		t.Errorf("OAuth token request histogram count/sum = %d/%.3f, want one observation in seconds", dataPoint.Count, dataPoint.Sum)
	}
	for key, want := range map[string]string{"operation": "exchange", "outcome": "rejected"} {
		value, exists := dataPoint.Attributes.Value(attribute.Key(key))
		if !exists || value.AsString() != want {
			t.Errorf("OAuth token request %q attribute = %q (present=%v), want %q", key, value.AsString(), exists, want)
		}
	}
}
