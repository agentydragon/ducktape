package state

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestLockWaitRecordsSuccessAndCanceledWaits(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	var err error
	lockWait, err = newLockWaitHistogram(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	lockWaitOnce.Do(func() {})
	recordLockWait(t.Context(), transaction.OperationIngest, 2*time.Second, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	recordLockWait(ctx, transaction.OperationRefreshAcquire, 10*time.Second, context.DeadlineExceeded)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			if item.Name != "agentplane_notifications_github_lock_wait_seconds" {
				continue
			}
			hist, ok := item.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("unexpected metric: %#v", item.Data)
			}
			for _, point := range hist.DataPoints {
				if point.Attributes.Len() != 2 {
					t.Fatalf("unexpected attributes: %v", point.Attributes)
				}
				outcome, ok := point.Attributes.Value(attribute.Key("outcome"))
				operation, operationOK := point.Attributes.Value(attribute.Key("operation"))
				if !ok || !operationOK || point.Count != 1 {
					t.Fatalf("unexpected point: %#v", point)
				}
				got[operation.AsString()+"/"+outcome.AsString()] = point.Sum
			}
		}
	}
	if got["github.ingest/acquired"] != 2 || got["github.refresh_acquire/deadline"] != 10 {
		t.Fatalf("wait outcomes: %v", got)
	}
}
