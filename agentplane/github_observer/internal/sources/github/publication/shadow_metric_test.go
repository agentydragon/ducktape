package publication

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestShadowCounterRecordsPredictionAndMatch(t *testing.T) {
	reader := metrics.Global(t)
	ObservePage(t.Context(), false, true)
	const name = "agentplane_github_observer_event_shadow_pages_total"
	export := metrics.Collect(t, reader)
	sum, ok := export[name].Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 {
		t.Fatalf("want one counter point, got %v", export[name].Data)
	}
	want := attribute.NewSet(attribute.Bool("candidate", false), attribute.Bool("matched", true))
	if point := sum.DataPoints[0]; point.Value != 1 || !point.Attributes.Equals(&want) {
		t.Errorf("got %v, want one page with %v", point, want)
	}
}
