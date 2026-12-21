package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	operatoractionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	webpushpb "github.com/agentydragon/ducktape/agentplane/action_service/api/web_push/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	upstreamproxy "github.com/agentydragon/ducktape/agentplane/app/internal/upstream"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/facade"
	connectionpb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type generatedEnvironmentService struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	authorization       []string
	created             *environmentpb.CreateEnvironmentRequest
	deleted             string
	deletedVolume       string
	recordTarget        string
	identityChange      *environmentpb.SetEnvironmentIdentityRequest
	diagnosticsTarget   string
	diagnosticsResponse *environmentpb.GetRuntimeDiagnosticsResponse
	diagnosticsError    error
	diagnosticsPeer     string
	diagnosticsAuth     []string
	diagnosticsCookie   []string
}

func (s *generatedEnvironmentService) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*environmentpb.CreateEnvironmentResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	s.created = request
	return &environmentpb.CreateEnvironmentResponse{Name: request.GetName(), Uid: "sandbox-uid"}, nil
}

func (s *generatedEnvironmentService) DeleteEnvironment(ctx context.Context, request *environmentpb.DeleteEnvironmentRequest) (*emptypb.Empty, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	s.deleted = request.GetEnvironmentUid()
	return &emptypb.Empty{}, nil
}

func (s *generatedEnvironmentService) DeleteVolume(ctx context.Context, request *environmentpb.DeleteVolumeRequest) (*emptypb.Empty, error) {
	peer, err := peertls.PeerIdentity(ctx)
	if err != nil || peer != peertls.AppURI {
		return nil, status.Error(codes.Unauthenticated, "App SVID is required")
	}
	s.deletedVolume = request.GetUid()
	return &emptypb.Empty{}, nil
}

func (s *generatedEnvironmentService) GetEnvironmentIdentityRecord(ctx context.Context, request *environmentpb.GetEnvironmentIdentityRecordRequest) (*environmentpb.GetEnvironmentIdentityRecordResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	s.recordTarget = request.GetEnvironmentUid()
	return &environmentpb.GetEnvironmentIdentityRecordResponse{Identity: &identitypb.Identity{Name: "test-agent", Uid: "identity-uid"}}, nil
}

func (s *generatedEnvironmentService) GetRuntimeDiagnostics(ctx context.Context, request *environmentpb.GetRuntimeDiagnosticsRequest) (*environmentpb.GetRuntimeDiagnosticsResponse, error) {
	peer, err := peertls.PeerIdentity(ctx)
	if err != nil || peer != peertls.AppURI {
		return nil, status.Error(codes.Unauthenticated, "App SVID is required")
	}
	s.diagnosticsPeer = peer
	md, _ := metadata.FromIncomingContext(ctx)
	s.diagnosticsAuth = append(s.diagnosticsAuth, md.Get("authorization")...)
	s.diagnosticsCookie = append(s.diagnosticsCookie, md.Get("cookie")...)
	if len(md.Get("authorization")) != 0 || len(md.Get("cookie")) != 0 {
		return nil, status.Error(codes.Unauthenticated, "browser credentials must not be forwarded")
	}
	s.diagnosticsTarget = request.GetEnvironmentUid()
	if s.diagnosticsError != nil {
		return nil, s.diagnosticsError
	}
	return s.diagnosticsResponse, nil
}

func (s *generatedEnvironmentService) SetEnvironmentIdentity(ctx context.Context, request *environmentpb.SetEnvironmentIdentityRequest) (*environmentpb.SetEnvironmentIdentityResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	s.identityChange = request
	return &environmentpb.SetEnvironmentIdentityResponse{}, nil
}

func TestGeneratedEnvironmentFacadeRoutesManagementWithAppSVID(t *testing.T) {
	service := &generatedEnvironmentService{}
	address, tls := appMTLSPeer(t, peertls.SandboxControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	for _, operation := range []struct{ method, url, body, path string }{
		{http.MethodPost, "/upstream/environments/v1/environments", `{"name":"created","template":"pod"}`, "v1/environments"},
		{http.MethodDelete, "/upstream/environments/v1/volumes/volume-uid", "", "v1/volumes/volume-uid"},
		{http.MethodDelete, "/upstream/environments/v1/environment-uids/sandbox-uid", "", "v1/environment-uids/sandbox-uid"},
		{http.MethodGet, "/upstream/environments/v1/environment-uids/sandbox-uid:identity-record", "", "v1/environment-uids/sandbox-uid:identity-record"},
		{http.MethodPatch, "/upstream/environments/v1/environment-uids/sandbox-uid:identity", `{"actingIdentityUid":"actor-uid"}`, "v1/environment-uids/sandbox-uid:identity"},
	} {
		request := httptest.NewRequest(operation.method, operation.url, strings.NewReader(operation.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		if err := upstream.ForwardHTTP(response, request, request.Context(), operation.path, ""); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", operation.method, operation.url, response.Code, response.Body.String())
		}
	}
	if service.deletedVolume != "volume-uid" {
		t.Fatalf("DeleteVolume UID = %q", service.deletedVolume)
	}
	if service.created.GetName() != "created" || service.created.GetTemplate() != "pod" ||
		service.deleted != "sandbox-uid" ||
		service.recordTarget != "sandbox-uid" ||
		service.identityChange.GetEnvironmentUid() != "sandbox-uid" || service.identityChange.GetActingIdentityUid() != "actor-uid" {
		t.Fatalf("generated facade requests: create=%+v delete=%+v record=%+v change=%+v", service.created, service.deleted, service.recordTarget, service.identityChange)
	}
	if len(service.authorization) != 0 {
		t.Fatalf("App SVID facade sent bearer authorization %v", service.authorization)
	}
}

func TestGeneratedEnvironmentFacadeReturnsRuntimeDiagnosticsEnvelopeAndErrors(t *testing.T) {
	observedAt := time.Date(2026, time.November, 16, 12, 34, 56, 0, time.UTC)
	const environmentUID = "sandbox-uid"
	service := &generatedEnvironmentService{diagnosticsResponse: &environmentpb.GetRuntimeDiagnosticsResponse{
		EnvironmentUid: environmentUID, IncarnationUid: "pod-uid", ObservedAt: timestamppb.New(observedAt),
		Status: &sessionpb.EnvironmentRuntimeStatus{
			EnvironmentRuntimeBootId: "boot-id",
			Processes:                []*sessionpb.HarnessProcessStatus{{ProcessId: "process-1", AssignedSessionIds: []string{"session-1"}}},
		},
	}}
	address, tls := appMTLSPeer(t, peertls.SandboxControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	request := httptest.NewRequest(
		http.MethodGet,
		"/upstream/environments/v1/environment-uids/sandbox-uid:runtime-diagnostics",
		nil,
	)
	request.Header.Set("Authorization", "Bearer browser-token")
	request.Header.Set("Cookie", "session=browser-cookie")
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, request.Context(), "v1/environment-uids/sandbox-uid:runtime-diagnostics", ""); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK {
		t.Fatalf("diagnostics facade = %d: %s", response.Code, response.Body.String())
	}
	got := &environmentpb.GetRuntimeDiagnosticsResponse{}
	if err := protojson.Unmarshal(response.Body.Bytes(), got); err != nil {
		t.Fatalf("decode diagnostics facade response %q: %v", response.Body.String(), err)
	}
	if !proto.Equal(got, service.diagnosticsResponse) {
		t.Fatalf("diagnostics facade response = %v, want full envelope %v", got, service.diagnosticsResponse)
	}
	if service.diagnosticsTarget != environmentUID {
		t.Fatalf("diagnostics target = %v", service.diagnosticsTarget)
	}
	if service.diagnosticsPeer != peertls.AppURI || len(service.diagnosticsAuth) != 0 || len(service.diagnosticsCookie) != 0 {
		t.Fatalf("diagnostics peer=%q authorization=%v cookies=%v", service.diagnosticsPeer, service.diagnosticsAuth, service.diagnosticsCookie)
	}

	service.diagnosticsError = status.Error(codes.NotFound, "environment not found")
	request = httptest.NewRequest(
		http.MethodGet,
		"/upstream/environments/v1/environment-uids/sandbox-uid:runtime-diagnostics",
		nil,
	)
	response = httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, request.Context(), "v1/environment-uids/sandbox-uid:runtime-diagnostics", ""); err != nil {
		t.Fatal(err)
	}
	var gatewayError struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &gatewayError); err != nil {
		t.Fatalf("decode diagnostics gateway error %q: %v", response.Body.String(), err)
	}
	if response.Code != http.StatusNotFound || gatewayError.Code != int(codes.NotFound) {
		t.Fatalf("diagnostics error = %d: %s", response.Code, response.Body.String())
	}
	if service.diagnosticsPeer != peertls.AppURI || len(service.diagnosticsAuth) != 0 || len(service.diagnosticsCookie) != 0 {
		t.Fatalf("diagnostics error peer=%q authorization=%v cookies=%v", service.diagnosticsPeer, service.diagnosticsAuth, service.diagnosticsCookie)
	}
}

type generatedActionService struct {
	actionpb.UnimplementedActionServiceServer

	authorization  []string
	clientIdentity []string
	cookie         []string
	privateHeader  []string
	started        chan struct{}
}

type generatedConnectionService struct {
	connectionpb.UnimplementedConnectionServiceServer
	authorization  []string
	clientIdentity []string
}

func (s *generatedConnectionService) ListConnections(ctx context.Context, _ *connectionpb.ListConnectionsRequest) (*connectionpb.ListConnectionsResponse, error) {
	identity, err := peertls.PeerIdentity(ctx)
	if err != nil || identity != peertls.AppURI {
		return nil, status.Error(codes.Unauthenticated, "App SVID is required")
	}
	s.clientIdentity = append(s.clientIdentity, identity)
	md, _ := metadata.FromIncomingContext(ctx)
	authorization := md.Get("authorization")
	s.authorization = append(s.authorization, strings.Join(authorization, ","))
	if len(authorization) != 1 || authorization[0] != "Bearer connection-token" {
		return nil, status.Error(codes.Unauthenticated, "operator bearer is required")
	}
	return &connectionpb.ListConnectionsResponse{}, nil
}

type generatedDispatcherService struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
	authorization []string
	unaryStarted  chan struct{}
	unaryCanceled chan struct{}
	watchStarted  chan struct{}
	watchCanceled chan struct{}
}

type generatedMetadataDispatcherService struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
}

func (s *generatedDispatcherService) GetDispatch(ctx context.Context, request *dispatcherpb.GetDispatchRequest) (*dispatcherpb.GetDispatchResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	if s.unaryStarted != nil {
		close(s.unaryStarted)
		<-ctx.Done()
		close(s.unaryCanceled)
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	return &dispatcherpb.GetDispatchResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.GetCommandId()}}, nil
}

func (s *generatedDispatcherService) WatchDispatches(_ *dispatcherpb.WatchDispatchesRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchDispatchesResponse]) error {
	if s.watchStarted != nil {
		close(s.watchStarted)
		<-stream.Context().Done()
		close(s.watchCanceled)
		return status.FromContextError(stream.Context().Err()).Err()
	}
	return nil
}

func (s *generatedMetadataDispatcherService) WatchDispatches(_ *dispatcherpb.WatchDispatchesRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchDispatchesResponse]) error {
	if err := stream.SendHeader(metadata.Pairs("x-backend-header", "header-secret")); err != nil {
		return err
	}
	stream.SetTrailer(metadata.Pairs("x-backend-trailer", "trailer-secret"))
	return stream.Send(&dispatcherpb.WatchDispatchesResponse{
		Frame: &dispatcherpb.WatchDispatchesResponse_Dispatch{Dispatch: &dispatcherpb.Dispatch{CommandId: "streamed-command"}},
	})
}

func (s *generatedActionService) ListActionGroups(
	ctx context.Context,
	_ *actionpb.ListActionGroupsRequest,
) (*actionpb.ListActionGroupsResponse, error) {
	identity, err := peertls.PeerIdentity(ctx)
	if err != nil || identity != peertls.AppURI {
		return nil, status.Error(codes.Unauthenticated, "App SVID is required")
	}
	s.clientIdentity = append(s.clientIdentity, identity)
	md, _ := metadata.FromIncomingContext(ctx)
	authorization := md.Get("authorization")
	s.authorization = append(s.authorization, strings.Join(authorization, ","))
	s.cookie = md.Get("cookie")
	s.privateHeader = md.Get("x-private-header")
	if len(authorization) != 1 || !strings.HasPrefix(authorization[0], "Bearer ") || authorization[0] == "Bearer " {
		return nil, status.Error(codes.Unauthenticated, "operator bearer is required")
	}
	if s.started != nil {
		close(s.started)
		<-ctx.Done()
		return nil, status.Error(codes.Canceled, "request ended")
	}
	return &actionpb.ListActionGroupsResponse{ActionGroups: []*actionpb.ActionGroup{{Key: "test", Title: "Test group"}}}, nil
}

func newGeneratedActionFacade(t *testing.T, service *generatedActionService) streamhttp.Upstream {
	t.Helper()
	serve := func(server *grpc.Server) {
		actionpb.RegisterActionServiceServer(server, service)
		operatoractionpb.RegisterOperatorActionServiceServer(server, &operatoractionpb.UnimplementedOperatorActionServiceServer{})
		webpushpb.RegisterWebPushServiceServer(server, &webpushpb.UnimplementedWebPushServiceServer{})
	}
	address, tls := appMTLSPeer(t, peertls.ActionsURI, serve)
	return appFacadesForTest(t, address, &appconfig.Settings{ActionsTls: tls}).ActionHTTP
}

func TestGeneratedActionFacadeUsesNativeRPCAndRequestBoundBearer(t *testing.T) {
	service := &generatedActionService{}
	upstream := newGeneratedActionFacade(t, service)
	unauthenticatedRequest := httptest.NewRequest(http.MethodGet, "/upstream/actions/v1/action-groups", nil)
	unauthenticatedRequest.SetPathValue("path", "v1/action-groups")
	unauthenticatedResponse := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(unauthenticatedResponse, unauthenticatedRequest, unauthenticatedRequest.Context(), "v1/action-groups", ""); err != nil {
		t.Fatalf("ForwardHTTP() without operator bearer = %v", err)
	}
	if unauthenticatedResponse.Code == http.StatusOK {
		t.Fatal("Action facade accepted an App SVID without the operator bearer")
	}

	request := httptest.NewRequest(http.MethodGet, "/upstream/actions/v1/action-groups", nil)
	request.SetPathValue("path", "v1/action-groups")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", "session=must-not-cross")
	request.Header.Set("X-Private-Header", "must-not-cross")
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, request.Context(), "v1/action-groups", "short-lived-action-token"); err != nil {
		t.Fatalf("ForwardHTTP() = %v", err)
	}
	if response.Code != http.StatusOK {
		t.Fatalf("generated facade status = %d: %s", response.Code, response.Body.String())
	}
	var document map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	groups, ok := document["actionGroups"].([]any)
	if !ok || len(groups) != 1 || groups[0].(map[string]any)["key"] != "test" {
		t.Fatalf("generated facade response = %#v", document)
	}
	if strings.Contains(response.Body.String(), "must-not-cross") {
		t.Fatalf("request-only headers escaped in response: %s", response.Body.String())
	}
	if len(service.authorization) != 2 || service.authorization[0] != "" || service.authorization[1] != "Bearer short-lived-action-token" ||
		len(service.clientIdentity) != 2 || service.clientIdentity[0] != peertls.AppURI || service.clientIdentity[1] != peertls.AppURI ||
		len(service.cookie) != 0 || len(service.privateHeader) != 0 {
		t.Fatalf("generated RPC metadata: authorization=%v peer=%v cookie=%v private=%v", service.authorization, service.clientIdentity, service.cookie, service.privateHeader)
	}
}

func TestGeneratedActionFacadeCancelsRPCWithOperatorRequest(t *testing.T) {
	service := &generatedActionService{started: make(chan struct{})}
	upstream := newGeneratedActionFacade(t, service)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/upstream/actions/v1/action-groups", nil).WithContext(ctx)
	request.SetPathValue("path", "v1/action-groups")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		_ = upstream.ForwardHTTP(response, request, ctx, "v1/action-groups", "short-lived-action-token")
		close(done)
	}()
	select {
	case <-service.started:
	case <-time.After(time.Second):
		t.Fatal("generated ActionService RPC did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("generated ActionService RPC did not end after request cancellation")
	}
}

func TestGeneratedConnectionFacadeUsesFederatedBearer(t *testing.T) {
	service := &generatedConnectionService{}
	address, tls := appMTLSPeer(t, peertls.MCPEdgeURI, func(server *grpc.Server) {
		connectionpb.RegisterConnectionServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{ConnectionServiceTls: tls}).ConnectionHTTP
	request := httptest.NewRequest(http.MethodGet, "/upstream/connections/v1/operator/connections", nil)
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, request.Context(), "v1/operator/connections", "connection-token"); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || len(service.authorization) != 1 || service.authorization[0] != "Bearer connection-token" ||
		len(service.clientIdentity) != 1 || service.clientIdentity[0] != peertls.AppURI {
		t.Fatalf("Connection facade status=%d authorization=%v peer=%v body=%s", response.Code, service.authorization, service.clientIdentity, response.Body.String())
	}
	client := connectTestServer(t, upstream, "connection-token")
	list := connect.NewClient[connectionpb.ListConnectionsRequest, connectionpb.ListConnectionsResponse](client.Client(), client.URL+connectionpb.ConnectionService_ListConnections_FullMethodName)
	req := connect.NewRequest(&connectionpb.ListConnectionsRequest{})
	req.Header().Set("Authorization", "Bearer browser-token")
	req.Header().Set("Cookie", "session=browser-cookie")
	if _, err := list.CallUnary(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}

func connectTestServer(t *testing.T, upstream streamhttp.Upstream, bearer string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := upstream.ForwardHTTP(w, r, r.Context(), strings.TrimPrefix(r.URL.Path, "/"), bearer); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDispatcherConnectStream(t *testing.T) {
	backend := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServer(backend, &generatedMetadataDispatcherService{})
	upstream := appFacadesForTest(t, grpcserver.Serve(t, backend), &appconfig.Settings{}).DispatcherHTTP
	server := connectTestServer(t, upstream, "")
	client := connect.NewClient[dispatcherpb.WatchDispatchesRequest, dispatcherpb.WatchDispatchesResponse](server.Client(), server.URL+dispatcherpb.SessionDispatcher_WatchDispatches_FullMethodName)
	stream, err := client.CallServerStream(t.Context(), connect.NewRequest(&dispatcherpb.WatchDispatchesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetDispatch().GetCommandId() != "streamed-command" {
		t.Fatalf("missing dispatch: %v", stream.Err())
	}
	if stream.Receive() || stream.Err() != nil {
		t.Fatalf("unexpected stream end: %v", stream.Err())
	}
	if stream.ResponseHeader().Get("X-Backend-Header") != "" || stream.ResponseTrailer().Get("X-Backend-Trailer") != "" {
		t.Fatal("forwarded private metadata")
	}
}

func (s *generatedMetadataDispatcherService) ListSessionDispatches(ctx context.Context, req *dispatcherpb.ListSessionDispatchesRequest) (*dispatcherpb.ListSessionDispatchesResponse, error) {
	peer, err := peertls.PeerIdentity(ctx)
	md, _ := metadata.FromIncomingContext(ctx)
	if err != nil || peer != peertls.AppURI || len(md.Get("authorization")) != 0 || len(md.Get("cookie")) != 0 {
		return nil, status.Error(codes.Unauthenticated, "expected only the App SVID")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, status.Error(codes.Internal, "missing unary deadline")
	}
	if req.GetSessionId() != "session-a" || req.GetPageToken() != "cursor" || req.GetLimit() != 5 {
		return nil, status.Error(codes.InvalidArgument, "unexpected page request")
	}
	return &dispatcherpb.ListSessionDispatchesResponse{NextPageToken: "next"}, nil
}

func TestDispatcherConnectSharesGatewayCredentialsAndDeadline(t *testing.T) {
	address, tls := appMTLSPeer(t, peertls.SessionDispatcherURI, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, &generatedMetadataDispatcherService{})
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{SessionDispatcherTls: tls}).DispatcherHTTP
	const procedure = dispatcherpb.SessionDispatcher_ListSessionDispatches_FullMethodName
	response := forwardConnect(t, upstream, "/upstream/dispatcher", procedure, &dispatcherpb.ListSessionDispatchesRequest{SessionId: "session-a", PageToken: "cursor", Limit: 5})
	var page dispatcherpb.ListSessionDispatchesResponse
	if err := proto.Unmarshal(response.Body.Bytes(), &page); err != nil || page.GetNextPageToken() != "next" {
		t.Fatalf("page: %v, %v", &page, err)
	}
}

func forwardConnect(t *testing.T, upstream streamhttp.Upstream, prefix, procedure string, message proto.Message) *httptest.ResponseRecorder {
	t.Helper()
	body, err := proto.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, prefix+procedure, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("Authorization", "Bearer browser-credential")
	request.Header.Set("Cookie", "session=browser-cookie")
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, request.Context(), strings.TrimPrefix(procedure, "/"), ""); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/proto" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Connect response: %d %v %s", response.Code, response.Header(), response.Body)
	}
	return response
}

func (s *generatedEnvironmentService) ListVolumes(ctx context.Context, req *environmentpb.ListVolumesRequest) (*environmentpb.ListVolumesResponse, error) {
	peer, err := peertls.PeerIdentity(ctx)
	md, _ := metadata.FromIncomingContext(ctx)
	if err != nil || peer != peertls.AppURI || len(md.Get("authorization")) != 0 || len(md.Get("cookie")) != 0 {
		return nil, status.Error(codes.Unauthenticated, "expected only the App SVID")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, status.Error(codes.Internal, "missing unary deadline")
	}
	if req.GetAfterUid() != "cursor" {
		return nil, status.Error(codes.InvalidArgument, "unexpected volume cursor")
	}
	return &environmentpb.ListVolumesResponse{NextAfterUid: "next"}, nil
}

func (s *generatedEnvironmentService) CreateVolume(_ context.Context, req *environmentpb.CreateVolumeRequest) (*environmentpb.Volume, error) {
	return &environmentpb.Volume{Request: req, ClaimUid: "pinned"}, nil
}

func TestVolumeConnectSharesGatewayCredentialsAndDeadline(t *testing.T) {
	service := &generatedEnvironmentService{}
	address, tls := appMTLSPeer(t, peertls.SandboxControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	const prefix = "/upstream/environments"
	response := forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_ListVolumes_FullMethodName, &environmentpb.ListVolumesRequest{AfterUid: "cursor"})
	var page environmentpb.ListVolumesResponse
	if err := proto.Unmarshal(response.Body.Bytes(), &page); err != nil || page.GetNextAfterUid() != "next" {
		t.Fatalf("page: %v, %v", &page, err)
	}
	req := &environmentpb.CreateVolumeRequest{Uid: "volume-a", CapacityBytes: 1 << 40, Purpose: "Workspace", StorageClass: "ssd", Layout: "DirectoryTree"}
	response = forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_CreateVolume_FullMethodName, req)
	var volume environmentpb.Volume
	if err := proto.Unmarshal(response.Body.Bytes(), &volume); err != nil || !proto.Equal(volume.GetRequest(), req) || volume.GetClaimUid() != "pinned" {
		t.Fatalf("volume: %v, %v", &volume, err)
	}
	response = forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_DeleteVolume_FullMethodName, &environmentpb.DeleteVolumeRequest{Uid: req.GetUid()})
	if service.deletedVolume != req.GetUid() || response.Body.Len() != 0 {
		t.Fatalf("deleted %q, body = %q", service.deletedVolume, response.Body)
	}
}

func TestGeneratedDispatcherFacadeBoundsUnaryButNotWatchStream(t *testing.T) {
	const unaryTimeout = 50 * time.Millisecond
	service := &generatedDispatcherService{
		unaryStarted:  make(chan struct{}),
		unaryCanceled: make(chan struct{}),
		watchStarted:  make(chan struct{}),
		watchCanceled: make(chan struct{}),
	}
	server := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServer(server, service)
	upstream := appFacadesForTest(t, grpcserver.Serve(t, server), &appconfig.Settings{SessionDispatcherRequestTimeout: durationpb.New(unaryTimeout)}).DispatcherHTTP

	unaryRequest := httptest.NewRequest(http.MethodGet, "/upstream/dispatcher/v1/dispatches/command-a", nil)
	unaryResponse := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(unaryResponse, unaryRequest, unaryRequest.Context(), "v1/dispatches/command-a", ""); err != nil {
		t.Fatal(err)
	}
	if unaryResponse.Code != http.StatusGatewayTimeout {
		t.Fatalf("unary facade status = %d, want %d: %s", unaryResponse.Code, http.StatusGatewayTimeout, unaryResponse.Body.String())
	}
	select {
	case <-service.unaryCanceled:
	case <-time.After(time.Second):
		t.Fatal("configured unary timeout did not cancel the generated RPC")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchRequest := httptest.NewRequest(http.MethodGet, "/upstream/dispatcher/v1/dispatches:watch", nil).WithContext(ctx)
	watchResponse := httptest.NewRecorder()
	watchDone := make(chan struct{})
	go func() {
		_ = upstream.ForwardHTTP(watchResponse, watchRequest, ctx, "v1/dispatches:watch", "")
		close(watchDone)
	}()
	select {
	case <-service.watchStarted:
	case <-time.After(time.Second):
		t.Fatal("server-streaming generated RPC did not start")
	}
	select {
	case <-service.watchCanceled:
		t.Fatal("unary timeout incorrectly bounded the generated stream")
	case <-time.After(3 * unaryTimeout):
	}
	cancel()
	select {
	case <-service.watchCanceled:
	case <-time.After(time.Second):
		t.Fatal("HTTP request cancellation did not cancel the generated stream")
	}
	select {
	case <-watchDone:
	case <-time.After(time.Second):
		t.Fatal("generated stream handler did not finish after request cancellation")
	}
}

func TestGeneratedDispatcherFacadeFiltersResponseHeadersAndPreservesStreaming(t *testing.T) {
	handler := newGeneratedDispatcherHandler(t, &generatedMetadataDispatcherService{}, 10*time.Second)
	rawResponse := httptest.NewRecorder()
	handler.ServeHTTP(rawResponse, httptest.NewRequest(http.MethodGet, "/v1/dispatches:watch", nil))
	if rawResponse.Header().Get("Grpc-Metadata-X-Backend-Header") != "header-secret" {
		t.Fatalf("generated handler did not expose backend metadata for the boundary test: %v", rawResponse.Header())
	}

	upstream := upstreamproxy.NewHandlerUpstream(handler)
	response := httptest.NewRecorder()
	trackedResponse := &flushCountingResponseWriter{ResponseRecorder: response}
	request := httptest.NewRequest(http.MethodGet, "/upstream/dispatcher/v1/dispatches:watch", nil)
	if err := upstream.ForwardHTTP(trackedResponse, request, request.Context(), "v1/dispatches:watch", ""); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "streamed-command") {
		t.Fatalf("generated stream response = %d %q", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := response.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", got)
	}
	if trackedResponse.flushes == 0 {
		t.Fatal("generated stream did not flush through the response wrapper")
	}
	result := response.Result()
	for _, headers := range []http.Header{result.Header, result.Trailer} {
		for name, values := range headers {
			lowerName := strings.ToLower(name)
			if strings.HasPrefix(lowerName, "grpc-metadata-") || strings.HasPrefix(lowerName, "grpc-trailer-") ||
				strings.Contains(strings.Join(values, " "), "header-secret") || strings.Contains(strings.Join(values, " "), "trailer-secret") {
				t.Fatalf("gRPC response metadata leaked as %s: %v", name, values)
			}
		}
	}
}

type flushCountingResponseWriter struct {
	*httptest.ResponseRecorder
	flushes int
}

func (w *flushCountingResponseWriter) Flush() {
	w.flushes++
	w.ResponseRecorder.Flush()
}

func newGeneratedDispatcherHandler(t *testing.T, service dispatcherpb.SessionDispatcherServer, unaryTimeout time.Duration) http.Handler {
	t.Helper()
	server := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServer(server, service)
	address := grpcserver.Serve(t, server)
	handler, err := facade.NewHandler(t.Context(), address, unaryTimeout, dispatcherpb.RegisterSessionDispatcherHandlerFromEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
