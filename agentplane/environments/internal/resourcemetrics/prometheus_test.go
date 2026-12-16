package resourcemetrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"google.golang.org/protobuf/proto"
)

func TestCurrentKeepsOriginalScrapeTimeAndDropsUnusableSamples(t *testing.T) {
	at := time.Now().Truncate(time.Second).Add(-20 * time.Second)
	stale := at.Add(-3 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prometheus/api/v1/query" ||
			!strings.Contains(r.URL.Query().Get("query"), `namespace="staging"`) ||
			!strings.HasSuffix(r.URL.Query().Get("query"), "[120s]") {
			t.Errorf("unexpected query %s", r.URL)
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"namespace":"staging","__name__":"%s"},"values":[[%d,"8"],[%d,"0"]]},
			{"metric":{"namespace":"staging"},"values":[[%d,"123"]]},
			{"metric":{"namespace":"staging"},"values":[[%d,"NaN"]]},
			{"metric":{"namespace":"another"},"values":[[%d,"5"]]}
		]}}`, VolumeAvailable, at.Add(-time.Second).Unix(), at.Unix(), stale.Unix(), at.Unix(), at.Unix())
	}))
	defer server.Close()
	client := New(&environmentsconfig.ResourceMetrics{
		Url: proto.String(server.URL + "/prometheus/"), RequestTimeoutSeconds: proto.Int32(2), MaxSampleAgeSeconds: proto.Int32(120),
	})
	got, err := client.Current(t.Context(), "staging")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Latest.Value != 0 || !got[0].Latest.At.Equal(at) || got[0].Labels["__name__"] != VolumeAvailable {
		t.Fatalf("expected a fresh, real zero at scrape time; got %+v", got)
	}
}

func TestInvalidEndpoint(t *testing.T) {
	for _, endpoint := range []string{"", "/prometheus", "file:///tmp", "https://user:pw@metrics", "http://metrics?namespace=foo"} {
		if err := ValidateURL(endpoint); err == nil {
			t.Errorf("accepted invalid endpoint %q", endpoint)
		}
	}
}
