// Package samplermetrics measures the sampler's synchronous processing path.
package samplermetrics

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"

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
	generation, lag, projection, transaction, phase, toCell, toSampling metric.Float64Histogram
	batch                                                               metric.Int64Histogram
	events                                                              metric.Int64Counter
	mu                                                                  sync.Mutex
	pending                                                             map[*Stream]int
}

func newInstruments(m metric.Meter) *instruments {
	seconds := func(name string) metric.Float64Histogram {
		return must(m.Float64Histogram("sampler_"+name+"_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600)))
	}
	i := &instruments{
		generation: seconds("provider_generation"), lag: seconds("provider_completion_lag"),
		projection: seconds("wire_to_projection"), transaction: seconds("evidence_transaction"),
		phase:      seconds("evidence_phase"),
		toCell:     seconds("sampling_result_to_cell_dispatch"),
		toSampling: seconds("cell_result_to_sampling_dispatch"),
		batch:      must(m.Int64Histogram("sampler_evidence_batch_size", metric.WithExplicitBucketBoundaries(1, 2, 4, 8, 16, 32, 64, 128))),
		events:     must(m.Int64Counter("sampler_provider_events_total")),
		pending:    make(map[*Stream]int),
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

// Stream observes complete data-bearing SSE frames before wire persistence.
// The synchronous parser drains every complete frame before reading again, so
// all outstanding frames on a stream share the same final-byte timestamp.
type Stream struct {
	io.Reader
	ctx     context.Context
	metrics *instruments
	at      time.Time
	prefix  [5]byte
	length  int
	data    bool
}

func NewStream(ctx context.Context, r io.Reader) *Stream {
	return &Stream{Reader: r, ctx: ctx, metrics: defaultMetrics()}
}

func (s *Stream) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	at := time.Now()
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
		s.at = at
		i.pending[s] = frames
		i.mu.Unlock()
		i.events.Add(s.ctx, int64(frames), label("stage", "received"))
	}
	return n, err
}

func (s *Stream) Close() {
	s.metrics.mu.Lock()
	delete(s.metrics.pending, s)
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
	if i.pending[s] <= 1 {
		delete(i.pending, s)
	} else {
		i.pending[s]--
	}
	i.mu.Unlock()
	i.events.Add(s.ctx, 1, label("stage", "persisted"))
	if projected {
		i.projection.Record(s.ctx, time.Since(s.at).Seconds())
	}
}

func Phase(ctx context.Context, name string, start time.Time) {
	defaultMetrics().phase.Record(ctx, time.Since(start).Seconds(), label("phase", name))
}

func Transaction(ctx context.Context, start time.Time, err error) {
	i := defaultMetrics()
	outcome := "error"
	if err == nil {
		outcome = "ok"
		// ResponseEvidence.Record commits one provider payload with its observations.
		i.batch.Record(ctx, 1)
	}
	i.transaction.Record(ctx, time.Since(start).Seconds(), label("outcome", outcome))
}

// Track transitions only within one driver turn. Never pair across ownership changes.
type (
	turnKey struct{}
	turn    struct {
		mu       sync.Mutex
		last     time.Time
		sampling bool
	}
)

func WithTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnKey{}, new(turn))
}

type (
	txKey    struct{}
	boundary struct {
		at               time.Time
		sampling, result bool
	}
)

func TrackTransaction(ctx context.Context) (context.Context, func()) {
	t, _ := ctx.Value(turnKey{}).(*turn)
	if t == nil {
		return ctx, func() {}
	}
	var marks []boundary
	return context.WithValue(ctx, txKey{}, &marks), func() {
		if len(marks) == 0 {
			return
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		for _, b := range marks {
			if b.result {
				t.last = b.at
				t.sampling = b.sampling
				continue
			}
			if !t.last.IsZero() && t.sampling != b.sampling && b.at.After(t.last) {
				h := defaultMetrics().toCell
				if b.sampling {
					h = defaultMetrics().toSampling
				}
				h.Record(ctx, b.at.Sub(t.last).Seconds())
			}
			t.last = time.Time{}
		}
	}
}

func Boundary(ctx context.Context, sampling, result bool) {
	if marks, ok := ctx.Value(txKey{}).(*[]boundary); ok {
		*marks = append(*marks, boundary{time.Now(), sampling, result})
	}
}
