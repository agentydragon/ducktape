package server

import (
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/proto"
)

const (
	testGrantedRoute = "test-provider/test-granted-route"
	testOtherRoute   = "test-provider/test-other-route"
	testCallerUID    = "00000000-0000-4000-8000-000000000501"
	testMaxRouteBody = 256
)

// withRoutes writes testGrantedRoute for $granted and testOtherRoute for $other.
var withRoutes = strings.NewReplacer("$granted", testGrantedRoute, "$other", testOtherRoute).Replace

// grantingView grants testGrantedRoute to testCallerUID. synced says whether its watches have listed once.
func grantingView(synced bool) routeGrantView {
	index := routeaccess.NewIndex()
	index.PutIdentity(testCallerUID)
	set := &policypb.PolicyResourceIdentity{Name: "test-routes", Namespace: "test", Uid: "uid-test-routes"}
	index.PutPolicySet(&policypb.PolicySet{Identity: set, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: &resourcepb.LlmRouteAccess{Names: []string{testGrantedRoute}}}},
	}}})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-caller-routes", Namespace: "test"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: testCallerUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Uid}},
		},
	})
	health := watchhealth.New()
	if synced {
		health.MarkSynced()
	}
	return routeGrantView{index: index, health: health}
}

// newTestRouteGrants checks calls against view in mode, counting refusals in the returned reader.
func newTestRouteGrants(t *testing.T, view routeGrantView, mode llmingressconfig.RouteGrantMode) (*routeGrants, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	grants, err := newRouteGrants(&llmingressconfig.RouteGrants{
		PolicyNamespace: proto.String("test-route-policies"),
		Mode:            mode.Enum(),
		MaxBodyBytes:    proto.Int32(testMaxRouteBody),
	}, view, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return grants, reader
}

// refusalCounts reads the refusal counter as "<reason> enforced=<bool>" totals.
func refusalCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "agentplane_llm_ingress_route_refusals_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				reason, _ := point.Attributes.Value("reason")
				enforced, _ := point.Attributes.Value("enforced")
				counts[fmt.Sprintf("%s enforced=%t", reason.AsString(), enforced.AsBool())] += point.Value
			}
		}
	}
	return counts
}

func bodyCall(body, encoding string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", reader)
	if encoding != "" {
		request.Header.Set("Content-Encoding", encoding)
	}
	return request
}

// forward admits request as the ingress does and reads its body as the transport would. It returns the call's
// refusal, or the bytes forwarded.
func forward(t *testing.T, grants *routeGrants, request *http.Request, caller string) (*routeRefusal, string) {
	t.Helper()
	if refusal := grants.admitBody(request, caller, nil); refusal != nil {
		return refusal, ""
	}
	defer request.Body.Close()
	forwarded, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	return nil, string(forwarded)
}

// Exercise a chunked request: an early valid route cannot authorize the prefix
// when a later field makes the whole request invalid.
func TestRefusedBodyNeverReachesTransport(t *testing.T) {
	for _, body := range []string{
		`{"input":"private","model":"$other"}`,
		`{"model":"$granted","input":"private","model":"$other"}`,
	} {
		grants, _ := newTestRouteGrants(t, grantingView(true), llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE)
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", iotest.OneByteReader(strings.NewReader(withRoutes(body))))
		if refusal := grants.admitBody(request, testCallerUID, nil); refusal == nil {
			prefix, err := io.ReadAll(request.Body)
			t.Fatalf("transport received a refused request (%d body bytes, read error %v)", len(prefix), err)
		}
	}
}

func TestBodyCapacityReturnsAfterRefusalAndForwarding(t *testing.T) {
	grants, _ := newTestRouteGrants(t, grantingView(true), llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE)
	// Leave room for just one test upload.
	grants.buffered.Store(bodyBudget - testMaxRouteBody - 1)
	body := withRoutes(`{"model":"$granted"}`)
	interrupted := io.MultiReader(strings.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF))
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", interrupted)
	if refused := grants.admitBody(request, testCallerUID, nil); refused == nil || refused.status != http.StatusBadRequest {
		t.Fatalf("interrupted upload: %v", refused)
	}
	held := bodyCall(body, "")
	if refused := grants.admitBody(held, testCallerUID, nil); refused != nil {
		t.Fatal(refused)
	}
	if refused := grants.admitBody(bodyCall(body, ""), testCallerUID, nil); refused == nil || refused.status != http.StatusServiceUnavailable {
		t.Fatalf("while first upload is pending: %v", refused)
	}
	if err := held.Body.Close(); err != nil {
		t.Fatal(err)
	}
	exact := body + strings.Repeat(" ", testMaxRouteBody-len(body))
	if refused, got := forward(t, grants, bodyCall(exact, ""), testCallerUID); refused != nil || got != exact {
		t.Fatalf("upload at limit: %v, forwarded %d bytes", refused, len(got))
	}
}

// A call passes only when its body's top-level `model`, read exactly as LiteLLM reads it, is granted to the
// caller's Identity; a passing body is forwarded byte for byte.
func TestBodyRouteIsCheckedAsLiteLLMReadsIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		encoding string
		// noIdentity is a caller whose credential names no Identity.
		noIdentity bool
		unsynced   bool
		// status is the refusal's, or 0 for a call that passes.
		status int
		reason string
	}{
		{name: "granted", body: `{"model":"$granted","input":"hi"}`},
		{name: "granted after nested model members", body: `{"input":[{"model":"$other"}],"metadata":{"model":"$other"},"model":"$granted"}`},
		{name: "another route", body: `{"model":"$other"}`, status: http.StatusForbidden, reason: "not_granted"},
		{name: "case variant of the key is not `model`", body: `{"model":"$other","Model":"$granted"}`, status: http.StatusForbidden, reason: "not_granted"},
		{name: "caller with no Identity", body: `{"model":"$granted"}`, noIdentity: true, status: http.StatusForbidden, reason: "not_granted"},
		{name: "grants not yet synced", body: `{"model":"$granted"}`, unsynced: true, status: http.StatusServiceUnavailable, reason: "grants_unavailable"},
		{name: "no route", body: `{"input":"hi"}`, status: http.StatusForbidden, reason: "no_route"},
		{name: "no body", status: http.StatusForbidden, reason: "no_route"},
		{name: "model given twice", body: `{"model":"$granted","model":"$other"}`, status: http.StatusBadRequest, reason: "unreadable"},
		{name: "model not a string", body: `{"model":["$granted"]}`, status: http.StatusBadRequest, reason: "unreadable"},
		{name: "not an object", body: `["$granted"]`, status: http.StatusBadRequest, reason: "unreadable"},
		{name: "data after the object", body: `{"model":"$granted"}{"model":"$other"}`, status: http.StatusBadRequest, reason: "unreadable"},
		{name: "encoded body", body: `{"model":"$granted"}`, encoding: "gzip", status: http.StatusBadRequest, reason: "unreadable"},
		{name: "over the size limit", body: `{"model":"$granted","input":"` + strings.Repeat("x", testMaxRouteBody) + `"}`, status: http.StatusRequestEntityTooLarge, reason: "too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := testCallerUID
			if tc.noIdentity {
				caller = ""
			}
			grants, _ := newTestRouteGrants(t, grantingView(!tc.unsynced), llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE)
			body := withRoutes(tc.body)
			refusal, forwarded := forward(t, grants, bodyCall(body, tc.encoding), caller)
			if tc.status == 0 {
				if refusal != nil || forwarded != body {
					t.Fatalf("forwarded %q, refused %v; want %q forwarded", forwarded, refusal, body)
				}
				return
			}
			if refusal == nil || refusal.status != tc.status || refusal.reason != tc.reason {
				t.Fatalf("refusal = %+v, want status %d reason %s", refusal, tc.status, tc.reason)
			}
		})
	}
}

// Observing, every call is forwarded whole, a large one included, and each call the grants would refuse is counted.
func TestObservedCallsAreForwardedAndCounted(t *testing.T) {
	grants, reader := newTestRouteGrants(t, grantingView(true), llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_OBSERVE)
	for _, body := range []string{
		withRoutes(`{"model":"$granted"}`),
		withRoutes(`{"model":"$other"}`),
		withRoutes(`{"model":"$granted","input":"` + strings.Repeat("x", 2*testMaxRouteBody) + `"}`),
	} {
		if refusal, forwarded := forward(t, grants, bodyCall(body, ""), testCallerUID); refusal != nil || forwarded != body {
			t.Fatalf("forwarded %d bytes, refused %v; want the %d-byte body", len(forwarded), refusal, len(body))
		}
	}
	want := map[string]int64{"not_granted enforced=false": 1, "too_large enforced=false": 1}
	if got := refusalCounts(t, reader); !maps.Equal(got, want) {
		t.Fatalf("refusal counts = %v, want %v", got, want)
	}
}
