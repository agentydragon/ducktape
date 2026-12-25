package samplermetrics

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRecoveryMetrics(t *testing.T) {
	provider, reader := metrics.New(t)
	age := 28.75
	snapshot := RecoveryStats{
		Recoveries: 4, SuccessfulTurns: 1, BlockedSessions: 5, RepeatedRecoveries: 1,
		WaitingSessions: 2, WaitingUnknownAgeSessions: 1, OldestWaitingAgeSeconds: &age,
		AbandonedIntents: 6, AbandonedCells: 3, AbandonedProcesses: 4,
	}
	registration, err := RegisterRecovery(provider.Meter("test"), func(context.Context) (RecoveryStats, error) {
		return snapshot, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	instruments := metrics.Collect(t, reader)
	abandonments := instruments["sampler_native_recovery_abandonments_total"].Data.(metricdata.Sum[int64])
	delete(instruments, "sampler_native_recovery_abandonments_total")
	want := map[string]int64{"intent": 6, "cell": 3, "process": 4}
	for _, point := range abandonments.DataPoints {
		kind, ok := point.Attributes.Value("kind")
		if !ok || point.Attributes.Len() != 1 || want[kind.AsString()] != point.Value {
			t.Fatalf("abandonments: unexpected sample %+v", point)
		}
		delete(want, kind.AsString())
	}
	if len(want) > 0 {
		t.Fatalf("missing abandonment samples: %v", want)
	}
	scalars := metrics.ScalarValues(t, instruments)
	if scalars["sampler_native_recoveries_total"] != 4 || scalars["sampler_native_recovery_successful_turns_total"] != 1 ||
		scalars["sampler_blocked_sessions"] != 5 || scalars["sampler_native_recovery_repeated_total"] != 1 ||
		scalars["sampler_native_recovery_waiting_sessions"] != 2 || scalars["sampler_native_recovery_waiting_unknown_age_sessions"] != 1 ||
		scalars["sampler_native_recovery_oldest_waiting_age_seconds"] != age {
		t.Fatalf("unexpected recovery metrics: %v", scalars)
	}
	snapshot.OldestWaitingAgeSeconds = nil
	snapshot.WaitingSessions = 1
	if got := metrics.Collect(t, reader); got["sampler_native_recovery_oldest_waiting_age_seconds"].Data != nil {
		t.Fatal("reported an age with only unknown-age Sessions waiting")
	}
	snapshot.WaitingSessions, snapshot.WaitingUnknownAgeSessions = 0, 0
	idleAge := metrics.Collect(t, reader)["sampler_native_recovery_oldest_waiting_age_seconds"]
	if got := idleAge.Data.(metricdata.Gauge[float64]).DataPoints[0].Value; got != 0 {
		t.Fatalf("oldest wait with no waiting Sessions = %v, want 0", got)
	}
}

func TestRecoveryOperationFailuresStartAtZero(t *testing.T) {
	provider, reader := metrics.New(t)
	newRecoveryOperationFailures(provider.Meter("test"))
	points := metrics.Collect(t, reader)["sampler_recovery_operation_failures_total"].Data.(metricdata.Sum[int64]).DataPoints
	if len(points) != 8 {
		t.Fatalf("got %d recovery failure series, want 8", len(points))
	}
	for _, point := range points {
		if point.Value != 0 {
			t.Fatalf("initial recovery failure count = %d, want 0", point.Value)
		}
	}
}

func TestJavaScriptSendJournal(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := t.Context()
	for _, method := range []string{"session/execute", "session/wait", "unbounded-id"} {
		frame := map[string]any{"type": "operation/request", "request": map[string]any{"method": method}}
		JavaScriptSendJournal(ctx, frame, 250*time.Millisecond, nil)
	}
	JavaScriptSendJournal(ctx, nil, 250*time.Millisecond, context.Canceled)
	got := metrics.Collect(t, reader)["sampler_javascript_send_journal_seconds"].Data.(metricdata.Histogram[float64])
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

func TestDatabaseTransactionPhases(t *testing.T) {
	provider, reader := metrics.New(t)
	i := newInstruments(provider.Meter("test"))
	i.recordDatabaseTransactionPhase(t.Context(), "begin", 3*time.Millisecond)
	i.recordDatabaseTransactionPhase(t.Context(), "name", 5*time.Millisecond)
	got := metrics.Collect(t, reader)["sampler_database_transaction_phase_seconds"].Data.(metricdata.Histogram[float64])
	want := map[string]float64{"begin": .003, "name": .005}
	for _, point := range got.DataPoints {
		labels := stringAttributes(point.Attributes.ToSlice())
		phase := labels["phase"]
		if len(labels) != 1 || point.Count != 1 || math.Abs(point.Sum-want[phase]) > 1e-9 {
			t.Fatal(point)
		}
		delete(want, phase)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func TestStream(t *testing.T) {
	ctx := t.Context()
	mp, reader := metrics.New(t)
	i := newInstruments(mp.Meter("test"))
	collect := func(pending int64) map[string]metricdata.Metrics {
		t.Helper()
		got := metrics.Collect(t, reader)
		if n := got["sampler_pending_provider_events"].Data.(metricdata.Gauge[int64]).DataPoints[0].Value; n != pending {
			t.Fatalf("pending %d, want %d", n, pending)
		}
		if age := got["sampler_oldest_unpersisted_event_age_seconds"].Data.(metricdata.Gauge[float64]).DataPoints[0].Value; (age > 0) != (pending > 0) {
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
	if h := got["sampler_provider_generation_seconds"].Data.(metricdata.Histogram[float64]); h.DataPoints[0].Sum != 7 {
		t.Fatal(h)
	}
	if h := got["sampler_wire_to_projection_seconds"].Data.(metricdata.Histogram[float64]); h.DataPoints[0].Count != 1 {
		t.Fatal(h)
	}
	// An overlapping read completes the partial frame while the previous
	// frame is still in the store. Oldest age advances only at commit.
	first := s.at
	s.Reader = strings.NewReader("\n\ndata: fourth\n\n")
	if _, err := s.Read(buf); err != nil {
		t.Fatal(err)
	}
	collect(3)
	if s.at != first {
		t.Fatal("overlap changed oldest pending timestamp")
	}
	s.Parsed([]byte(`{}`))
	s.Persisted(true)
	collect(2)
	if s.at != s.lastReadAt {
		t.Fatal("projection did not advance to next read")
	}
	s.Close()
	if h := collect(0)["sampler_provider_completion_lag_seconds"].Data.(metricdata.Histogram[float64]); h.DataPoints[0].Count != 1 {
		t.Fatal(h)
	}
}

func TestMessageStream(t *testing.T) {
	ctx := t.Context()
	mp, reader := metrics.New(t)
	i := newInstruments(mp.Meter("test"))
	pending := func(want int64) {
		t.Helper()
		got := metrics.Collect(t, reader)
		if n := got["sampler_pending_provider_events"].Data.(metricdata.Gauge[int64]).DataPoints[0].Value; n != want {
			t.Fatalf("pending %d, want %d", n, want)
		}
	}
	s := &Stream{ctx: ctx, metrics: i, messages: true}
	first := time.Now().Add(-3 * time.Second)
	second, third := first.Add(time.Second), first.Add(2*time.Second)
	s.Received(first)
	s.Received(second)
	pending(2)
	s.Parsed(nil)
	s.Persisted(true)
	pending(1)
	// Each message is its own group: the oldest pending one is the next unpersisted message.
	if s.at != second {
		t.Fatalf("oldest pending %v, want the second message's %v", s.at, second)
	}
	s.Received(third)
	pending(2)
	if s.at != second {
		t.Fatal("a newer message changed the oldest pending timestamp")
	}
	s.Parsed(nil)
	s.Persisted(true)
	if s.at != third {
		t.Fatalf("oldest pending %v, want the third message's %v", s.at, third)
	}
	s.Parsed([]byte(`{"created_at":100,"completed_at":107}`))
	s.Persisted(true)
	s.TerminalCommitted()
	pending(0)
	got := metrics.Collect(t, reader)
	if h := got["sampler_terminal_wire_reads"].Data.(metricdata.Histogram[int64]); h.DataPoints[0].Sum != 1 {
		t.Fatalf("terminal wire reads %+v, want one read", h.DataPoints[0])
	}
	if h := got["sampler_terminal_first_read_to_commit_seconds"].Data.(metricdata.Histogram[float64]); h.DataPoints[0].Sum < 1 {
		t.Fatalf("terminal first read to commit %+v, want at least the second since the third message", h.DataPoints[0])
	}
	s.Close()
	pending(0)
}

func TestBoundariesOnlyAfterCommit(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	tx, finish := TrackTransaction(ctx, "sampler.finish")
	Boundary(tx, "model", true, true)
	finish(false)
	tx, finish = TrackTransaction(ctx, "sampler.begin")
	Boundary(tx, "cell", false, false)
	finish(true)
	got := metrics.Collect(t, reader)
	for _, name := range []string{
		"sampler_sampling_result_to_cell_dispatch_seconds",
		"sampler_cell_result_to_sampling_dispatch_seconds",
		"sampler_handoff_phase_seconds",
	} {
		if histogramCount(got[name].Data) != 0 {
			t.Fatalf("uncommitted result contributed to %s: %+v", name, got[name].Data)
		}
	}
}

func TestHandoffPhasesDecomposeGapAndGroupTransactions(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	result, finish := TrackTransaction(ctx, "sampler.finish")
	Boundary(result, "model", true, true)
	finish(true)

	_, finish = TrackTransaction(ctx, "sampler.read")
	finish(true)

	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, "cell", false, false)
	finish(true)

	got := metrics.Collect(t, reader)
	total := got["sampler_sampling_result_to_cell_dispatch_seconds"].Data.(metricdata.Histogram[float64])
	if len(total.DataPoints) != 1 || total.DataPoints[0].Count != 1 {
		t.Fatalf("total gap samples: %+v", total.DataPoints)
	}
	phases := got["sampler_handoff_phase_seconds"].Data.(metricdata.Histogram[float64])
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

	intervening := got["sampler_handoff_intervening_transaction_seconds"].Data.(metricdata.Histogram[float64])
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
	Boundary(transaction, "model", true, true)
	Boundary(transaction, "cell", false, false)
	finish(true)

	result, finishResult := TrackTransaction(ctx, "sampler.finish")
	Boundary(result, "model", true, true)
	_, finishObserver := TrackTransaction(ctx, "sampler.read")
	finishResult(true)
	finishObserver(true)
	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, "cell", false, false)
	finish(true)

	got := metrics.Collect(t, reader)
	if count := histogramCount(got["sampler_sampling_result_to_cell_dispatch_seconds"].Data); count != 2 {
		t.Fatalf("total gap count %d, want 2", count)
	}
	if count := histogramCount(got["sampler_handoff_phase_seconds"].Data); count != 0 {
		t.Fatalf("overlapping handoff was attributed to phases: %+v", got["sampler_handoff_phase_seconds"].Data)
	}
}

func TestHandoffCellToModelDirection(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := WithTurn(t.Context())
	result, finish := TrackTransaction(ctx, "sampler.cell_result")
	Boundary(result, "cell", false, true)
	finish(true)
	dispatch, finish := TrackTransaction(ctx, "sampler.begin")
	Boundary(dispatch, "model", true, false)
	finish(true)

	got := metrics.Collect(t, reader)
	total := got["sampler_cell_result_to_sampling_dispatch_seconds"].Data.(metricdata.Histogram[float64])
	if histogramCount(total) != 1 {
		t.Fatalf("cell-to-model total samples: %+v", total.DataPoints)
	}
	phases := got["sampler_handoff_phase_seconds"].Data.(metricdata.Histogram[float64])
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
	mp, reader := metrics.New(t)
	i := newInstruments(mp.Meter("test-handoff"))
	previous := defaultMetrics
	defaultMetrics = func() *instruments { return i }
	t.Cleanup(func() { defaultMetrics = previous })
	return reader, i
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

func TestRequestHandoffIncludesCommitAndPreparation(t *testing.T) {
	for _, shared := range []bool{true, false} {
		direction, path := "model_to_cell", "shared"
		if !shared {
			direction, path = "cell_to_model", "separate"
		}
		t.Run(path, func(t *testing.T) {
			reader, _ := testInstruments(t)
			ctx := WithTurn(t.Context())
			start := time.Now()
			resultReady(WithRequest(ctx, "result"), start)
			// A failed settlement must neither publish the dispatch nor lose the receive time.
			tx, finish := TrackTransaction(ctx, "sampler.finish")
			Boundary(tx, "result", shared, true)
			Boundary(tx, "dispatch", !shared, false)
			finish(false)
			send := WithRequest(ctx, "dispatch")
			requestStart(send, start.Add(time.Millisecond))
			tx, finish = TrackTransaction(ctx, "sampler.finish")
			Boundary(tx, "result", shared, true)
			if !shared {
				finish(true)
				tx, finish = TrackTransaction(ctx, "sampler.begin")
			}
			Boundary(tx, "dispatch", !shared, false)
			requestStart(send, start.Add(50*time.Millisecond))
			finish(true)
			requestStart(WithRequest(ctx, "other"), start.Add(200*time.Millisecond))
			requestStart(send, start.Add(300*time.Millisecond))
			requestStart(send, start.Add(time.Second))
			EndTurn(ctx, false)
			got := metrics.Collect(t, reader)
			var wantPhases uint64
			if shared {
				wantPhases = 4
			}
			if n := histogramCount(got["sampler_shared_handoff_phase_seconds"].Data); n != wantPhases {
				t.Fatalf("got %d shared phases after retry, want %d", n, wantPhases)
			}
			points := got["sampler_handoff_to_request_seconds"].Data.(metricdata.Histogram[float64]).DataPoints
			if len(points) != 1 || points[0].Count != 1 || points[0].Sum != 0.3 {
				t.Fatalf("latency %+v", points)
			}
			labels := stringAttributes(points[0].Attributes.ToSlice())
			if labels["direction"] != direction || labels["commit_path"] != path || len(labels) != 2 {
				t.Fatal(labels)
			}
			pairs := got["sampler_handoff_pairs_total"].Data.(metricdata.Sum[int64]).DataPoints
			if len(pairs) != 1 || pairs[0].Value != 1 || stringAttributes(pairs[0].Attributes.ToSlice())["outcome"] != "paired_"+path {
				t.Fatal(pairs)
			}
		})
	}
}

func TestSharedHandoffPhases(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		sampling                       bool
		direction                      string
		result, dispatch, commit, send time.Duration
		valid                          bool
	}{
		{"model", true, "model_to_cell", 1, 3, 6, 10, true},
		{"tool", false, "cell_to_model", 0, 2, 2, 7, true},
		{"send before commit", false, "cell_to_model", 1, 3, 6, 5, false},
		{"reversed marks", true, "model_to_cell", 3, 1, 6, 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, _ := testInstruments(t)
			ctx := WithTurn(t.Context())
			start := time.Now()
			at := func(ms time.Duration) time.Time { return start.Add(ms * time.Millisecond) }
			resultReady(WithRequest(ctx, "result"), start)
			tx := &trackedTransaction{started: start, marks: []boundary{
				{intent: "result", at: at(tc.result), sampling: tc.sampling, result: true},
				{intent: "dispatch", at: at(tc.dispatch), sampling: !tc.sampling},
			}}
			tr := ctx.Value(turnKey{}).(*turn)
			tr.finishTransaction(ctx, tx, at(tc.commit), true)
			send := WithRequest(ctx, "dispatch")
			requestStart(send, at(tc.send))
			requestStart(send, at(tc.send+1))
			got := metrics.Collect(t, reader)
			total := got["sampler_handoff_to_request_seconds"].Data.(metricdata.Histogram[float64]).DataPoints
			if len(total) != 1 || total[0].Count != 1 || total[0].Sum != at(tc.send).Sub(start).Seconds() {
				t.Fatalf("request latency %+v", total)
			}
			phases := got["sampler_shared_handoff_phase_seconds"].Data
			if !tc.valid {
				if histogramCount(phases) != 0 {
					t.Fatal("published unordered phases")
				}
				return
			}
			want := map[string]time.Duration{
				"ready_to_result":    tc.result,
				"result_to_dispatch": tc.dispatch - tc.result,
				"dispatch_to_commit": tc.commit - tc.dispatch,
				"commit_to_request":  tc.send - tc.commit,
			}
			var sum float64
			for _, point := range phases.(metricdata.Histogram[float64]).DataPoints {
				labels := stringAttributes(point.Attributes.ToSlice())
				ms, ok := want[labels["phase"]]
				if !ok || len(labels) != 2 || labels["direction"] != tc.direction || point.Count != 1 || point.Sum != (ms*time.Millisecond).Seconds() {
					t.Fatalf("unexpected point %+v", point)
				}
				delete(want, labels["phase"])
				sum += point.Sum
			}
			if len(want) > 0 || math.Abs(sum-total[0].Sum) > 1e-9 {
				t.Fatalf("missing %v, phase sum %g, total %g", want, sum, total[0].Sum)
			}
		})
	}
}

func TestRequestHandoffCoverage(t *testing.T) {
	reader, _ := testInstruments(t)
	for _, outcome := range []string{"missing_start", "missing_send", "superseded", "interrupted", "terminal", "initial", "same_direction"} {
		ctx := WithTurn(t.Context())
		tx, finish := TrackTransaction(ctx, "sampler.finish")
		if outcome != "initial" {
			Boundary(tx, "first", true, true)
		}
		if outcome != "terminal" {
			Boundary(tx, "next", outcome == "same_direction", false)
		}
		finish(true)
		switch outcome {
		case "missing_start", "initial", "same_direction":
			RequestStart(WithRequest(ctx, "next"))
		case "superseded":
			tx, finish = TrackTransaction(ctx, "sampler.begin")
			Boundary(tx, "another", false, false)
			finish(true)
		}
		EndTurn(ctx, outcome == "interrupted")
		EndTurn(ctx, false)
	}
	got := metrics.Collect(t, reader)
	if histogramCount(got["sampler_handoff_to_request_seconds"].Data) != 0 || histogramCount(got["sampler_shared_handoff_phase_seconds"].Data) != 0 {
		t.Fatal("unexpected latency sample")
	}
	remaining := map[string]bool{"missing_start": true, "missing_send": true, "interrupted": true, "superseded": true}
	for _, p := range got["sampler_handoff_pairs_total"].Data.(metricdata.Sum[int64]).DataPoints {
		labels := stringAttributes(p.Attributes.ToSlice())
		if !remaining[labels["outcome"]] || labels["direction"] != "model_to_cell" || p.Value != 1 || len(labels) != 2 {
			t.Fatal(p)
		}
		delete(remaining, labels["outcome"])
	}
	if len(remaining) > 0 {
		t.Fatal(remaining)
	}
}

func TestTurnCheckpointLookups(t *testing.T) {
	reader, _ := testInstruments(t)
	TurnCheckpointLookup(t.Context(), "empty", false)
	TurnCheckpointLookup(t.Context(), "steering", true)
	TurnCheckpointLookup(t.Context(), "steering", true)
	TurnCheckpointLookup(t.Context(), "notification", false)
	got := metrics.Collect(t, reader)["sampler_turn_checkpoint_lookups_total"].Data.(metricdata.Sum[int64])
	want := map[string]int64{"empty/reload": 1, "steering/reuse": 2, "notification/reload": 1}
	for _, point := range got.DataPoints {
		labels := stringAttributes(point.Attributes.ToSlice())
		key := labels["source"] + "/" + labels["outcome"]
		if len(labels) != 2 || want[key] != point.Value {
			t.Fatal(point)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func TestProviderRenderCache(t *testing.T) {
	reader, _ := testInstruments(t)
	ctx := t.Context()
	ProviderRenderCache(ctx, 0, 4, false, false)
	ProviderRenderCache(ctx, 3, 1, true, false)
	ProviderRenderCache(ctx, 4, 10, true, true)
	ProviderRenderCache(ctx, 0, 2, true, false)

	got := metrics.Collect(t, reader)
	wantRows := map[string]int64{"working_set": 7, "database": 17}
	for _, p := range got["sampler_provider_render_cache_rows_total"].Data.(metricdata.Sum[int64]).DataPoints {
		labels := stringAttributes(p.Attributes.ToSlice())
		source := labels["source"]
		if len(labels) != 1 || wantRows[source] != p.Value {
			t.Fatal(p)
		}
		delete(wantRows, source)
	}
	if len(wantRows) != 0 {
		t.Fatal(wantRows)
	}

	wantRenders := map[string]int64{"cold/retained": 1, "hit/retained": 1, "hit/oversized": 1, "miss/retained": 1}
	for _, p := range got["sampler_provider_render_cache_renders_total"].Data.(metricdata.Sum[int64]).DataPoints {
		labels := stringAttributes(p.Attributes.ToSlice())
		key := labels["reuse"] + "/" + labels["result"]
		if len(labels) != 2 || wantRenders[key] != p.Value {
			t.Fatal(p)
		}
		delete(wantRenders, key)
	}
	if len(wantRenders) != 0 {
		t.Fatal(wantRenders)
	}
}

func TestSendTiming(t *testing.T) {
	reader, _ := testInstruments(t)
	base := time.Now()
	at := func(n time.Duration) time.Time { return base.Add(n * time.Second) }
	timing := SendTiming{Start: base, Begun: at(1), OwnerLocked: at(3), SessionLocked: at(6), Encoded: at(10), Flushed: at(15), Finished: at(21)}
	timing.Record(t.Context(), map[string]any{"type": "operation/request", "request": map[string]any{"method": "session/execute"}})
	got := metrics.Collect(t, reader)["sampler_javascript_send_phase_seconds"].Data.(metricdata.Histogram[float64])
	want := map[string]float64{"begin_and_name": 1, "owner_lock": 2, "session_lock": 3, "encode": 4, "flush": 5, "commit": 6}
	for _, p := range got.DataPoints {
		labels := stringAttributes(p.Attributes.ToSlice())
		phase := labels["phase"]
		if len(labels) != 2 || labels["operation"] != "execute" || p.Count != 1 || want[phase] != p.Sum {
			t.Fatal(p)
		}
		delete(want, phase)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
