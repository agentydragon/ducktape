package transaction

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc/codes"
)

func TestGitHubMetricsUseBoundedLabels(t *testing.T) {
	reader := metrics.Global(t)
	RecordPhase(t.Context(), OperationIngest, PhasePRInvalidation, 2*time.Second)
	RecordMatch(t.Context(), EventFamilyUnknown, 0)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageNew)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageDuplicate)
	RecordReceiptStorage(t.Context(), EventFamilyPullRequest, ReceiptStorageError)
	RecordRPCCode(t.Context(), RPCCodeFromGRPC(codes.Code(200)))
	RecordOldestOverdue(t.Context(), 3*time.Second)

	collected := metrics.Collect(t, reader)
	for _, name := range []string{
		"agentplane_notifications_github_phase_seconds",
		"agentplane_notifications_github_matches_total",
		"agentplane_notifications_github_receipt_storage_total",
		"agentplane_notifications_mailbox_append_rpc_total",
		"agentplane_notifications_github_match_deliveries",
		"agentplane_notifications_worker_oldest_overdue_seconds",
	} {
		item, ok := collected[name]
		if !ok {
			t.Errorf("metric %q was not recorded", name)
			continue
		}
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
