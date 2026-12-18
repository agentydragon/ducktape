package resourcemetrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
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
		Url: proto.String(server.URL + "/prometheus/"), RequestTimeout: durationpb.New(2 * time.Second), MaxSampleAge: durationpb.New(2 * time.Minute),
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

func TestNewReadsDurationOrLegacySeconds(t *testing.T) {
	for name, limits := range map[string]string{
		"legacy seconds": "request_timeout_seconds: 2\nmax_sample_age_seconds: 120\n",
		"Duration":       "request_timeout: 2s\nmax_sample_age: \"120s\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			settings := &environmentsconfig.ResourceMetrics{}
			if err := protosettings.Load(writeSettings(t, "url: http://metrics.test/\n"+limits), settings); err != nil {
				t.Fatal(err)
			}
			if client := New(settings); client.client.Timeout != 2*time.Second || client.maxAge != 2*time.Minute {
				t.Fatalf("timeout %v, max age %v", client.client.Timeout, client.maxAge)
			}
		})
	}
}

func TestSettingsRejectInvalidDurationLimits(t *testing.T) {
	for _, tc := range []struct{ name, limits, rule string }{
		{"both forms", "request_timeout: 2s\nrequest_timeout_seconds: 2\nmax_sample_age: 120s\n", "resource_metrics.request_timeout_required"},
		{"neither form", "request_timeout: 2s\n", "resource_metrics.max_sample_age_required"},
		{"above range", "request_timeout: 31s\nmax_sample_age: 120s\n", "duration.gte_lte"},
		{"below range", "request_timeout: 2s\nmax_sample_age: 0.5s\n", "duration.gte_lte"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := protosettings.Load(writeSettings(t, "url: http://metrics.test/\n"+tc.limits), &environmentsconfig.ResourceMetrics{})
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, tc.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, tc.rule)
			}
		})
	}
}

func writeSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "resource-metrics.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
