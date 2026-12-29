package exportmetrics

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRegisterReportsAggregateBacklog(t *testing.T) {
	provider, reader := metrics.New(t)
	registration, err := Register(provider.Meter("test"), func(context.Context) (Backlog, error) {
		return Backlog{PendingSessions: 3, PendingEntries: 17}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()

	got := metrics.Collect(t, reader)
	for name, want := range map[string]int64{
		"sampler_history_export_pending_sessions": 3,
		"sampler_history_export_pending_entries":  17,
	} {
		data, ok := got[name].Data.(metricdata.Gauge[int64])
		if !ok || len(data.DataPoints) != 1 || data.DataPoints[0].Value != want || len(data.DataPoints[0].Attributes.ToSlice()) != 0 {
			t.Fatalf("%s = %#v, want one aggregate gauge with value %d", name, got[name].Data, want)
		}
	}
}

func TestOldestPendingAge(t *testing.T) {
	provider, reader := metrics.New(t)
	backlog := Backlog{PendingEntries: 1, OldestPendingAt: time.Now().Add(-time.Minute)}
	registration, err := Register(provider.Meter("test"), func(context.Context) (Backlog, error) {
		return backlog, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	const name = "sampler_history_export_oldest_pending_age_seconds"
	age := metrics.Collect(t, reader)[name].Data.(metricdata.Gauge[float64]).DataPoints[0]
	if age.Value < 60 || age.Attributes.Len() != 0 {
		t.Fatalf("oldest age = %+v", age)
	}
	backlog.OldestPendingAt = time.Time{}
	if metrics.Collect(t, reader)[name].Data != nil {
		t.Fatal("unknown age reported for nonempty queue")
	}
	backlog = Backlog{}
	if age := metrics.Collect(t, reader)[name].Data.(metricdata.Gauge[float64]).DataPoints[0].Value; age != 0 {
		t.Fatalf("empty backlog age = %f", age)
	}
}

func TestRegisterReadFailureDoesNotSuppressUnrelatedMetrics(t *testing.T) {
	provider, reader := metrics.New(t)
	counter, err := provider.Meter("test").Int64Counter("unrelated_total")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(t.Context(), 1)
	registration, err := Register(provider.Meter("test"), func(context.Context) (Backlog, error) {
		return Backlog{}, errors.New("database unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()

	got := metrics.Collect(t, reader)
	if _, ok := got["sampler_history_export_pending_entries"]; ok {
		t.Fatal("failed backlog sample should omit the gauge")
	}
	if sum, ok := got["unrelated_total"].Data.(metricdata.Sum[int64]); !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("unrelated counter = %#v, want 1", got["unrelated_total"].Data)
	}
}
