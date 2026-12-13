package transaction

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc/codes"
)

func TestGitHubMetricsUseBoundedLabels(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() {
		otel.SetMeterProvider(previous)
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})

	RecordPhase(t.Context(), OperationIngest, PhasePRInvalidation, 2*time.Second)
	RecordMatch(t.Context(), EventFamilyUnknown, 0)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageNew)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageDuplicate)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageError)
	RecordRPCCode(t.Context(), RPCCodeFromGRPC(codes.Code(200)))
	RecordOldestOverdue(t.Context(), 3*time.Second)

	var got metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"agentplane_notifications_github_phase_seconds":          false,
		"agentplane_notifications_github_matches_total":          false,
		"agentplane_notifications_github_receipt_storage_total":  false,
		"agentplane_notifications_mailbox_append_rpc_total":      false,
		"agentplane_notifications_github_match_deliveries":       false,
		"agentplane_notifications_worker_oldest_overdue_seconds": false,
	}
	for _, scope := range got.ScopeMetrics {
		for _, item := range scope.Metrics {
			if _, ok := want[item.Name]; !ok {
				continue
			}
			want[item.Name] = true
			switch data := item.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, point := range data.DataPoints {
					if point.Attributes.Len() > 2 {
						t.Errorf("%s has too many attributes: %v", item.Name, point.Attributes)
					}
				}
			case metricdata.Sum[int64]:
				if item.Name == "agentplane_notifications_github_receipt_storage_total" {
					seen := make(map[string]bool)
					for _, point := range data.DataPoints {
						for _, attribute := range point.Attributes.ToSlice() {
							if attribute.Key == "outcome" {
								seen[attribute.Value.AsString()] = true
							}
						}
					}
					for _, outcome := range []string{"new", "duplicate", "storage_error"} {
						if !seen[outcome] {
							t.Errorf("receipt storage metric is missing outcome %q", outcome)
						}
					}
				}
				for _, point := range data.DataPoints {
					if point.Attributes.Len() > 2 {
						t.Errorf("%s has too many attributes: %v", item.Name, point.Attributes)
					}
				}
			default:
				t.Errorf("unexpected metric type for %s: %T", item.Name, item.Data)
			}
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("metric %s was not recorded", name)
		}
	}
}
