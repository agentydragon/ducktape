// Package metrics collects OpenTelemetry measurements in Go tests.
package metrics

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// New returns an isolated provider and its cumulative reader.
func New(t testing.TB) (*sdk.MeterProvider, *sdk.ManualReader) {
	t.Helper()
	reader := sdk.NewManualReader()
	provider := sdk.NewMeterProvider(sdk.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})
	return provider, reader
}

// Global installs a provider until cleanup. Use only in nonparallel tests,
// before the code under test caches its instruments.
func Global(t testing.TB) *sdk.ManualReader {
	t.Helper()
	provider, reader := New(t)
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	return reader
}

// Collect indexes one export by instrument name. Fail if scopes would shadow one another.
func Collect(t testing.TB, reader *sdk.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	result := make(map[string]metricdata.Metrics)
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if _, ok := result[m.Name]; ok {
				t.Fatalf("multiple instruments named %q", m.Name)
			}
			result[m.Name] = m
		}
	}
	return result
}

// Scalars collects counters and gauges that each have one unlabelled value.
func Scalars(t testing.TB, reader *sdk.ManualReader) map[string]float64 {
	t.Helper()
	return ScalarValues(t, Collect(t, reader))
}

// ScalarValues extracts unlabelled counters and gauges from an already collected export.
func ScalarValues(t testing.TB, instruments map[string]metricdata.Metrics) map[string]float64 {
	t.Helper()
	values := make(map[string]float64)
	for name, m := range instruments {
		switch data := m.Data.(type) {
		case metricdata.Gauge[int64]:
			values[name] = scalar(t, name, data.DataPoints)
		case metricdata.Gauge[float64]:
			values[name] = scalar(t, name, data.DataPoints)
		case metricdata.Sum[int64]:
			values[name] = scalar(t, name, data.DataPoints)
		case metricdata.Sum[float64]:
			values[name] = scalar(t, name, data.DataPoints)
		default:
			t.Fatalf("%s: unexpected metric type %T", name, data)
		}
	}
	return values
}

func scalar[N int64 | float64](t testing.TB, name string, points []metricdata.DataPoint[N]) float64 {
	t.Helper()
	if len(points) != 1 || points[0].Attributes.Len() != 0 {
		t.Fatalf("%s: want one unlabelled point, got %+v", name, points)
	}
	return float64(points[0].Value)
}
