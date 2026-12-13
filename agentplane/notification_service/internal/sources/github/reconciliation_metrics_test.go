package github

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestReconciliationMetricsRecordAttemptDelayAndOutcome(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})
	metrics, err := newReconciliationMetrics(provider.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now().Add(-3 * time.Second)
	scheduled := started.Add(-2 * time.Second)
	metrics.attempt(context.Background(), started, &scheduled)
	metrics.finish(context.Background(), started, "deferred")

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	wantMetrics := map[string]bool{
		reconciliationAttemptsMetric:   false,
		reconciliationCompletedMetric:  false,
		reconciliationDurationMetric:   false,
		reconciliationStartDelayMetric: false,
	}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			if _, ok := wantMetrics[item.Name]; !ok {
				continue
			}
			wantMetrics[item.Name] = true
			switch item.Name {
			case reconciliationAttemptsMetric, reconciliationCompletedMetric:
				if item.Unit == "" {
					t.Errorf("counter %q has no unit", item.Name)
				}
				data, ok := item.Data.(metricdata.Sum[int64])
				if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Value != 1 {
					t.Errorf("counter %q data = %#v, want one recorded attempt", item.Name, item.Data)
					continue
				}
				attributes := data.DataPoints[0].Attributes.ToSlice()
				if item.Name == reconciliationCompletedMetric {
					if len(attributes) != 1 || attributes[0].Key != "outcome" || attributes[0].Value.AsString() != "deferred" {
						t.Errorf("completed attributes = %#v, want only outcome=deferred", attributes)
					}
				} else if len(attributes) != 0 {
					t.Errorf("attempt attributes = %#v, want none", attributes)
				}
			case reconciliationDurationMetric, reconciliationStartDelayMetric:
				if item.Unit != "s" {
					t.Errorf("histogram %q unit = %q, want seconds", item.Name, item.Unit)
				}
				data, ok := item.Data.(metricdata.Histogram[float64])
				if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Count != 1 {
					t.Errorf("histogram %q data = %#v, want one sample", item.Name, item.Data)
					continue
				}
				if item.Name == reconciliationDurationMetric && data.DataPoints[0].Sum < 2.5 {
					t.Errorf("reconciliation duration = %.3fs, want at least 2.5s", data.DataPoints[0].Sum)
				}
				if item.Name == reconciliationStartDelayMetric && data.DataPoints[0].Sum < 1.8 {
					t.Errorf("reconciliation start delay = %.3fs, want at least 1.8s", data.DataPoints[0].Sum)
				}
				if attributes := data.DataPoints[0].Attributes.ToSlice(); len(attributes) != 0 {
					t.Errorf("histogram %q attributes = %#v, want none", item.Name, attributes)
				}
			}
		}
	}
	for name, found := range wantMetrics {
		if !found {
			t.Errorf("OTel metric %q was not recorded", name)
		}
	}
}

func TestProcessRecordsAnErrorOutcome(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})
	metrics, err := newReconciliationMetrics(provider.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}
	instance := &Provider{metrics: metrics}
	if err := instance.Process(context.Background(), subscriptionstore.Claim{}, subscriptionstore.DueSubscription{}); err == nil {
		t.Fatal("Process returned nil for an unbound subscription")
	}

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			if item.Name != reconciliationCompletedMetric {
				continue
			}
			data, ok := item.Data.(metricdata.Sum[int64])
			if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Value != 1 {
				t.Fatalf("completed data = %#v, want one error", item.Data)
			}
			value, exists := data.DataPoints[0].Attributes.Value(attribute.Key("outcome"))
			if !exists || value.AsString() != "error" {
				t.Fatalf("completed outcome = %q (present=%v), want error", value.AsString(), exists)
			}
			return
		}
	}
	t.Fatalf("OTel metric %q was not recorded by Process", reconciliationCompletedMetric)
}

func TestReconciliationOutcomeClassifiesDeferredAndSupersededWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want string
	}{
		{name: "deferred", ctx: context.Background(), err: &sources.ProviderDeferred{}, want: "deferred"},
		{name: "superseded", ctx: context.Background(), err: subscriptionstore.ErrClaimLost, want: "superseded"},
		{name: "canceled", ctx: ctx, err: context.Canceled, want: "canceled"},
		{name: "timeout", ctx: context.Background(), err: context.DeadlineExceeded, want: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reconciliationOutcome(tc.ctx, tc.err); got != tc.want {
				t.Fatalf("reconciliationOutcome() = %q, want %q", got, tc.want)
			}
		})
	}
}
