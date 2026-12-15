package samplermetrics

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Only the actual host operation or provider request carries this key. Never
// export intent IDs as labels or let unrelated operations consume the timer.
type requestKey struct{}

func WithRequest(ctx context.Context, intentID string) context.Context {
	return context.WithValue(ctx, requestKey{}, intentID)
}

type receivedResult struct {
	intent string
	at     time.Time
}

type requestPair struct {
	intent, direction, path     string
	start                       time.Time
	result, dispatch, committed time.Time
}

// ResultReady precedes persistence. A retry of the result transaction retains
// this timestamp. A rollback cannot create a request pair.
func ResultReady(ctx context.Context) {
	resultReady(ctx, time.Now())
}

func resultReady(ctx context.Context, now time.Time) {
	t, _ := ctx.Value(turnKey{}).(*turn)
	id, _ := ctx.Value(requestKey{}).(string)
	if t == nil || id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.received = receivedResult{id, now}
}

// Called with the turn locked, after both evidence boundaries have committed.
// Same-direction continuations and terminal responses do not expect a send.
func (t *turn) expectRequest(pending *pendingHandoff, tx *trackedTransaction, b boundary, finished time.Time) {
	p := &requestPair{intent: b.intent, direction: "cell_to_model", path: "separate", start: pending.receivedAt}
	if pending.source == tx {
		p.path = "shared"
		p.result, p.dispatch, p.committed = pending.resultAt, b.at, finished
	}
	if pending.sampling {
		p.direction = "model_to_cell"
	}
	t.request = p
}

// RequestStart runs immediately before client.Do or the host frame write.
// A redirect or repeated callback cannot count the same request twice.
func RequestStart(ctx context.Context) {
	requestStart(ctx, time.Now())
}

func requestStart(ctx context.Context, now time.Time) {
	t, _ := ctx.Value(turnKey{}).(*turn)
	id, _ := ctx.Value(requestKey{}).(string)
	if t == nil || id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.request
	if p == nil || p.intent != id {
		return
	}
	if p.start.IsZero() || now.Before(p.start) {
		t.closePair(ctx, "missing_start")
		return
	}
	metrics := defaultMetrics()
	metrics.toRequest.Record(ctx, now.Sub(p.start).Seconds(), metric.WithAttributes(
		attribute.String("direction", p.direction), attribute.String("commit_path", p.path)))
	// Publish the breakdown with the matching send. A committed dispatch can
	// still be superseded or interrupted before the transport starts.
	if p.path == "shared" && !p.result.Before(p.start) && !p.dispatch.Before(p.result) &&
		!p.committed.Before(p.dispatch) && !now.Before(p.committed) {
		record := func(phase string, elapsed time.Duration) {
			metrics.sharedHandoffPhase.Record(ctx, elapsed.Seconds(), handoffPhaseLabels(p.direction, phase))
		}
		record("ready_to_result", p.result.Sub(p.start))
		record("result_to_dispatch", p.dispatch.Sub(p.result))
		record("dispatch_to_commit", p.committed.Sub(p.dispatch))
		record("commit_to_request", now.Sub(p.committed))
	}
	t.closePair(ctx, "paired_"+p.path)
}

func (t *turn) closePair(ctx context.Context, outcome string) {
	if t.request == nil {
		return
	}
	defaultMetrics().pairs.Add(ctx, 1, metric.WithAttributes(attribute.String("direction", t.request.direction), attribute.String("outcome", outcome)))
	t.request = nil
}

// EndTurn accounts for a committed dispatch that never reached the transport.
func EndTurn(ctx context.Context, interrupted bool) {
	t, _ := ctx.Value(turnKey{}).(*turn)
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if interrupted || ctx.Err() != nil {
		t.closePair(ctx, "interrupted")
	} else {
		t.closePair(ctx, "missing_send")
	}
}
