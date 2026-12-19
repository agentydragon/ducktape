package responses

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSocketFeedsProviderEventMetrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept WebSocket: %v", err)
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(t.Context()); err != nil {
			t.Errorf("read frame: %v", err)
			return
		}
		for _, event := range []string{
			`{"type":"response.created"}`,
			`{"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[]}}`,
		} {
			if err := conn.Write(t.Context(), websocket.MessageText, []byte(event)); err != nil {
				t.Errorf("write event: %v", err)
				return
			}
		}
		_, _, _ = conn.Read(t.Context())
	}))
	defer server.Close()
	socket, err := DialSocket(t.Context(), server.Client(), server.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	before, eventsBefore := terminalMetrics(t), providerEvents(t)
	if _, err := socket.Sample(t.Context(), []byte("{}"), DialectStandard, &providertest.EvidenceRecorder{}, protocol.ProviderHooks{}); err != nil {
		t.Fatal(err)
	}
	after, eventsAfter := terminalMetrics(t), providerEvents(t)
	// The terminal event is one socket message: one wire read.
	if after.readCount-before.readCount != 1 || after.readSum-before.readSum != 1 || after.timeCount-before.timeCount != 1 {
		t.Fatalf("terminal metrics before %+v, after %+v", before, after)
	}
	for _, stage := range []string{"received", "parsed", "persisted"} {
		if got := eventsAfter[stage] - eventsBefore[stage]; got != 2 {
			t.Errorf("%s events = %d, want 2", stage, got)
		}
	}
	pending := metrics.Collect(t, terminalMetricsReader)["sampler_pending_provider_events"].Data.(metricdata.Gauge[int64])
	if n := pending.DataPoints[0].Value; n != 0 {
		t.Fatalf("pending events after the call = %d", n)
	}
}

// providerEvents is sampler_provider_events_total by stage.
func providerEvents(t *testing.T) map[string]int64 {
	t.Helper()
	totals := map[string]int64{}
	sum, ok := metrics.Collect(t, terminalMetricsReader)["sampler_provider_events_total"]
	if !ok {
		return totals
	}
	for _, point := range sum.Data.(metricdata.Sum[int64]).DataPoints {
		stage, _ := point.Attributes.Value("stage")
		totals[stage.AsString()] = point.Value
	}
	return totals
}
