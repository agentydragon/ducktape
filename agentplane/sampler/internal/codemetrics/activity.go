package codemetrics

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type Callback string

const (
	Store    Callback = "store"
	Load     Callback = "load"
	Notify   Callback = "notify"
	ToolCall Callback = "tool_call"
)

type activity struct {
	callbacks, bytes, backpressure, recovery, abandoned, expiredWaits metric.Int64Counter
	latency                                                           metric.Float64Histogram
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

var poolActivity = sync.OnceValue(func() activity {
	m := otel.Meter("agentplane/code-mode/activity")
	return activity{
		callbacks:    must(m.Int64Counter("code_mode_callbacks_total")),
		bytes:        must(m.Int64Counter("code_mode_callback_bytes_total", metric.WithUnit("By"))),
		backpressure: must(m.Int64Counter("code_mode_output_backpressure_total")),
		recovery:     must(m.Int64Counter("code_mode_cells_recovered_total")),
		abandoned:    must(m.Int64Counter("code_mode_calls_abandoned_total")),
		expiredWaits: must(m.Int64Counter("code_mode_expired_waits_total")),
		latency: must(m.Float64Histogram("code_mode_callback_duration_seconds", metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 5, 15, 30, 60, 120))),
	}
})

// ObserveCallback records an attempted callback and the payload bytes only
// when the caller has evidence that they committed or were successfully read.
func ObserveCallback(ctx context.Context, op Callback, outcome string, started time.Time, bytes int) {
	m := poolActivity()
	labels := metric.WithAttributes(attribute.String("operation", string(op)), attribute.String("outcome", outcome))
	m.callbacks.Add(ctx, 1, labels)
	m.latency.Record(ctx, time.Since(started).Seconds(), labels)
	if bytes > 0 {
		m.bytes.Add(ctx, int64(bytes), metric.WithAttributes(attribute.String("operation", string(op))))
	}
}

func Backpressure(ctx context.Context) { poolActivity().backpressure.Add(ctx, 1) }
func ExpiredWait(ctx context.Context)  { poolActivity().expiredWaits.Add(ctx, 1) }

func Recovered(ctx context.Context, cells, calls int) {
	if cells > 0 {
		poolActivity().recovery.Add(ctx, int64(cells))
	}
	if calls > 0 {
		poolActivity().abandoned.Add(ctx, int64(calls))
	}
}
