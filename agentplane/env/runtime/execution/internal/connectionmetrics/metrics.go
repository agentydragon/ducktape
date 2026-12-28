// Package connectionmetrics reports Runtime OpenSession admission for both executor implementations.
package connectionmetrics

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const prefix = "agentplane_executor_connections_"

type Metrics struct {
	implementation attribute.KeyValue
	rejections     metric.Int64Counter
	unregister     func() error
}

// Register binds gauges to the live adapter. The counter belongs to the process,
// so rejections survive replacement of an adapter between exports.
func Register(implementation string, limit int, active func() int) (*Metrics, error) {
	meter := otel.Meter("agentplane/env/runtime/execution")
	slots, err := meter.Int64ObservableGauge(prefix+"active", metric.WithDescription("Executor connection slots in use, including opens in progress."))
	if err != nil {
		return nil, err
	}
	capacity, err := meter.Int64ObservableGauge(prefix+"limit", metric.WithDescription("Maximum open or opening executor connections."))
	if err != nil {
		return nil, err
	}
	rejected, err := meter.Int64Counter(prefix+"rejections_total", metric.WithDescription("Executor OpenSession requests rejected before acquiring a connection slot."))
	if err != nil {
		return nil, err
	}
	impl := attribute.String("implementation", implementation)
	labels := metric.WithAttributes(impl)
	registration, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		observer.ObserveInt64(slots, int64(active()), labels)
		observer.ObserveInt64(capacity, int64(limit), labels)
		return nil
	}, slots, capacity)
	if err != nil {
		return nil, err
	}
	// Export a zero baseline so the first rejection can appear in rate queries.
	for _, reason := range []string{"capacity", "admission"} {
		rejected.Add(context.Background(), 0, metric.WithAttributes(impl, attribute.String("reason", reason)))
	}
	return &Metrics{implementation: impl, rejections: rejected, unregister: sync.OnceValue(registration.Unregister)}, nil
}

func (m *Metrics) Close() error { return m.unregister() }

// Reject distinguishes the local reservation check from upstream admission errors,
// which can themselves have ResourceExhausted status.
func (m *Metrics) Reject(ctx context.Context, err error, reservation bool) error {
	reason := "admission"
	if reservation && status.Code(err) == codes.ResourceExhausted {
		reason = "capacity"
	}
	m.rejections.Add(ctx, 1, metric.WithAttributes(m.implementation, attribute.String("reason", reason)))
	return err
}
