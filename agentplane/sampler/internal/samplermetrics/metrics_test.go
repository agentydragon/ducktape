package samplermetrics

import (
	"strings"
	"testing"
	"time"

	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestStream(t *testing.T) {
	ctx := t.Context()
	reader := sdk.NewManualReader()
	mp := sdk.NewMeterProvider(sdk.WithReader(reader))
	defer mp.Shutdown(ctx)
	i := newInstruments(mp.Meter("test"))
	collect := func(pending int64) map[string]metricdata.Aggregation {
		t.Helper()
		var data metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &data); err != nil {
			t.Fatal(err)
		}
		got := map[string]metricdata.Aggregation{}
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				got[m.Name] = m.Data
			}
		}
		if n := got["sampler_pending_provider_events"].(metricdata.Gauge[int64]).DataPoints[0].Value; n != pending {
			t.Fatalf("pending %d, want %d", n, pending)
		}
		if age := got["sampler_oldest_unpersisted_event_age_seconds"].(metricdata.Gauge[float64]).DataPoints[0].Value; (age > 0) != (pending > 0) {
			t.Fatalf("age %f for pending %d", age, pending)
		}
		return got
	}
	s := &Stream{ctx: ctx, metrics: i, Reader: strings.NewReader(": ping\n\nda")}
	buf := make([]byte, 256)
	if _, err := s.Read(buf); err != nil {
		t.Fatal(err)
	}
	collect(0)
	s.Reader = strings.NewReader("ta: first\r\ndata: more\r\n\r\ndata: second\n\ndata: partial")
	if _, err := s.Read(buf); err != nil {
		t.Fatal(err)
	}
	collect(2)
	s.Parsed([]byte(`{"created_at":100,"completed_at":107}`))
	s.Persisted(true)
	got := collect(1)
	if h := got["sampler_provider_generation_seconds"].(metricdata.Histogram[float64]); h.DataPoints[0].Sum != 7 {
		t.Fatal(h)
	}
	if h := got["sampler_wire_to_projection_seconds"].(metricdata.Histogram[float64]); h.DataPoints[0].Count != 1 {
		t.Fatal(h)
	}
	s.Parsed([]byte(`{}`))
	s.Close()
	if h := collect(0)["sampler_provider_completion_lag_seconds"].(metricdata.Histogram[float64]); h.DataPoints[0].Count != 1 {
		t.Fatal(h)
	}
}

func TestBoundariesOnlyAfterCommit(t *testing.T) {
	ctx := WithTurn(t.Context())
	tx, commit := TrackTransaction(ctx)
	Boundary(tx, true, true)
	state := ctx.Value(turnKey{}).(*turn)
	if !state.last.IsZero() {
		t.Fatal("published before commit")
	}
	commit()
	if state.last.IsZero() || state.last.After(time.Now()) {
		t.Fatal(state.last)
	}
	tx, commit = TrackTransaction(ctx)
	Boundary(tx, false, false)
	commit()
	if !state.last.IsZero() {
		t.Fatal("dispatch did not consume result")
	}
}
