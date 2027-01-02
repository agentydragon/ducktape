package codesupervisor

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type instruments struct {
	claims, finished, workerExits metric.Int64Counter
	duration, launch, drain       metric.Float64Histogram
	workerPSS                     metric.Int64Histogram
	active, capacity, draining    metric.Int64Gauge
}

func newInstruments(m metric.Meter) (*instruments, error) {
	var i instruments
	var errs []error
	i.claims = addInstrument(&errs, result(m.Int64Counter("code_mode_cells_claimed_total", metric.WithDescription("Committed claims, by what woke the supervisor's scan."))))
	i.finished = addInstrument(&errs, result(m.Int64Counter("code_mode_cells_finished_total", metric.WithDescription("Local claim outcomes; lease loss and failed commits are not durable terminal events."))))
	i.workerExits = addInstrument(&errs, result(m.Int64Counter("code_mode_worker_exits_total", metric.WithDescription("Reaped workers by process exit reason."))))
	i.workerPSS = addInstrument(&errs, result(m.Int64Histogram("code_mode_worker_sampled_peak_pss_bytes", metric.WithUnit("By"),
		metric.WithDescription("Maximum observed proportional set size per worker; no point without a usable sample."),
		metric.WithExplicitBucketBoundaries(8<<20, 16<<20, 24<<20, 32<<20, 48<<20, 64<<20, 96<<20, 128<<20, 256<<20))))
	i.duration = addInstrument(&errs, result(m.Float64Histogram("code_mode_cell_claim_duration_seconds", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.01, .05, .1, .5, 1, 5, 15, 30, 60, 120, 300, 600))))
	i.launch = addInstrument(&errs, result(m.Float64Histogram("code_mode_worker_launch_duration_seconds", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30))))
	i.drain = addInstrument(&errs, result(m.Float64Histogram("code_mode_supervisor_drain_duration_seconds", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.01, .1, .5, 1, 5, 10, 20, 30, 60, 120))))
	i.active = addInstrument(&errs, result(m.Int64Gauge("code_mode_supervisor_active_cells")))
	i.capacity = addInstrument(&errs, result(m.Int64Gauge("code_mode_supervisor_cell_limit")))
	i.draining = addInstrument(&errs, result(m.Int64Gauge("code_mode_supervisor_draining")))
	return &i, errors.Join(errs...)
}

type instrumentResult[T any] struct {
	value T
	err   error
}

func result[T any](value T, err error) instrumentResult[T] { return instrumentResult[T]{value, err} }

func addInstrument[T any](errs *[]error, instrument instrumentResult[T]) T {
	if instrument.err != nil {
		*errs = append(*errs, instrument.err)
	}
	return instrument.value
}

func outcomeLabels(outcome string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("outcome", outcome))
}

type cellOutcome struct {
	name  string
	limit codemodepb.LimitReason
}

func (o cellOutcome) labels() metric.MeasurementOption {
	if limit, ok := codemetrics.LimitLabel(o.limit); ok {
		return metric.WithAttributes(attribute.String("outcome", "limit"), attribute.String("limit_reason", limit))
	}
	return outcomeLabels(o.name)
}

func outcomeOf(result *codemodepb.Finished) string {
	switch result.GetStatus() {
	case codemodepb.Finished_STATUS_SUCCEEDED:
		return "succeeded"
	case codemodepb.Finished_STATUS_FAILED:
		return "failed"
	case codemodepb.Finished_STATUS_CANCELLED:
		return "cancelled"
	case codemodepb.Finished_STATUS_INTERRUPTED:
		switch result.GetInterruptionReason() {
		case codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE:
			return "drain_deadline"
		case codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST:
			return "worker_lost"
		}
		return "interrupted"
	default:
		return "unknown"
	}
}

func failureKind(err error) string {
	switch {
	case errors.Is(err, lease.ErrLost):
		return "lease_lost"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "error"
	}
}

func elapsedSince(start time.Time) float64 { return time.Since(start).Seconds() }

type launchFailure struct {
	kind string
	err  error
}

func (err *launchFailure) Error() string { return err.err.Error() }
func (err *launchFailure) Unwrap() error { return err.err }

func launchOutcome(err error) string {
	var failure *launchFailure
	if errors.As(err, &failure) {
		return failure.kind
	}
	return failureKind(err)
}

// ObserveQueue samples the database-wide queue with one bounded query per OTLP
// collection. Every supervisor sees the same queue; readers must not sum it.
func (s *Supervisor) ObserveQueue(m metric.Meter, snapshot func(context.Context) (int64, float64, error)) (metric.Registration, error) {
	pending, err := m.Int64ObservableGauge("code_mode_pending_cells")
	if err != nil {
		return nil, err
	}
	oldest, err := m.Float64ObservableGauge("code_mode_oldest_pending_cell_seconds", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	up, err := m.Int64ObservableGauge("code_mode_queue_snapshot_up")
	if err != nil {
		return nil, err
	}
	return m.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		ctx, cancel := s.dbContext(ctx)
		defer cancel()
		count, age, err := snapshot(ctx)
		if err != nil {
			o.ObserveInt64(up, 0)
			return nil
		}
		o.ObserveInt64(up, 1)
		o.ObserveInt64(pending, count)
		o.ObserveFloat64(oldest, age)
		return nil
	}, pending, oldest, up)
}
