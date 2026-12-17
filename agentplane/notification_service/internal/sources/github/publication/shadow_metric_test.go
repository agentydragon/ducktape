package publication

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestShadowCountersSeparateRoutingPredictions(t *testing.T) {
	reader := metrics.Global(t)
	Adapter{Mode: "shadow"}.ObservePage(t.Context(), true, false)
	Adapter{Mode: "targeted"}.ObservePage(t.Context(), false, true)
	export := metrics.Collect(t, reader)
	for name, candidate := range map[string]bool{
		"agentplane_notifications_github_shadow_pages_total":       true,
		"agentplane_notifications_github_event_shadow_pages_total": false,
	} {
		sum, ok := export[name].Data.(metricdata.Sum[int64])
		if !ok || len(sum.DataPoints) != 1 {
			t.Fatalf("%s: want one counter point, got %v", name, export[name].Data)
		}
		point := sum.DataPoints[0]
		want := attribute.NewSet(attribute.Bool("candidate", candidate), attribute.Bool("matched", !candidate))
		if point.Value != 1 || !point.Attributes.Equals(&want) {
			t.Errorf("%s: got %v, want one page with %v", name, point, want)
		}
	}
}
