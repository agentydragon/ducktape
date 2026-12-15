package state

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestLockWaitRecordsSuccessAndCanceledWaits(t *testing.T) {
	reader := metrics.Global(t)
	recordLockWait(t.Context(), transaction.OperationIngest, 2*time.Second, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	recordLockWait(ctx, transaction.OperationRefreshAcquire, 10*time.Second, context.DeadlineExceeded)
	got := map[string]float64{}
	item := metrics.Collect(t, reader)["agentplane_notifications_github_lock_wait_seconds"]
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
	if got["github.ingest/acquired"] != 2 || got["github.refresh_acquire/deadline"] != 10 {
		t.Fatalf("wait outcomes: %v", got)
	}
}
