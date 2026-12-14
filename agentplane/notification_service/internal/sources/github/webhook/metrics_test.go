package webhook

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/settings"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestFirstAdmissionRefusalHasAnExportedBaseline(t *testing.T) {
	reader := metrics.Global(t)
	s := settings.DefaultSettings()
	s.WebhookConcurrency, s.WebhookQueueSize, s.WebhookQueueWaitMS = 1, 1, 1
	h := New(s, settings.DefaultRetention(), nil)
	check := func(busy, timeout int64) {
		t.Helper()
		const name = "agentplane_notifications_github_webhook_failures_total"
		counter, ok := metrics.Collect(t, reader)[name].Data.(metricdata.Sum[int64])
		if !ok {
			t.Fatal("missing webhook failure counter")
		}
		counts := map[string]int64{}
		for _, point := range counter.DataPoints {
			reason, _ := point.Attributes.Value("reason")
			counts[reason.AsString()] = point.Value
		}
		for reason, want := range map[string]int64{"ingress_busy": busy, "admission_timeout": timeout} {
			if got, ok := counts[reason]; !ok || got != want {
				t.Errorf("want %s=%d, got %v", reason, want, counts)
			}
		}
	}
	refuse := func() {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/webhooks/github", nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d", w.Code)
		}
	}
	check(0, 0)
	h.slots <- struct{}{}
	h.waiting <- struct{}{}
	refuse()
	check(1, 0)
	<-h.waiting
	refuse()
	check(1, 1)
}
