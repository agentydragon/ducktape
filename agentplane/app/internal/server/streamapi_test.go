package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func TestOperatorStreamsAndProxyRoutesRejectWorkloadTokens(t *testing.T) {
	authentication := testauth.New(t)
	server := newHTTPServer(authentication.Auth)
	const procedure = "/test.v1.Service/Call"
	upstream := func() *streamTestUpstream { return &streamTestUpstream{procedures: []string{procedure}} }
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{
		DispatcherHTTP: upstream(),
		ActionHTTP:     upstream(),
		ConnectionHTTP: upstream(),
		EgressHTTP:     upstream(),
		PolicyHTTP:     upstream(),
	})
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/environment-uids/demo/console/stream"},
		{http.MethodPost, "/upstream/dispatcher" + procedure},
		{http.MethodPost, "/upstream/actions" + procedure},
		{http.MethodPost, "/upstream/connections" + procedure},
		{http.MethodPost, "/upstream/egress" + procedure},
		{http.MethodPost, "/upstream/policy" + procedure},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			request := httptest.NewRequest(route.method, route.path, nil)
			request.Header.Set("Authorization", "Bearer workload-token")
			response := httptest.NewRecorder()
			server.Handler(authentication.Auth).ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("workload-token access to operator route = %d %s, want 401", response.Code, response.Body.String())
			}
		})
	}
}

func TestHistoryFacadeRequiresAnAuthenticatedCaller(t *testing.T) {
	authentication := testauth.New(t)
	server := newHTTPServer(authentication.Auth)
	var gotPath, gotBearer string
	const procedure = "/test.history.v1.Service/Call"
	upstream := &streamTestUpstream{procedures: []string{procedure}, forward: func(w http.ResponseWriter, _ *http.Request, _ context.Context, path, bearer string) error {
		gotPath, gotBearer = path, bearer
		w.Header().Set("Content-Type", "application/proto")
		w.WriteHeader(http.StatusOK)
		_, err := io.WriteString(w, "history bytes")
		return err
	}}
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{HistoryHTTP: upstream})

	path := "/upstream/history" + procedure
	unauthenticated := httptest.NewRecorder()
	server.Handler(authentication.Auth).ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodPost, path, nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated History facade status = %d, want %d", unauthenticated.Code, http.StatusUnauthorized)
	}

	request := httptest.NewRequest(http.MethodPost, path+"?limit=30", nil)
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	authentication.Authorize(request)
	response := httptest.NewRecorder()
	server.Handler(authentication.Auth).ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "history bytes" {
		t.Fatalf("authenticated History facade response = %d %q", response.Code, response.Body.String())
	}
	if gotPath != strings.TrimPrefix(procedure, "/") || gotBearer != "" {
		t.Fatalf("History upstream path/bearer = %q/%q", gotPath, gotBearer)
	}
}

type typedHistoryServer struct {
	historypb.UnimplementedHistoryServiceServer
	requests         chan *historypb.ReadThreadEntitiesRequest
	selectedRequests chan *historypb.WatchSessionSummariesRequest
	holdSelected     bool
}

func (s *typedHistoryServer) ReadThreadEntities(_ context.Context, request *historypb.ReadThreadEntitiesRequest) (*historypb.ReadThreadEntitiesResponse, error) {
	s.requests <- request
	return &historypb.ReadThreadEntitiesResponse{
		ProjectionEpoch: "history-v1", ThroughCursor: 1<<53 + 7,
		Entities: []*historypb.ThreadEntity{{
			SessionId: request.SessionId, EntityId: "tool", EntityIndex: 2,
			Entity: &historypb.ThreadEntity_Item{Item: &historypb.ThreadItem{
				Kind:       eventpb.ItemKind_ITEM_KIND_TOOL_CALL,
				Completion: &historypb.ThreadItem_Tool{Tool: &historypb.ThreadItemToolCompletion{Succeeded: false}},
			}},
		}},
	}, nil
}

func TestHistoryEntityGeneratedFacade(t *testing.T) {
	grpcServer := grpc.NewServer()
	servicer := &typedHistoryServer{requests: make(chan *historypb.ReadThreadEntitiesRequest, 1)}
	historypb.RegisterHistoryServiceServer(grpcServer, servicer)
	target := grpcserver.Serve(t, grpcServer)
	generated, err := newFacade(t.Context(), target, time.Second, nil, &historypb.HistoryService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	authentication := testauth.New(t)
	app := newHTTPServer(authentication.Auth)
	streamhttp.RegisterRoutes(app, app.DrainDone(), streamhttp.Dependencies{HistoryHTTP: generated})
	const id = "9b6d568a-2253-43d7-a7d4-190e98359594"
	procedure := "/upstream/history" + historypb.HistoryService_ReadThreadEntities_FullMethodName
	body, err := proto.Marshal(&historypb.ReadThreadEntitiesRequest{SessionId: id, Window: &historypb.ReadThreadEntitiesRequest_Range{
		Range: &historypb.EntityRange{StartEntityIndex: 2, Limit: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, procedure, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	authentication.Authorize(request)
	response := httptest.NewRecorder()
	app.Handler(authentication.Auth).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("entity facade status = %d: %s", response.Code, response.Body.String())
	}
	got := &historypb.ReadThreadEntitiesResponse{}
	if err := proto.Unmarshal(response.Body.Bytes(), got); err != nil {
		t.Fatal(err)
	}
	if got.ThroughCursor != 1<<53+7 || len(got.Entities) != 1 || got.Entities[0].GetItem().GetTool() == nil || got.Entities[0].GetItem().GetTool().Succeeded {
		t.Fatalf("entity facade lost protobuf data: %v", got)
	}
	received := <-servicer.requests
	if received.SessionId != id || received.GetRange().GetStartEntityIndex() != 2 || received.GetRange().GetLimit() != 1 {
		t.Fatalf("entity request = %v", received)
	}
	body, err = proto.Marshal(&historypb.ReadThreadEntitiesRequest{SessionId: id, Window: &historypb.ReadThreadEntitiesRequest_Keys{
		Keys: &historypb.EntityKeys{Keys: []*historypb.EntityKey{{EntityKind: historypb.ThreadEntityKind_THREAD_ENTITY_KIND_ITEM, EntityId: "tool"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, procedure, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	authentication.Authorize(request)
	response = httptest.NewRecorder()
	app.Handler(authentication.Auth).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("keyed entity facade status = %d: %s", response.Code, response.Body.String())
	}
	received = <-servicer.requests
	if len(received.GetKeys().GetKeys()) != 1 || received.GetKeys().GetKeys()[0].GetEntityKind() != historypb.ThreadEntityKind_THREAD_ENTITY_KIND_ITEM {
		t.Fatalf("keyed entity request = %v", received)
	}
}

func TestDispatcherFacadeRequiresOperatorSession(t *testing.T) {
	authentication := testauth.New(t)
	server := newHTTPServer(authentication.Auth)
	forwarded := 0
	const procedure = "/test.dispatcher.v1.Service/Call"
	upstream := &streamTestUpstream{procedures: []string{procedure}, forward: func(w http.ResponseWriter, _ *http.Request, _ context.Context, _, _ string) error {
		forwarded++
		w.WriteHeader(http.StatusAccepted)
		return nil
	}}
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{DispatcherHTTP: upstream})
	path := "/upstream/dispatcher" + procedure

	unauthenticated := httptest.NewRecorder()
	server.Handler(authentication.Auth).ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodPost, path, nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous Connect call status = %d, want 401", unauthenticated.Code)
	}
	request := httptest.NewRequest(http.MethodPost, path, nil)
	authentication.Authorize(request)
	response := httptest.NewRecorder()
	server.Handler(authentication.Auth).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("operator bearer without a browser session for %s = %d %s, want 403", path, response.Code, response.Body.String())
	}
	legacy := httptest.NewRecorder()
	server.Handler(authentication.Auth).ServeHTTP(legacy, httptest.NewRequest(http.MethodGet, "/upstream/dispatcher/v1/dispatches/command-a", nil))
	if legacy.Code != http.StatusNotFound {
		t.Fatalf("legacy Dispatcher path status = %d, want 404", legacy.Code)
	}
	if forwarded != 0 {
		t.Fatalf("unauthenticated request reached Dispatcher %d times", forwarded)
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

func TestEnvironmentConnectRoutesRejectLegacyAndRestrictVolumeOperations(t *testing.T) {
	fixture := testauth.New(t)
	server := newHTTPServer(fixture.Auth)
	upstream, err := newFacade(t.Context(), "127.0.0.1:1", time.Second, nil, &environmentpb.EnvironmentService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{EnvironmentHTTP: upstream})
	handler := server.Handler(fixture.Auth)

	for _, test := range []struct {
		method, path string
		wantStatus   int
	}{
		{http.MethodGet, "/upstream/environments/v1/environment-uids/22222222-2222-4222-8222-222222222222", http.StatusNotFound},
		{http.MethodPost, "/upstream/environments/test.environment.Service/Unknown", http.StatusNotFound},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_WakeEnvironment_FullMethodName, http.StatusNotFound},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_ListVolumes_FullMethodName, http.StatusForbidden},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_CreateVolume_FullMethodName, http.StatusForbidden},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_DeleteVolume_FullMethodName, http.StatusForbidden},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_GetEnvironmentResources_FullMethodName, http.StatusForbidden},
		{http.MethodPost, "/upstream/environments" + environmentpb.EnvironmentService_BatchGetEnvironmentResourceSummaries_FullMethodName, http.StatusForbidden},
	} {
		request := httptest.NewRequest(test.method, test.path, nil)
		fixture.Authorize(request)
		request.Header.Set("Content-Type", "application/proto")
		request.Header.Set("Connect-Protocol-Version", "1")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.wantStatus {
			t.Errorf("%s %s = %d %s, want %d", test.method, test.path, response.Code, response.Body.String(), test.wantStatus)
		}
	}
}

func TestEnvironmentConnectRoutesForwardCallerRequests(t *testing.T) {
	fixture := testauth.New(t)
	server := newHTTPServer(fixture.Auth)
	var gotPath, gotMethod, gotQuery string
	upstream := &streamTestUpstream{procedures: []string{
		"/test.environment.v1.EnvironmentService/GetEnvironment",
		"/test.environment.v1.EnvironmentService/WatchEnvironments",
	}, forward: func(w http.ResponseWriter, request *http.Request, _ context.Context, path, bearer string) error {
		gotPath, gotMethod, gotQuery = path, request.Method, request.URL.RawQuery
		if bearer != "" {
			t.Fatalf("unexpected forwarded bearer: %q", bearer)
		}
		w.Header().Set("Content-Type", "application/proto")
		w.WriteHeader(http.StatusOK)
		return nil
	}}
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{EnvironmentHTTP: upstream})
	handler := server.Handler(fixture.Auth)

	const procedure = "/test.environment.v1.EnvironmentService/GetEnvironment"
	path := "/upstream/environments" + procedure
	unauthenticated := httptest.NewRecorder()
	handler.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodPost, path, nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous Environment call = %d, want 401", unauthenticated.Code)
	}

	request := httptest.NewRequest(http.MethodPost, path+"?field=one", nil)
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	fixture.Authorize(request)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || gotPath != strings.TrimPrefix(procedure, "/") || gotMethod != http.MethodPost || gotQuery != "field=one" {
		t.Fatalf("Connect caller response = %d, forwarded %s %s?%s", response.Code, gotMethod, gotPath, gotQuery)
	}

	legacy := httptest.NewRecorder()
	legacyRequest := httptest.NewRequest(http.MethodGet, "/upstream/environments/v1/environment-templates", nil)
	fixture.Authorize(legacyRequest)
	handler.ServeHTTP(legacy, legacyRequest)
	if legacy.Code != http.StatusNotFound {
		t.Fatalf("legacy Environment route = %d, want 404", legacy.Code)
	}
}

func TestEnvironmentGetCancelsUpstreamWithRequest(t *testing.T) {
	authentication := testauth.New(t)
	server := newHTTPServer(authentication.Auth)
	started := make(chan context.Context, 1)
	canceled := make(chan error, 1)
	const procedure = "/test.environment.v1.EnvironmentService/GetEnvironment"
	upstream := &streamTestUpstream{procedures: []string{procedure}, forward: func(_ http.ResponseWriter, _ *http.Request, ctx context.Context, _, _ string) error {
		started <- ctx
		<-ctx.Done()
		canceled <- ctx.Err()
		return ctx.Err()
	}}
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{EnvironmentHTTP: upstream})
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodPost, "/upstream/environments"+procedure, nil).WithContext(ctx)
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	authentication.Authorize(request)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		server.Handler(authentication.Auth).ServeHTTP(response, request)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("EnvironmentService Get did not reach upstream")
	}
	cancel()
	select {
	case err := <-canceled:
		if err != context.Canceled {
			t.Fatalf("upstream context error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not reach EnvironmentService Get")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("EnvironmentService Get did not finish after request cancellation")
	}
}

func (s *typedHistoryServer) WatchSessionSummaries(req *historypb.WatchSessionSummariesRequest, stream grpc.ServerStreamingServer[historypb.WatchSessionSummariesResponse]) error {
	if s.selectedRequests != nil {
		s.selectedRequests <- req
	}
	if err := stream.Send(&historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Snapshot{Snapshot: &historypb.BatchGetSessionSummariesResponse{Summaries: []*historypb.SessionSummary{{SessionId: req.GetSelected().GetSessionIds()[0]}}}}}); err != nil {
		return err
	}
	if s.holdSelected {
		<-stream.Context().Done()
	}
	return nil
}

func TestHistorySelectedSummariesGeneratedFacade(t *testing.T) {
	grpcServer := grpc.NewServer()
	servicer := &typedHistoryServer{holdSelected: true, selectedRequests: make(chan *historypb.WatchSessionSummariesRequest, 1)}
	historypb.RegisterHistoryServiceServer(grpcServer, servicer)
	target := grpcserver.Serve(t, grpcServer)
	generated, err := newFacade(t.Context(), target, time.Second, nil, &historypb.HistoryService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	authentication := testauth.New(t)
	app := newHTTPServer(authentication.Auth)
	streamhttp.RegisterRoutes(app, app.DrainDone(), streamhttp.Dependencies{HistoryHTTP: generated})
	httpServer := httptest.NewServer(app.Handler(authentication.Auth))
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := connect.NewClient[historypb.WatchSessionSummariesRequest, historypb.WatchSessionSummariesResponse](
		httpServer.Client(), httpServer.URL+"/upstream/history"+historypb.HistoryService_WatchSessionSummaries_FullMethodName,
	)
	request := connect.NewRequest(&historypb.WatchSessionSummariesRequest{Selected: &historypb.SelectedSessionSummaries{
		SessionIds: []string{"11111111-1111-1111-1111-111111111111"},
		FieldMask:  &fieldmaskpb.FieldMask{Paths: []string{"last_event_at", "attached.spec.model"}},
	}})
	authentication.Authorize(&http.Request{Header: request.Header()})
	stream, err := client.CallServerStream(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetSnapshot().GetSummaries()[0].GetSessionId() != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("selected summary Connect stream: %v, %v", stream.Msg(), stream.Err())
	}
	if got := (<-servicer.selectedRequests).GetSelected().GetFieldMask().GetPaths(); !slices.Equal(got, []string{"last_event_at", "attached.spec.model"}) {
		t.Fatalf("field set reached History as %q", got)
	}
}
