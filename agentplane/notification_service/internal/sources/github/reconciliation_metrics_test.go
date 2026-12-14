package github

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestReconciliationMetricsRecordAttemptDelayAndOutcome(t *testing.T) {
	provider, reader := metrics.New(t)
	instruments, err := newReconciliationMetrics(provider.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now().Add(-3 * time.Second)
	scheduled := started.Add(-2 * time.Second)
	instruments.attempt(context.Background(), started, &scheduled)
	instruments.finish(context.Background(), started, "deferred")

	collected := metrics.Collect(t, reader)
	for _, name := range []string{
		reconciliationAttemptsMetric,
		reconciliationCompletedMetric,
		reconciliationDurationMetric,
		reconciliationStartDelayMetric,
	} {
		item, ok := collected[name]
		if !ok {
			t.Errorf("metric %q was not recorded", name)
			continue
		}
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

func TestProcessRecordsAnErrorOutcome(t *testing.T) {
	provider, reader := metrics.New(t)
	instruments, err := newReconciliationMetrics(provider.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}
	instance := &Provider{metrics: instruments}
	if err := instance.Process(context.Background(), subscriptionstore.Claim{}, subscriptionstore.DueSubscription{}); err == nil {
		t.Fatal("Process returned nil for an unbound subscription")
	}

	item := metrics.Collect(t, reader)[reconciliationCompletedMetric]
	data, ok := item.Data.(metricdata.Sum[int64])
	if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Value != 1 {
		t.Fatalf("completed data = %#v, want one error", item.Data)
	}
	value, exists := data.DataPoints[0].Attributes.Value(attribute.Key("outcome"))
	if !exists || value.AsString() != "error" {
		t.Fatalf("completed outcome = %q (present=%v), want error", value.AsString(), exists)
	}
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

func TestCommentRepairMetricCountsVersionsByCategory(t *testing.T) {
	provider, reader := metrics.New(t)
	instruments, err := newReconciliationMetrics(provider.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}
	instruments.comments(t.Context(), "issue_comment", 2)
	instruments.comments(t.Context(), "issue_comment", 0)
	counter := metrics.Collect(t, reader)[commentRepairsMetric]
	data, ok := counter.Data.(metricdata.Sum[int64])
	if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Value != 2 {
		t.Fatalf("comment versions = %#v, want 2", counter.Data)
	}
	attrs := data.DataPoints[0].Attributes.ToSlice()
	if len(attrs) != 1 || attrs[0] != attribute.String("event", "issue_comment") {
		t.Fatalf("comment attributes = %v, want only event", attrs)
	}
}
