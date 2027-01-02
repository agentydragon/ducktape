// Package samplermetrics measures the sampler's synchronous processing path.
package samplermetrics

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

var defaultMetrics = sync.OnceValue(func() *instruments {
	return newInstruments(otel.Meter("agentplane/sampler"))
})

type instruments struct {
	generation, lag, projection, transaction, phase, databasePhase, toCell, toSampling metric.Float64Histogram
	handoffPhase, handoffIntervening, toRequest, sharedHandoffPhase                    metric.Float64Histogram
	contextTransactionPhase                                                            metric.Float64Histogram
	batch                                                                              metric.Int64Histogram
	events, pairs                                                                      metric.Int64Counter
	terminalWireReads                                                                  metric.Int64Histogram
	terminalFirstReadToCommit                                                          metric.Float64Histogram
	mu                                                                                 sync.Mutex
	pending                                                                            map[*Stream]int
	sendPhase                                                                          metric.Float64Histogram
	sendJournal                                                                        metric.Float64Histogram
	lookups, providerCacheRows, providerCacheRenders, continuations                    metric.Int64Counter
	steeringCuts                                                                       metric.Int64Counter
}

func newInstruments(m metric.Meter) *instruments {
	seconds := func(name string) metric.Float64Histogram {
		return must(m.Float64Histogram("sampler_"+name+"_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600)))
	}
	i := &instruments{
		sendPhase:   seconds("javascript_send_phase"),
		sendJournal: seconds("javascript_send_journal"),
		generation:  seconds("provider_generation"), lag: seconds("provider_completion_lag"),
		projection: seconds("wire_to_projection"), transaction: seconds("evidence_transaction"),
		phase: seconds("evidence_phase"),
		databasePhase: must(m.Float64Histogram("sampler_database_transaction_phase_seconds",
			metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10))),
		contextTransactionPhase: must(m.Float64Histogram("sampler_context_transaction_phase_seconds",
			metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.0001, .0005, .001, .005, .025, .1, .5, 1, 2.5, 5, 10, 20, 30))),
		toCell:     seconds("sampling_result_to_cell_dispatch"),
		toSampling: seconds("cell_result_to_sampling_dispatch"),
		handoffPhase: must(m.Float64Histogram("sampler_handoff_phase_seconds",
			metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600))),
		handoffIntervening: must(m.Float64Histogram("sampler_handoff_intervening_transaction_seconds",
			metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600))),
		toRequest:          seconds("handoff_to_request"),
		sharedHandoffPhase: seconds("shared_handoff_phase"),
		lookups:            must(m.Int64Counter("sampler_turn_checkpoint_lookups_total")),
		providerCacheRows: must(m.Int64Counter("sampler_provider_render_cache_rows_total",
			metric.WithDescription("Unique verified content rows used by successful cache-eligible provider renders"))),
		providerCacheRenders: must(m.Int64Counter("sampler_provider_render_cache_renders_total",
			metric.WithDescription("Successful cache-eligible provider renders by reuse and retention result"))),
		continuations: must(m.Int64Counter("sampler_provider_continuations_total",
			metric.WithDescription("Sampling requests on routes that continue their previous response, by route and how each was sent"))),
		pairs:        must(m.Int64Counter("sampler_handoff_pairs_total")),
		steeringCuts: must(m.Int64Counter("sampler_provider_steering_cuts_total")),
		batch:        must(m.Int64Histogram("sampler_evidence_batch_size", metric.WithExplicitBucketBoundaries(1, 2, 4, 8, 16, 32, 64, 128))),
		events:       must(m.Int64Counter("sampler_provider_events_total")),
		pending:      make(map[*Stream]int),
		terminalWireReads: must(m.Int64Histogram("sampler_terminal_wire_reads",
			metric.WithExplicitBucketBoundaries(1, 2, 3, 4, 8, 12, 16, 24, 32, 64))),
		terminalFirstReadToCommit: seconds("terminal_first_read_to_commit"),
	}
	count := must(m.Int64ObservableGauge("sampler_pending_provider_events"))
	age := must(m.Float64ObservableGauge("sampler_oldest_unpersisted_event_age_seconds", metric.WithUnit("s")))
	must(m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		i.mu.Lock()
		defer i.mu.Unlock()
		var total int
		var oldest time.Time
		for s, n := range i.pending {
			total += n
			if oldest.IsZero() || s.at.Before(oldest) {
				oldest = s.at
			}
		}
		o.ObserveInt64(count, int64(total))
		var elapsed float64
		if !oldest.IsZero() {
			elapsed = time.Since(oldest).Seconds()
		}
		o.ObserveFloat64(age, elapsed)
		return nil
	}, count, age))
	return i
}

func label(key, value string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String(key, value))
}

// Stream observes complete data-bearing SSE frames before parsing.
// One read may overlap persistence of the previous read. Track both groups
// under metrics.mu so their projection times and oldest pending age stay exact.
// A stream from NewMessages instead observes whole socket messages through Received.
type Stream struct {
	io.Reader
	ctx        context.Context
	metrics    *instruments
	at         time.Time
	nextAt     time.Time
	nextFrames int
	prefix     [5]byte
	length     int
	data       bool

	lastReadAt time.Time
	blockAt    time.Time
	blockReads int64

	// messages marks a socket stream; received holds its pending events' receive times, oldest first.
	messages bool
	received []time.Time
}

func NewStream(ctx context.Context, r io.Reader) *Stream {
	return &Stream{Reader: r, ctx: ctx, metrics: defaultMetrics()}
}

// NewMessages observes a socket's provider events, one whole event per message.
func NewMessages(ctx context.Context) *Stream {
	return &Stream{ctx: ctx, metrics: defaultMetrics(), messages: true}
}

// Received counts one socket message, read from the wire at at. A message is one whole event, so it is
// also the terminal event's one wire read.
func (s *Stream) Received(at time.Time) {
	i := s.metrics
	i.mu.Lock()
	if len(s.received) == 0 {
		s.at = at
	}
	s.received = append(s.received, at)
	i.pending[s]++
	i.mu.Unlock()
	s.blockAt, s.blockReads = at, 1
	i.events.Add(s.ctx, 1, label("stage", "received"))
}

func (s *Stream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	at := time.Now()
	if n > 0 {
		s.lastReadAt = at
		if s.blockReads == 0 {
			s.blockAt = at
		}
		s.blockReads++
	}
	frames := 0
	for _, c := range p[:n] {
		if c == '\n' {
			if s.length == 0 || (s.length == 1 && s.prefix[0] == '\r') {
				if s.data {
					frames++
					s.data = false
				}
			} else if s.length >= 5 && string(s.prefix[:]) == "data:" {
				s.data = true
			}
			s.length = 0
		} else if s.length < len(s.prefix) {
			s.prefix[s.length] = c
			s.length++
		}
	}
	if frames > 0 {
		i := s.metrics
		i.mu.Lock()
		if i.pending[s] == 0 {
			s.at = at
		} else {
			s.nextAt, s.nextFrames = at, frames
		}
		i.pending[s] += frames
		i.mu.Unlock()
		i.events.Add(s.ctx, int64(frames), label("stage", "received"))
	}
	return n, err
}

// BeginBlock runs after each SSE separator. Any bytes already buffered for
// the next block came from the same read as the separator's final newline.
func (s *Stream) BeginBlock(buffered bool) {
	s.blockReads = 0
	if buffered {
		s.blockReads = 1
		s.blockAt = s.lastReadAt
	}
}

// TerminalCommitted measures from the first read of the terminal event through its commit.
func (s *Stream) TerminalCommitted() {
	elapsed := time.Since(s.blockAt)
	s.metrics.terminalWireReads.Record(s.ctx, s.blockReads)
	s.metrics.terminalFirstReadToCommit.Record(s.ctx, elapsed.Seconds())
}

func (s *Stream) Close() {
	s.blockReads = 0
	s.blockAt = time.Time{}
	s.metrics.mu.Lock()
	delete(s.metrics.pending, s)
	s.received = nil
	s.metrics.mu.Unlock()
}

func (s *Stream) Parsed(terminal json.RawMessage) {
	i := s.metrics
	i.events.Add(s.ctx, 1, label("stage", "parsed"))
	if len(terminal) == 0 {
		return
	}
	var t struct {
		Created   float64 `json:"created_at"`
		Completed float64 `json:"completed_at"`
	}
	now := time.Now()
	if json.Unmarshal(terminal, &t) != nil || t.Created <= 0 || t.Completed < t.Created {
		return
	}
	i.generation.Record(s.ctx, t.Completed-t.Created)
	// Provider wall clocks can be ahead of ours.
	if lag := float64(now.UnixMilli())/1000 - t.Completed; lag >= 0 {
		i.lag.Record(s.ctx, lag)
	}
}

func (s *Stream) Persisted(projected bool) {
	i := s.metrics
	i.mu.Lock()
	at := s.at
	if s.messages && len(s.received) > 0 {
		s.received = s.received[1:]
		if len(s.received) > 0 {
			s.at = s.received[0]
		}
	}
	if i.pending[s] <= 1 {
		delete(i.pending, s)
	} else {
		i.pending[s]--
		if !s.messages && i.pending[s] == s.nextFrames {
			s.at, s.nextFrames = s.nextAt, 0
		}
	}
	i.mu.Unlock()
	i.events.Add(s.ctx, 1, label("stage", "persisted"))
	if projected {
		i.projection.Record(s.ctx, time.Since(at).Seconds())
	}
}

// JavaScriptSendJournal covers the store transaction through commit, excluding
// the initial frame conversion, host write and remote execution.
func JavaScriptSendJournal(ctx context.Context, frame map[string]any, elapsed time.Duration, err error) {
	operation := sendOperation(frame)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	defaultMetrics().sendJournal.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String("operation", operation), attribute.String("outcome", outcome)))
}

func Phase(ctx context.Context, name string, start time.Time) {
	defaultMetrics().phase.Record(ctx, time.Since(start).Seconds(), label("phase", name))
}

// DatabaseTransactionPhase records a fixed database transaction phase. Callers
// use only the bounded phase names "begin" and "name".
func DatabaseTransactionPhase(ctx context.Context, phase string, elapsed time.Duration) {
	defaultMetrics().recordDatabaseTransactionPhase(ctx, phase, elapsed)
}

func (i *instruments) recordDatabaseTransactionPhase(ctx context.Context, phase string, elapsed time.Duration) {
	i.databasePhase.Record(ctx, elapsed.Seconds(), label("phase", phase))
}

// ContextTransactionPhase records one cumulative phase after its transaction ends.
// Callers supply a fixed phase name. The outcome describes the whole transaction.
func ContextTransactionPhase(ctx context.Context, operation, phase string, elapsed time.Duration, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	defaultMetrics().contextTransactionPhase.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String("operation_group", operationGroup(operation)),
		attribute.String("phase", phase),
		attribute.String("outcome", outcome),
	))
}

func Transaction(ctx context.Context, start time.Time, size int, err error) {
	i := defaultMetrics()
	outcome := "error"
	if err == nil {
		outcome = "ok"
		i.batch.Record(ctx, int64(size))
	}
	i.transaction.Record(ctx, time.Since(start).Seconds(), label("outcome", outcome))
}

// Track transitions only within one driver turn. Never pair across ownership changes.
type (
	turnKey struct{}
	turn    struct {
		mu       sync.Mutex
		active   int
		handoff  *pendingHandoff
		received receivedResult
		request  *requestPair
	}
)

func WithTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnKey{}, new(turn))
}

type (
	txKey              struct{}
	trackedTransaction struct {
		started   time.Time
		operation string
		marks     []boundary
	}
	boundary struct {
		intent           string
		at               time.Time
		sampling, result bool
	}
	pendingHandoff struct {
		sampling     bool
		receivedAt   time.Time
		resultAt     time.Time
		resultEnd    time.Time
		source       *trackedTransaction
		attributable bool
		groups       map[string]time.Duration
	}
)

func TrackTransaction(ctx context.Context, operation string) (context.Context, func(bool)) {
	t, _ := ctx.Value(turnKey{}).(*turn)
	if t == nil {
		return ctx, func(bool) {}
	}
	tx := &trackedTransaction{started: time.Now(), operation: operation}
	t.mu.Lock()
	if t.handoff != nil && t.active > 0 {
		t.handoff.attributable = false
	}
	t.active++
	t.mu.Unlock()
	return context.WithValue(ctx, txKey{}, tx), func(committed bool) {
		finished := time.Now()
		t.mu.Lock()
		defer t.mu.Unlock()
		t.finishTransaction(ctx, tx, finished, committed)
		t.active--
	}
}

func Boundary(ctx context.Context, intent string, sampling, result bool) {
	if tx, ok := ctx.Value(txKey{}).(*trackedTransaction); ok {
		tx.marks = append(tx.marks, boundary{intent, time.Now(), sampling, result})
	}
}

func (t *turn) finishTransaction(ctx context.Context, tx *trackedTransaction, finished time.Time, committed bool) {
	var metrics *instruments
	marks := tx.marks
	if !committed {
		marks = nil
	}

	// Transactions without a handoff boundary contribute to the middle phase.
	if pending := t.handoff; pending != nil && pending.source != tx && len(marks) == 0 {
		if t.active > 1 {
			pending.attributable = false
		}
		if pending.attributable {
			group := operationGroup(tx.operation)
			pending.groups[group] += finished.Sub(tx.started)
		}
	}

	for _, b := range marks {
		if b.result {
			t.closePair(ctx, "missing_send")
			var receivedAt time.Time
			if t.received.intent == b.intent {
				receivedAt = t.received.at
			}
			t.received = receivedResult{}
			t.handoff = &pendingHandoff{
				receivedAt: receivedAt, sampling: b.sampling, resultAt: b.at, source: tx,
				attributable: true, groups: make(map[string]time.Duration),
			}
			continue
		}

		pending := t.handoff
		t.closePair(ctx, "superseded")
		if pending != nil && pending.sampling != b.sampling {
			t.expectRequest(pending, tx, b, finished)
		}
		if pending != nil && pending.sampling != b.sampling && b.at.After(pending.resultAt) {
			if metrics == nil {
				metrics = defaultMetrics()
			}
			total := metrics.toSampling
			if pending.sampling {
				total = metrics.toCell
			}
			total.Record(ctx, b.at.Sub(pending.resultAt).Seconds())
			if pending.source != tx && !pending.resultEnd.IsZero() && pending.attributable && t.active == 1 {
				t.recordHandoffPhases(ctx, metrics, pending, tx, b)
			}
		}
		t.handoff = nil
	}

	if pending := t.handoff; pending != nil && pending.source == tx {
		pending.resultEnd = finished
		pending.attributable = pending.attributable && t.active == 1
	}
}

func (t *turn) recordHandoffPhases(ctx context.Context, metrics *instruments, pending *pendingHandoff, tx *trackedTransaction, dispatch boundary) {
	gap := dispatch.at.Sub(pending.resultAt)
	tail := pending.resultEnd.Sub(pending.resultAt)
	head := dispatch.at.Sub(tx.started)
	var intervening time.Duration
	for _, duration := range pending.groups {
		intervening += duration
	}
	outside := gap - tail - intervening - head
	if gap < 0 || tail < 0 || head < 0 || intervening < 0 || outside < 0 {
		return
	}
	direction := "cell_to_model"
	if pending.sampling {
		direction = "model_to_cell"
	}
	metrics.handoffPhase.Record(ctx, tail.Seconds(), handoffPhaseLabels(direction, "result_transaction_finish"))
	metrics.handoffPhase.Record(ctx, intervening.Seconds(), handoffPhaseLabels(direction, "intervening_transactions"))
	metrics.handoffPhase.Record(ctx, head.Seconds(), handoffPhaseLabels(direction, "dispatch_transaction_begin"))
	metrics.handoffPhase.Record(ctx, outside.Seconds(), handoffPhaseLabels(direction, "outside_transactions"))
	for group, duration := range pending.groups {
		metrics.handoffIntervening.Record(ctx, duration.Seconds(), handoffGroupLabels(direction, group))
	}
}

// WithoutTurn removes the handoff tracker from observers that can run concurrently with
// the turn's advance goroutine. Their queries remain ordinary sampler transactions.
func WithoutTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnKey{}, (*turn)(nil))
}

func handoffPhaseLabels(direction, phase string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("direction", direction), attribute.String("phase", phase))
}

func handoffGroupLabels(direction, group string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("direction", direction), attribute.String("operation_group", group))
}

// TurnCheckpointLookup counts decisions, including reloads that later fail.
// Each lookup uses the last committed publisher, or "empty" before publication.
func TurnCheckpointLookup(ctx context.Context, source string, reused bool) {
	outcome := "reload"
	if reused {
		outcome = "reuse"
	}
	defaultMetrics().lookups.Add(ctx, 1, metric.WithAttributes(
		attribute.String("source", source), attribute.String("outcome", outcome)))
}

// ProviderRenderCache records one successful render once its cache update is published.
func ProviderRenderCache(ctx context.Context, reused, fetched int, hadPrevious, oversized bool) {
	i := defaultMetrics()
	reuse := "cold"
	if reused > 0 {
		i.providerCacheRows.Add(ctx, int64(reused), label("source", "working_set"))
		reuse = "hit"
	} else if hadPrevious {
		reuse = "miss"
	}
	if fetched > 0 {
		i.providerCacheRows.Add(ctx, int64(fetched), label("source", "database"))
	}
	result := "retained"
	if oversized {
		result = "oversized"
	}
	i.providerCacheRenders.Add(ctx, 1, metric.WithAttributes(
		attribute.String("reuse", reuse), attribute.String("result", result),
	))
}

// ContinuationOutcome is how a sampling request on a continuing route was sent.
type ContinuationOutcome string

const (
	// ContinuationUnstored: the provider won't keep this request's response, so it was sent in full.
	ContinuationUnstored ContinuationOutcome = "unstored"
	// ContinuationFull: no earlier response to continue, so it was sent in full.
	ContinuationFull ContinuationOutcome = "full"
	// ContinuationSent: it carried only what was added since the previous response.
	ContinuationSent ContinuationOutcome = "continued"
	// ContinuationRefused: the provider refused the continued request before streaming; it was resent in full.
	ContinuationRefused ContinuationOutcome = "refused"
	// ContinuationLost: the Session's WebSocket failed before the response started, as when the provider closed it
	// while idle; the request was resent in full on a new socket.
	ContinuationLost ContinuationOutcome = "lost"
	// ContinuationNoSocket: the WebSocket handshake failed, so the request went over HTTP in full.
	ContinuationNoSocket ContinuationOutcome = "no_socket"
)

func ProviderContinuation(ctx context.Context, route string, outcome ContinuationOutcome) {
	defaultMetrics().continuations.Add(ctx, 1, metric.WithAttributes(
		attribute.String("route", route), attribute.String("outcome", string(outcome))))
}

func ProviderSteeringCut(ctx context.Context, api string) {
	defaultMetrics().steeringCuts.Add(ctx, 1, metric.WithAttributes(attribute.String("api", api)))
}

func operationGroup(operation string) string {
	switch {
	case codemetrics.IsTransaction(operation):
		return "code_mode"
	case strings.Contains(operation, "notification"):
		return "notification"
	case strings.Contains(operation, "lease"):
		return "lease"
	case strings.Contains(operation, "provider"):
		return "provider"
	case operation == "sampler.begin" || operation == "sampler.finish" || operation == "sampler.reject" ||
		strings.HasPrefix(operation, "sampler.begin_compaction") || strings.HasPrefix(operation, "sampler.finish_compaction") ||
		strings.HasPrefix(operation, "sampler.begin_prepared_sampling") || strings.HasPrefix(operation, "sampler.record_nested") ||
		strings.HasPrefix(operation, "sampler.finish_nested"):
		return "intent"
	case strings.Contains(operation, "process"):
		return "process"
	case strings.Contains(operation, "cell") || strings.Contains(operation, "command") ||
		strings.Contains(operation, "execution") || strings.Contains(operation, "setup") || strings.Contains(operation, "workspace"):
		return "execution"
	case strings.Contains(operation, "recover") || strings.Contains(operation, "reconcile"):
		return "recovery"
	case strings.HasPrefix(operation, "sampler.read") || strings.Contains(operation, "get_session") ||
		strings.Contains(operation, "current_") || strings.Contains(operation, "pending_") || strings.Contains(operation, "live_work"):
		return "read"
	default:
		return "other"
	}
}

func sendOperation(frame map[string]any) string {
	operation := "other"
	if frame["type"] == "operation/request" {
		request, _ := frame["request"].(map[string]any)
		switch request["method"] {
		case "session/execute":
			operation = "execute"
		case "session/wait":
			operation = "wait"
		}
	}
	return operation
}

// SendTiming partitions successful JavaScript SEND transactions. The lock
// queries include reads and scans. Commit includes transaction teardown.
type SendTiming struct {
	Start, Begun, OwnerLocked, SessionLocked, Encoded, Flushed, Finished time.Time
}

func (t SendTiming) Record(ctx context.Context, frame map[string]any) {
	operation := attribute.String("operation", sendOperation(frame))
	h := defaultMetrics().sendPhase
	previous := t.Start
	record := func(phase string, end time.Time) {
		h.Record(ctx, end.Sub(previous).Seconds(), metric.WithAttributes(operation, attribute.String("phase", phase)))
		previous = end
	}
	record("begin_and_name", t.Begun)
	record("owner_lock", t.OwnerLocked)
	record("session_lock", t.SessionLocked)
	record("encode", t.Encoded)
	record("flush", t.Flushed)
	record("commit", t.Finished)
}
