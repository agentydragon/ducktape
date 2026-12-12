package samplermetrics

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestJavaScriptSendJournal(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := t.Context()
	for _, method := range []string{"session/execute", "session/wait", "unbounded-id"} {
		frame := map[string]any{"type": "operation/request", "request": map[string]any{"method": method}}
		JavaScriptSendJournal(ctx, frame, 250*time.Millisecond, nil)
	}
	JavaScriptSendJournal(ctx, nil, 250*time.Millisecond, context.Canceled)
	got := collectMetrics(t, reader)["sampler_javascript_send_journal_seconds"].(metricdata.Histogram[float64])
	want := map[string]bool{"execute/ok": true, "wait/ok": true, "other/ok": true, "other/error": true}
	for _, point := range got.DataPoints {
		labels := stringAttributes(point.Attributes.ToSlice())
		key := labels["operation"] + "/" + labels["outcome"]
		if len(labels) != 2 || !want[key] || point.Count != 1 || point.Sum != 0.25 {
			t.Fatal(point)
		}
		delete(want, key)
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}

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
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	tx, finish := TrackTransaction(ctx, "sampler.finish")
	Boundary(tx, true, true)
	finish(false)
	tx, finish = TrackTransaction(ctx, "sampler.begin")
	Boundary(tx, false, false)
	finish(true)
	got := collectMetrics(t, reader)
	for _, name := range []string{
		"sampler_sampling_result_to_cell_dispatch_seconds",
		"sampler_cell_result_to_sampling_dispatch_seconds",
		"sampler_handoff_phase_seconds",
	} {
		if histogramCount(got[name]) != 0 {
			t.Fatalf("uncommitted result contributed to %s: %+v", name, got[name])
		}
	}
}

func TestHandoffPhasesDecomposeGapAndGroupTransactions(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	result, finish := TrackTransaction(ctx, "sampler.finish")
	Boundary(result, true, true)
	finish(true)

	_, finish = TrackTransaction(ctx, "sampler.read")
	finish(true)

	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, false, false)
	finish(true)

	got := collectMetrics(t, reader)
	total := got["sampler_sampling_result_to_cell_dispatch_seconds"].(metricdata.Histogram[float64])
	if len(total.DataPoints) != 1 || total.DataPoints[0].Count != 1 {
		t.Fatalf("total gap samples: %+v", total.DataPoints)
	}
	phases := got["sampler_handoff_phase_seconds"].(metricdata.Histogram[float64])
	phaseSums := map[string]float64{}
	for _, point := range phases.DataPoints {
		labels := stringAttributes(point.Attributes.ToSlice())
		if labels["direction"] != "model_to_cell" {
			t.Fatalf("phase direction labels: %v", labels)
		}
		phaseSums[labels["phase"]] = point.Sum
	}
	for _, phase := range []string{"result_transaction_finish", "intervening_transactions", "dispatch_transaction_begin", "outside_transactions"} {
		if _, ok := phaseSums[phase]; !ok {
			t.Fatalf("missing phase %q in %v", phase, phaseSums)
		}
	}
	var decomposed float64
	for _, duration := range phaseSums {
		decomposed += duration
	}
	if math.Abs(decomposed-total.DataPoints[0].Sum) > 1e-9 {
		t.Fatalf("phase sum %f does not decompose gap %f", decomposed, total.DataPoints[0].Sum)
	}

	intervening := got["sampler_handoff_intervening_transaction_seconds"].(metricdata.Histogram[float64])
	if len(intervening.DataPoints) != 1 || intervening.DataPoints[0].Count != 1 {
		t.Fatalf("intervening group samples: %+v", intervening.DataPoints)
	}
	labels := stringAttributes(intervening.DataPoints[0].Attributes.ToSlice())
	if labels["direction"] != "model_to_cell" || labels["operation_group"] != "read" {
		t.Fatalf("intervening labels: %v", labels)
	}
	if math.Abs(intervening.DataPoints[0].Sum-phaseSums["intervening_transactions"]) > 1e-9 {
		t.Fatalf("group sum %f differs from middle phase %f", intervening.DataPoints[0].Sum, phaseSums["intervening_transactions"])
	}
}

func TestHandoffKeepsSameTransactionTotalAndSkipsAmbiguousPhases(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	transaction, finish := TrackTransaction(ctx, "sampler.finish")
	Boundary(transaction, true, true)
	Boundary(transaction, false, false)
	finish(true)

	result, finishResult := TrackTransaction(ctx, "sampler.finish")
	Boundary(result, true, true)
	_, finishObserver := TrackTransaction(ctx, "sampler.read")
	finishResult(true)
	finishObserver(true)
	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, false, false)
	finish(true)

	got := collectMetrics(t, reader)
	if count := histogramCount(got["sampler_sampling_result_to_cell_dispatch_seconds"]); count != 2 {
		t.Fatalf("total gap count %d, want 2", count)
	}
	if count := histogramCount(got["sampler_handoff_phase_seconds"]); count != 0 {
		t.Fatalf("overlapping handoff was attributed to phases: %+v", got["sampler_handoff_phase_seconds"])
	}
}

func TestHandoffCellToModelDirection(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	result, finish := TrackTransaction(ctx, "sampler.cell_result")
	Boundary(result, false, true)
	finish(true)
	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, true, false)
	finish(true)

	got := collectMetrics(t, reader)
	total := got["sampler_cell_result_to_sampling_dispatch_seconds"].(metricdata.Histogram[float64])
	if histogramCount(total) != 1 {
		t.Fatalf("cell-to-model total samples: %+v", total.DataPoints)
	}
	phases := got["sampler_handoff_phase_seconds"].(metricdata.Histogram[float64])
	if len(phases.DataPoints) != 4 {
		t.Fatalf("phase samples: %+v", phases.DataPoints)
	}
	for _, point := range phases.DataPoints {
		labels := stringAttributes(point.Attributes.ToSlice())
		if labels["direction"] != "cell_to_model" {
			t.Fatalf("phase direction labels: %v", labels)
		}
	}
}

func testInstruments(t *testing.T) (*sdk.ManualReader, *instruments) {
	t.Helper()
	reader := sdk.NewManualReader()
	mp := sdk.NewMeterProvider(sdk.WithReader(reader))
	i := newInstruments(mp.Meter("test-handoff"))
	previous := defaultMetrics
	defaultMetrics = func() *instruments { return i }
	t.Cleanup(func() {
		defaultMetrics = previous
		if err := mp.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	})
	return reader, i
}

func collectMetrics(t *testing.T, reader *sdk.ManualReader) map[string]metricdata.Aggregation {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]metricdata.Aggregation{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			got[m.Name] = m.Data
		}
	}
	return got
}

func histogramCount(data metricdata.Aggregation) uint64 {
	if data == nil {
		return 0
	}
	count := uint64(0)
	switch histogram := data.(type) {
	case metricdata.Histogram[float64]:
		for _, point := range histogram.DataPoints {
			count += point.Count
		}
	}
	return count
}

func stringAttributes(attributes []attribute.KeyValue) map[string]string {
	result := make(map[string]string, len(attributes))
	for _, item := range attributes {
		result[string(item.Key)] = item.Value.AsString()
	}
	return result
}
