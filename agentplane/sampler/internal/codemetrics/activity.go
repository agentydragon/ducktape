package codemetrics

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type Callback string

const (
	Store          Callback = "store"
	Load           Callback = "load"
	Notify         Callback = "notify"
	ToolCall       Callback = "tool_call"
	WaitCallResult Callback = "wait_call_result"
)

type CallbackOutcome uint8

const (
	CallbackFailed CallbackOutcome = iota
	CallbackOK
	CallbackMissing
	CallbackNoSavedValue
	CallbackLeaseLost
	CallbackDeadline
	CallbackCancelled
	CallbackDatabase
	CallbackToolError
	CallbackOutcomeUnknown
	CallbackNotLive
	CallbackNoTurn
	CallbackRetryDeadline
)

func (o CallbackOutcome) label() string {
	names := [...]string{
		"failed", "ok", "missing", "no_saved_value", "lease_lost", "deadline", "cancelled", "database",
		"tool_error", "outcome_unknown", "not_live", "no_turn", "retry_deadline",
	}
	if int(o) >= len(names) {
		return "failed"
	}
	return names[o]
}

// LimitLabel maps the closed wire enum to a fixed metric label. Unknown
// values never become new series.
func LimitLabel(reason codemodepb.LimitReason) (string, bool) {
	switch reason {
	case codemodepb.LimitReason_LIMIT_REASON_MEMORY:
		return "memory", true
	case codemodepb.LimitReason_LIMIT_REASON_RUNTIME:
		return "runtime", true
	case codemodepb.LimitReason_LIMIT_REASON_SAVED_VALUE:
		return "saved_value", true
	case codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES:
		return "call_result_bytes", true
	default:
		return "", false
	}
}

type activity struct {
	callbacks, bytes, backpressure, recovery, abandoned, expiredWaits metric.Int64Counter
	evictions, evictionBytes                                          metric.Int64Counter
	callDiscoveries                                                   metric.Int64Counter
	latency                                                           metric.Float64Histogram
	claimWait, budgetUsage                                            metric.Float64Histogram
	unreadAtRefusal                                                   metric.Int64Histogram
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
		claimWait: must(m.Float64Histogram("code_mode_queue_wait_seconds", metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.01, .05, .1, .5, 1, 2, 5, 15, 30, 60, 120, 300))),
		budgetUsage: must(m.Float64Histogram("code_mode_saved_value_budget_fraction",
			metric.WithExplicitBucketBoundaries(.01, .05, .1, .2, .4, .6, .8, .9, .95, 1))),
		unreadAtRefusal: must(m.Int64Histogram("code_mode_unread_bytes_at_refusal", metric.WithUnit("By"),
			metric.WithExplicitBucketBoundaries(1024, 4096, 16384, 65536, 262144, 1048576, 4194304))),
		evictions:     must(m.Int64Counter("code_mode_evicted_results_total")),
		evictionBytes: must(m.Int64Counter("code_mode_evicted_payload_bytes_total", metric.WithUnit("By"))),
		callbacks:     must(m.Int64Counter("code_mode_callbacks_total")),
		bytes:         must(m.Int64Counter("code_mode_callback_bytes_total", metric.WithUnit("By"))),
		backpressure:  must(m.Int64Counter("code_mode_output_backpressure_total")),
		recovery:      must(m.Int64Counter("code_mode_cells_recovered_total")),
		abandoned:     must(m.Int64Counter("code_mode_calls_abandoned_total")),
		expiredWaits:  must(m.Int64Counter("code_mode_expired_waits_total")),
		callDiscoveries: must(m.Int64Counter("code_mode_call_discoveries_total",
			metric.WithDescription("Tool calls dispatched or results found by a notification or rescan."))),
		latency: must(m.Float64Histogram("code_mode_callback_duration_seconds", metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 5, 15, 30, 60, 120))),
	}
})

// ObserveCallback records an attempted callback and the payload bytes only
// when the caller has evidence that they committed or were successfully read.
func ObserveCallback(ctx context.Context, op Callback, outcome CallbackOutcome, started time.Time, bytes int) {
	observeCallback(ctx, op, outcome.label(), "", started, bytes)
}

func ObserveCallbackLimit(ctx context.Context, op Callback, reason codemodepb.LimitReason, started time.Time) {
	if label, ok := LimitLabel(reason); ok {
		observeCallback(ctx, op, "limit", label, started, 0)
		return
	}
	ObserveCallback(ctx, op, CallbackFailed, started, 0)
}

func observeCallback(ctx context.Context, op Callback, outcome, limit string, started time.Time, bytes int) {
	m := poolActivity()
	attrs := []attribute.KeyValue{attribute.String("operation", string(op)), attribute.String("outcome", outcome)}
	if limit != "" {
		attrs = append(attrs, attribute.String("limit_reason", limit))
	}
	labels := metric.WithAttributes(attrs...)
	m.callbacks.Add(ctx, 1, labels)
	m.latency.Record(ctx, time.Since(started).Seconds(), labels)
	if bytes > 0 {
		m.bytes.Add(ctx, int64(bytes), metric.WithAttributes(attribute.String("operation", string(op))))
	}
}

func Backpressure(ctx context.Context) { poolActivity().backpressure.Add(ctx, 1) }
func ExpiredWait(ctx context.Context)  { poolActivity().expiredWaits.Add(ctx, 1) }

type CallTrigger string

const (
	CallNotify CallTrigger = "notify"
	CallRescan CallTrigger = "rescan"
)

func CallDispatched(ctx context.Context, trigger CallTrigger) {
	callDiscovery(ctx, "dispatch", trigger)
}

func CallResultFound(ctx context.Context, trigger CallTrigger) { callDiscovery(ctx, "result", trigger) }

func callDiscovery(ctx context.Context, stage string, trigger CallTrigger) {
	if trigger == CallNotify || trigger == CallRescan {
		poolActivity().callDiscoveries.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", stage), attribute.String("trigger", string(trigger))))
	}
}

func Recovered(ctx context.Context, cells, calls int) {
	if cells > 0 {
		poolActivity().recovery.Add(ctx, int64(cells))
	}
	if calls > 0 {
		poolActivity().abandoned.Add(ctx, int64(calls))
	}
}

type EvictionReason string

const (
	EvictedByAge   EvictionReason = "age"
	EvictedByBytes EvictionReason = "byte_cap"
)

func ObserveEvictions(ctx context.Context, reason EvictionReason, count int, bytes int64) {
	if count == 0 {
		return
	}
	m := poolActivity()
	labels := metric.WithAttributes(attribute.String("reason", string(reason)))
	m.evictions.Add(ctx, int64(count), labels)
	m.evictionBytes.Add(ctx, bytes, labels)
}

func ObserveClaimWait(ctx context.Context, seconds float64) {
	poolActivity().claimWait.Record(ctx, max(0, seconds))
}

func ObserveSavedValueBudgets(ctx context.Context, keys, keyLimit, bytes, byteLimit uint64) {
	m := poolActivity().budgetUsage
	m.Record(ctx, float64(keys)/float64(keyLimit), metric.WithAttributes(attribute.String("budget", "keys")))
	m.Record(ctx, float64(bytes)/float64(byteLimit), metric.WithAttributes(attribute.String("budget", "bytes")))
}

func ObserveUnreadAtRefusal(ctx context.Context, bytes int64) {
	poolActivity().unreadAtRefusal.Record(ctx, bytes)
}
