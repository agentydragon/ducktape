package streams

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/federation"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sandboxes"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
)

func TestConsoleRelayFlushesBinaryOutputIncludingBytesReturnedWithEOF(t *testing.T) {
	response := httptest.NewRecorder()
	startSSE(response)
	headers := response.Header()
	if !response.Flushed || response.Code != http.StatusOK ||
		headers.Get("Content-Type") != "text/event-stream; charset=utf-8" ||
		headers.Get("Cache-Control") != "no-store" || headers.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("SSE response = %d %#v, flushed=%t", response.Code, headers, response.Flushed)
	}
	response.Flushed = false
	routes := &streamingRoutes{}
	reader := io.MultiReader(strings.NewReader("abc"), iotest.DataErrReader(strings.NewReader("\x00\xff")))
	routes.relayConsole(response, t.Context(), reader)
	const want = "event: output\ndata: \"YWJj\"\n\nevent: output\ndata: \"AP8=\"\n\n"
	if !response.Flushed || response.Body.String() != want {
		t.Fatalf("console output = %q, flushed=%t", response.Body.String(), response.Flushed)
	}
}

func TestConsoleRelayReportsUnavailableAsJSONString(t *testing.T) {
	response := httptest.NewRecorder()
	routes := &streamingRoutes{}
	refused := &sandboxes.ConsoleUnavailableError{Name: "demo", Status: http.StatusConflict}
	routes.relayConsole(response, t.Context(), iotest.ErrReader(refused))
	want := "event: unavailable\ndata: \"" + refused.Error() + "\"\n\n"
	if !response.Flushed || response.Body.String() != want {
		t.Fatalf("console refusal = %q, flushed=%t", response.Body.String(), response.Flushed)
	}
}

type streamTestUpstream struct {
	procedures []string
	forward    func(http.ResponseWriter, *http.Request, context.Context, string, string) error
}

func (f *streamTestUpstream) ConnectProcedures() []string { return f.procedures }

func (f *streamTestUpstream) ForwardHTTP(w http.ResponseWriter, request *http.Request, ctx context.Context, path, bearer string) error {
	return f.forward(w, request, ctx, path, bearer)
}

type recordedRoute struct {
	handler      http.Handler
	operatorOnly bool
}

type routeRecorder struct{ routes map[string]recordedRoute }

func (r *routeRecorder) RegisterRawRoute(pattern string, handler http.Handler, operatorOnly bool) {
	r.routes[pattern] = recordedRoute{handler: handler, operatorOnly: operatorOnly}
}

func TestRegisterRoutesUsesOnlyAdvertisedConnectProcedures(t *testing.T) {
	environment := &streamTestUpstream{procedures: []string{
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
		environmentpb.EnvironmentService_ListVolumes_FullMethodName,
	}}
	action := &streamTestUpstream{procedures: []string{"/test.actions.v1.ActionService/ListActionGroups"}}
	history := &streamTestUpstream{procedures: []string{"/test.history.v1.HistoryService/ReadThreadEntities"}}
	registrar := &routeRecorder{routes: make(map[string]recordedRoute)}
	RegisterRoutes(registrar, nil, Dependencies{
		EnvironmentHTTP: environment,
		ActionHTTP:      action,
		HistoryHTTP:     history,
	})

	want := map[string]bool{
		"POST /upstream/environments" + environmentpb.EnvironmentService_GetEnvironment_FullMethodName: false,
		"POST /upstream/environments" + environmentpb.EnvironmentService_ListVolumes_FullMethodName:    true,
		"POST /upstream/actions/test.actions.v1.ActionService/ListActionGroups":                        true,
		"POST /upstream/history/test.history.v1.HistoryService/ReadThreadEntities":                     false,
		"GET /environment-uids/{uid}/console/stream":                                                   true,
	}
	if len(registrar.routes) != len(want) {
		t.Fatalf("registered routes = %v, want only %v", registrar.routes, want)
	}
	for pattern, operatorOnly := range want {
		got, ok := registrar.routes[pattern]
		if !ok || got.operatorOnly != operatorOnly || got.handler == nil {
			t.Errorf("route %q = %#v, present=%t; want operatorOnly=%t", pattern, got, ok, operatorOnly)
		}
	}
}

func TestUpstreamRouteForwardersPreserveFacadeAndDispatcherResponses(t *testing.T) {
	var bodyText string
	var gotMethod, gotPath, gotQuery, gotBearer string
	upstream := &streamTestUpstream{forward: func(w http.ResponseWriter, request *http.Request, _ context.Context, path, bearer string) error {
		gotMethod, gotPath, gotQuery, gotBearer = request.Method, path, request.URL.RawQuery, bearer
		requestBody, err := io.ReadAll(request.Body)
		if err != nil {
			return err
		}
		bodyText = string(requestBody)
		w.Header().Set("Content-Type", "application/proto")
		w.WriteHeader(http.StatusAccepted)
		_, err = io.WriteString(w, `{"ok":true}`)
		return err
	}}
	request := httptest.NewRequest(http.MethodPost, "/upstream/actions/test.actions.v1.ActionService/Call?x=1", strings.NewReader("streamed request"))
	request.SetPathValue("path", "test.actions.v1.ActionService/Call")
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("Accept", "application/proto")
	request.Header.Set("User-Agent", "stream-test")
	request.Header.Set("Cookie", "must-not-forward")
	response := httptest.NewRecorder()
	forwardUpstream(response, request, context.Background(), upstream, "federated-token")
	if response.Code != http.StatusAccepted || response.Body.String() != `{"ok":true}` {
		t.Fatalf("action facade response = %d %q", response.Code, response.Body.String())
	}
	if gotMethod != http.MethodPost || gotPath != "test.actions.v1.ActionService/Call" || gotQuery != "x=1" || gotBearer != "federated-token" || bodyText != "streamed request" {
		t.Fatalf("facade request = %s %s?%s bearer=%q body=%q", gotMethod, gotPath, gotQuery, gotBearer, bodyText)
	}
	if response.Header().Get("Content-Type") != "application/proto" {
		t.Fatalf("facade response headers = %#v", response.Header())
	}

	failed := &streamTestUpstream{forward: func(http.ResponseWriter, *http.Request, context.Context, string, string) error {
		return context.DeadlineExceeded
	}}
	failedResponse := httptest.NewRecorder()
	forwardUpstream(failedResponse, request, context.Background(), failed, "token")
	var failedBody struct {
		Detail struct {
			Method    string `json:"method"`
			URL       string `json:"url"`
			ErrorType string `json:"error_type"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(failedResponse.Body.Bytes(), &failedBody); err != nil {
		t.Fatal(err)
	}
	if failedResponse.Code != http.StatusGatewayTimeout || failedBody.Detail.Method != http.MethodPost ||
		failedBody.Detail.URL != request.URL.Path || failedBody.Detail.ErrorType == "" {
		t.Fatalf("facade forwarding error = %d %s", failedResponse.Code, failedResponse.Body.String())
	}

	var dispatcherPath, dispatcherQuery string
	dispatcher := &streamTestUpstream{forward: func(w http.ResponseWriter, request *http.Request, _ context.Context, path, bearer string) error {
		dispatcherPath, dispatcherQuery = path, request.URL.RawQuery
		if bearer != "" {
			t.Errorf("dispatcher forward bearer = %q", bearer)
		}
		w.WriteHeader(http.StatusPartialContent)
		_, err := io.WriteString(w, "dispatcher bytes")
		return err
	}}
	dispatcherRequest := httptest.NewRequest(http.MethodPost, "/upstream/dispatcher/test.dispatcher.v1.Service/List?cursor=3", nil)
	dispatcherRequest.SetPathValue("path", "test.dispatcher.v1.Service/List")
	dispatcherRequest.Header.Set("Content-Type", "application/proto")
	dispatcherRequest.Header.Set("Connect-Protocol-Version", "1")
	dispatcherResponse := httptest.NewRecorder()
	forwardUpstream(dispatcherResponse, dispatcherRequest, context.Background(), dispatcher, "")
	if dispatcherPath != "test.dispatcher.v1.Service/List" || dispatcherQuery != "cursor=3" || dispatcherResponse.Code != http.StatusPartialContent || dispatcherResponse.Body.String() != "dispatcher bytes" {
		t.Fatalf("dispatcher forwarding = %q?%q -> %d %q", dispatcherPath, dispatcherQuery, dispatcherResponse.Code, dispatcherResponse.Body.String())
	}
}

func TestUpstreamFacadeForwarderPassesCancellation(t *testing.T) {
	entered := make(chan struct{})
	upstream := &streamTestUpstream{forward: func(_ http.ResponseWriter, _ *http.Request, ctx context.Context, _, _ string) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, "/upstream/actions/example.v1.Service/Call", nil)
	request.SetPathValue("path", "example.v1.Service/Call")
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		forwardUpstream(response, request, ctx, upstream, "token")
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("upstream was not called")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upstream forwarder did not return after request cancellation")
	}
}

// A History summaries watch and an Electric live shape must end at drain, not at the HTTP
// server's shutdown timeout.
func TestHistoryAndElectricStreamsEndAtDrain(t *testing.T) {
	cases := map[string]func(*streamingRoutes, http.ResponseWriter, *http.Request, chan<- struct{}){
		"history": func(routes *streamingRoutes, w http.ResponseWriter, request *http.Request, entered chan<- struct{}) {
			upstream := &streamTestUpstream{forward: func(_ http.ResponseWriter, _ *http.Request, ctx context.Context, _, _ string) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			}}
			request.SetPathValue("path", "history.v1.HistoryService/WatchSessionSummaries")
			routes.historyFacade(w, request, upstream)
		},
		"electric": func(routes *streamingRoutes, w http.ResponseWriter, request *http.Request, entered chan<- struct{}) {
			routes.deps.Electric = http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
				close(entered)
				<-request.Context().Done()
			})
			routes.electric(w, request)
		},
	}
	for name, serve := range cases {
		t.Run(name, func(t *testing.T) {
			drain := make(chan struct{})
			routes := newStreamingRoutes(drain, Dependencies{})
			method := http.MethodPost
			if name == "electric" {
				method = http.MethodGet
			}
			request := httptest.NewRequest(method, "/stream", nil)
			entered := make(chan struct{})
			done := make(chan struct{})
			go func() {
				serve(routes, httptest.NewRecorder(), request, entered)
				close(done)
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("stream was not opened")
			}
			close(drain)
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("stream outlived drain")
			}
		})
	}
}

func TestConnectFederationRefusal(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/upstream/actions/example.Service/Decide", nil)
	req.SetPathValue("path", "example.Service/Decide")
	req.Header.Set("Content-Type", "application/proto")
	req.Header.Set("Connect-Protocol-Version", "1")
	response := httptest.NewRecorder()
	writeFederationError(response, req, &federation.FederationError{Status: http.StatusBadGateway, Code: "operator_federation_exchange_failed"})
	var body struct{ Code, Message string }
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "unavailable" || body.Message != `{"detail":{"code":"operator_federation_exchange_failed"}}` {
		t.Fatalf("unexpected Connect refusal: %s", response.Body)
	}
}
