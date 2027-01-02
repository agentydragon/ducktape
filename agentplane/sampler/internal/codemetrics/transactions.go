// Package codemetrics records observability for the Postgres Code Mode pool.
package codemetrics

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type transactions struct {
	count    metric.Int64Counter
	duration metric.Float64Histogram
}

var transactionMetrics = sync.OnceValue(func() transactions {
	meter := otel.Meter("agentplane/code-mode/transactions")
	count, err := meter.Int64Counter("code_mode_transactions_total", metric.WithDescription("Named Code Mode database transactions by final result."))
	if err != nil {
		panic(err)
	}
	duration, err := meter.Float64Histogram("code_mode_transaction_duration_seconds", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30))
	if err != nil {
		panic(err)
	}
	return transactions{count, duration}
})

// Transaction records the result returned by the enclosing transaction,
// including a commit failure. Unrelated or unrecognized operations are ignored.
func Transaction(ctx context.Context, operation string, started time.Time, err error) {
	if !IsTransaction(operation) {
		return
	}
	m := transactionMetrics()
	labels := metric.WithAttributes(attribute.String("operation", operation), attribute.String("outcome", transactionOutcome(err)))
	m.count.Add(ctx, 1, labels)
	m.duration.Record(ctx, time.Since(started).Seconds(), labels)
}

func IsTransaction(operation string) bool {
	switch operation {
	case "code_mode.claim", "code_mode.store", "code_mode.load", "code_mode.append", "code_mode.finish",
		"code_mode.renew", "code_mode.cancel_requested", "code_mode.read_call_result",
		"sampler.code_mode_answer", "sampler.code_mode_cancel", "sampler.code_mode_cancel_session",
		"sampler.code_mode_cell_exists", "sampler.code_mode_finish_tool_call", "sampler.code_mode_has_work",
		"sampler.code_mode_notify", "sampler.code_mode_observe", "sampler.code_mode_origin_call",
		"sampler.code_mode_pending_calls", "sampler.code_mode_pending_exec", "sampler.code_mode_recover",
		"sampler.code_mode_start", "sampler.code_mode_tool_intent":
		return true
	default:
		return false
	}
}

func transactionOutcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, lease.ErrLost):
		return "lease_lost"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	}
	var state interface{ SQLState() string }
	if !errors.As(err, &state) {
		return "error"
	}
	switch code := state.SQLState(); {
	case code == "40P01" || code == "40001":
		return code
	case strings.HasPrefix(code, "40"):
		return "sql_transaction_rollback"
	default:
		return "sql_other"
	}
}
