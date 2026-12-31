package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	operatoractionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	webpushpb "github.com/agentydragon/ducktape/agentplane/action_service/api/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	connectionpb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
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
	return &environmentpb.CreateEnvironmentResponse{Name: request.GetName(), Uid: "environment-uid"}, nil
}

func (s *generatedEnvironmentService) DeleteEnvironment(ctx context.Context, request *environmentpb.DeleteEnvironmentRequest) (*environmentpb.DeleteEnvironmentResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.authorization = append(s.authorization, md.Get("authorization")...)
	s.deleted = request.GetEnvironmentUid()
	return &environmentpb.DeleteEnvironmentResponse{}, nil
}

func (s *generatedEnvironmentService) DeleteVolume(ctx context.Context, request *environmentpb.DeleteVolumeRequest) (*environmentpb.DeleteVolumeResponse, error) {
	peer, err := peertls.PeerIdentity(ctx)
	if err != nil || peer != peertls.AppURI {
		return nil, status.Error(codes.Unauthenticated, "App SVID is required")
	}
	s.deletedVolume = request.GetUid()
	return &environmentpb.DeleteVolumeResponse{}, nil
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
	address, tls := appMTLSPeer(t, peertls.EnvironmentControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	const prefix = "/upstream/environments"
	forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_CreateEnvironment_FullMethodName, &environmentpb.CreateEnvironmentRequest{Name: "created", WakeOnSend: true})
	forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName, &environmentpb.DeleteEnvironmentRequest{EnvironmentUid: "environment-uid"})
	forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName, &environmentpb.GetEnvironmentIdentityRecordRequest{EnvironmentUid: "environment-uid"})
	forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName, &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: "environment-uid", ActingIdentityUid: proto.String("actor-uid")})
	if service.created.GetName() != "created" || !service.created.GetWakeOnSend() ||
		service.deleted != "environment-uid" ||
		service.recordTarget != "environment-uid" ||
		service.identityChange.GetEnvironmentUid() != "environment-uid" || service.identityChange.GetActingIdentityUid() != "actor-uid" {
		t.Fatalf("generated facade requests: create=%+v delete=%+v record=%+v change=%+v", service.created, service.deleted, service.recordTarget, service.identityChange)
	}
	if len(service.authorization) != 0 {
		t.Fatalf("App SVID facade sent bearer authorization %v", service.authorization)
	}
}

func TestGeneratedEnvironmentFacadeReturnsRuntimeDiagnosticsEnvelopeAndErrors(t *testing.T) {
	observedAt := time.Date(2026, time.November, 16, 12, 34, 56, 0, time.UTC)
	const environmentUID = "environment-uid"
	service := &generatedEnvironmentService{diagnosticsResponse: &environmentpb.GetRuntimeDiagnosticsResponse{Diagnostics: &environmentpb.RuntimeDiagnostics{
		EnvironmentUid: environmentUID, IncarnationUid: "pod-uid", ObservedAt: timestamppb.New(observedAt),
		Status: &sessionpb.GetStatusResponse{
			EnvironmentRuntimeBootId: "boot-id",
			Processes:                []*sessionpb.HarnessProcessStatus{{ProcessId: "process-1", AssignedSessionIds: []string{"session-1"}}},
		},
	}}}
	address, tls := appMTLSPeer(t, peertls.EnvironmentControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	server := connectTestServer(t, upstream, "")
	client := connect.NewClient[environmentpb.GetRuntimeDiagnosticsRequest, environmentpb.GetRuntimeDiagnosticsResponse](server.Client(), server.URL+environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName)
	request := connect.NewRequest(&environmentpb.GetRuntimeDiagnosticsRequest{EnvironmentUid: environmentUID})
	request.Header().Set("Authorization", "Bearer browser-token")
	request.Header().Set("Cookie", "session=browser-cookie")
	response, err := client.CallUnary(t.Context(), request)
	if err != nil || !proto.Equal(response.Msg, service.diagnosticsResponse) {
		t.Fatalf("diagnostics: %v, %v", response, err)
	}
	if service.diagnosticsTarget != environmentUID {
		t.Fatalf("diagnostics target = %v", service.diagnosticsTarget)
	}
	if service.diagnosticsPeer != peertls.AppURI || len(service.diagnosticsAuth) != 0 || len(service.diagnosticsCookie) != 0 {
		t.Fatalf("diagnostics peer=%q authorization=%v cookies=%v", service.diagnosticsPeer, service.diagnosticsAuth, service.diagnosticsCookie)
	}

	service.diagnosticsError = status.Error(codes.NotFound, "environment not found")
	if _, err := client.CallUnary(t.Context(), request); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("diagnostics error: %v", err)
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
	canceled       chan struct{}
}

type generatedConnectionService struct {
	connectionpb.UnimplementedConnectionServiceServer
	authorization  []string
	clientIdentity []string
}

type generatedPushCall struct {
	method        string
	peer          string
	authorization []string
	userAgent     []string
	cookie        []string
	privateHeader []string
}

type generatedPushService struct {
	webpushpb.UnimplementedWebPushServiceServer
	calls []generatedPushCall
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

func (s *generatedPushService) capture(ctx context.Context, method string) error {
	peer, err := peertls.PeerIdentity(ctx)
	if err != nil || peer != peertls.AppURI {
		return status.Error(codes.Unauthenticated, "App SVID is required")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	s.calls = append(s.calls, generatedPushCall{
		method: method, peer: peer, authorization: md.Get("authorization"), userAgent: md.Get("x-agentplane-browser-user-agent"),
		cookie: md.Get("cookie"), privateHeader: md.Get("x-private-header"),
	})
	return nil
}

func (s *generatedPushService) CreatePushSubscription(ctx context.Context, _ *webpushpb.CreatePushSubscriptionRequest) (*webpushpb.CreatePushSubscriptionResponse, error) {
	if err := s.capture(ctx, "CreatePushSubscription"); err != nil {
		return nil, err
	}
	return &webpushpb.CreatePushSubscriptionResponse{}, nil
}

func (s *generatedPushService) ListPushSubscriptions(ctx context.Context, _ *webpushpb.ListPushSubscriptionsRequest) (*webpushpb.ListPushSubscriptionsResponse, error) {
	if err := s.capture(ctx, "ListPushSubscriptions"); err != nil {
		return nil, err
	}
	return &webpushpb.ListPushSubscriptionsResponse{}, nil
}

type generatedDispatcherService struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	authorization []string
	unaryStarted  chan struct{}
	unaryCanceled chan struct{}
	watchStarted  chan struct{}
	watchCanceled chan struct{}
	watchRefusal  codes.Code
}

type generatedMetadataDispatcherService struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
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
	if s.watchRefusal != codes.OK {
		return status.Error(s.watchRefusal, "test refusal")
	}
	if s.watchStarted != nil {
		if err := stream.Send(&dispatcherpb.WatchDispatchesResponse{Frame: &dispatcherpb.WatchDispatchesResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
			return err
		}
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
		close(s.canceled)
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

func newGeneratedPushFacade(t *testing.T, service *generatedPushService) streamhttp.Upstream {
	t.Helper()
	address, tls := appMTLSPeer(t, peertls.ActionsURI, func(server *grpc.Server) {
		webpushpb.RegisterWebPushServiceServer(server, service)
	})
	return appFacadesForTest(t, address, &appconfig.Settings{ActionsTls: tls}).ActionHTTP
}

func TestGeneratedPushFacadeForwardsUserAgentOnlyForRegistration(t *testing.T) {
	service := &generatedPushService{}
	upstream := newGeneratedPushFacade(t, service)
	server := connectTestServer(t, upstream, "short-lived-action-token")
	register := connect.NewClient[webpushpb.CreatePushSubscriptionRequest, webpushpb.CreatePushSubscriptionResponse](
		server.Client(), server.URL+webpushpb.WebPushService_CreatePushSubscription_FullMethodName,
	)
	list := connect.NewClient[webpushpb.ListPushSubscriptionsRequest, webpushpb.ListPushSubscriptionsResponse](
		server.Client(), server.URL+webpushpb.WebPushService_ListPushSubscriptions_FullMethodName,
	)

	userAgent := strings.Repeat("test-agent/", 30)
	registration := connect.NewRequest(&webpushpb.CreatePushSubscriptionRequest{Endpoint: "https://push.test/browser"})
	registration.Header().Set("User-Agent", userAgent)
	registration.Header().Set("Cookie", "session=must-not-cross")
	registration.Header().Set("X-Private-Header", "must-not-cross")
	if _, err := register.CallUnary(t.Context(), registration); err != nil {
		t.Fatalf("register with User-Agent: %v", err)
	}

	listing := connect.NewRequest(&webpushpb.ListPushSubscriptionsRequest{})
	listing.Header().Set("User-Agent", userAgent)
	listing.Header().Set("Cookie", "session=must-not-cross")
	listing.Header().Set("X-Private-Header", "must-not-cross")
	if _, err := list.CallUnary(t.Context(), listing); err != nil {
		t.Fatalf("list with User-Agent: %v", err)
	}

	invalidUserAgent := connect.NewRequest(&webpushpb.CreatePushSubscriptionRequest{Endpoint: "https://push.test/browser"})
	invalidUserAgent.Header().Set("User-Agent", "test-agent/é")
	if _, err := register.CallUnary(t.Context(), invalidUserAgent); err != nil {
		t.Fatalf("register with non-ASCII User-Agent: %v", err)
	}

	if len(service.calls) != 3 {
		t.Fatalf("backend calls = %+v, want registration, listing and registration", service.calls)
	}
	wantMethods := []string{"CreatePushSubscription", "ListPushSubscriptions", "CreatePushSubscription"}
	for i, call := range service.calls {
		if call.method != wantMethods[i] {
			t.Errorf("call %d method = %q, want %q", i, call.method, wantMethods[i])
		}
		if call.peer != peertls.AppURI || len(call.authorization) != 1 || call.authorization[0] != "Bearer short-lived-action-token" ||
			len(call.cookie) != 0 || len(call.privateHeader) != 0 {
			t.Errorf("call %d metadata: %+v; want App SVID, exchanged bearer, and no browser credentials", i, call)
		}
	}
	if got, want := service.calls[0].userAgent, []string{userAgent[:300]}; len(got) != 1 || got[0] != want[0] {
		t.Errorf("registration User-Agent metadata = %q, want truncated %q", got, want[0])
	}
	if len(service.calls[1].userAgent) != 0 {
		t.Errorf("listing User-Agent metadata = %q, want none", service.calls[1].userAgent)
	}
	if len(service.calls[2].userAgent) != 0 {
		t.Errorf("invalid registration User-Agent metadata = %q, want none", service.calls[2].userAgent)
	}
}

func TestGeneratedActionFacadeUsesNativeRPCAndRequestBoundBearer(t *testing.T) {
	service := &generatedActionService{}
	upstream := newGeneratedActionFacade(t, service)
	list := func(bearer string) *connect.Client[actionpb.ListActionGroupsRequest, actionpb.ListActionGroupsResponse] {
		server := connectTestServer(t, upstream, bearer)
		return connect.NewClient[actionpb.ListActionGroupsRequest, actionpb.ListActionGroupsResponse](server.Client(), server.URL+actionpb.ActionService_ListActionGroups_FullMethodName)
	}
	request := connect.NewRequest(&actionpb.ListActionGroupsRequest{})
	request.Header().Set("Cookie", "session=must-not-cross")
	request.Header().Set("X-Private-Header", "must-not-cross")
	if _, err := list("").CallUnary(t.Context(), request); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("without operator bearer: %v", err)
	}
	response, err := list("short-lived-action-token").CallUnary(t.Context(), request)
	if err != nil || len(response.Msg.ActionGroups) != 1 || response.Msg.ActionGroups[0].GetKey() != "test" {
		t.Fatalf("groups: %v, %v", response, err)
	}
	if len(service.authorization) != 2 || service.authorization[0] != "" || service.authorization[1] != "Bearer short-lived-action-token" ||
		len(service.clientIdentity) != 2 || service.clientIdentity[0] != peertls.AppURI || service.clientIdentity[1] != peertls.AppURI ||
		len(service.cookie) != 0 || len(service.privateHeader) != 0 {
		t.Fatalf("generated RPC metadata: authorization=%v peer=%v cookie=%v private=%v", service.authorization, service.clientIdentity, service.cookie, service.privateHeader)
	}
}

func TestGeneratedActionFacadeCancelsRPCWithOperatorRequest(t *testing.T) {
	service := &generatedActionService{started: make(chan struct{}), canceled: make(chan struct{})}
	upstream := newGeneratedActionFacade(t, service)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := connectTestServer(t, upstream, "short-lived-action-token")
	client := connect.NewClient[actionpb.ListActionGroupsRequest, actionpb.ListActionGroupsResponse](server.Client(), server.URL+actionpb.ActionService_ListActionGroups_FullMethodName)

	go func() {
		_, _ = client.CallUnary(ctx, connect.NewRequest(&actionpb.ListActionGroupsRequest{}))
	}()
	channeltest.ClosedWithin(t, time.Second, service.started, "ActionService RPC start")
	cancel()
	channeltest.ClosedWithin(t, time.Second, service.canceled, "ActionService cancellation")
}

func TestGeneratedConnectionFacadeUsesFederatedBearer(t *testing.T) {
	service := &generatedConnectionService{}
	address, tls := appMTLSPeer(t, peertls.MCPEdgeURI, func(server *grpc.Server) {
		connectionpb.RegisterConnectionServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{ConnectionServiceTls: tls}).ConnectionHTTP
	client := connectTestServer(t, upstream, "connection-token")
	list := connect.NewClient[connectionpb.ListConnectionsRequest, connectionpb.ListConnectionsResponse](client.Client(), client.URL+connectionpb.ConnectionService_ListConnections_FullMethodName)
	req := connect.NewRequest(&connectionpb.ListConnectionsRequest{})
	req.Header().Set("Authorization", "Bearer browser-token")
	req.Header().Set("Cookie", "session=browser-cookie")
	if _, err := list.CallUnary(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}

func TestDispatcherConnectStream(t *testing.T) {
	backend := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(backend, &generatedMetadataDispatcherService{})
	upstream := appFacadesForTest(t, grpcserver.Serve(t, backend), &appconfig.Settings{}).DispatcherHTTP
	server := connectTestServer(t, upstream, "")
	client := connect.NewClient[dispatcherpb.WatchDispatchesRequest, dispatcherpb.WatchDispatchesResponse](server.Client(), server.URL+dispatcherpb.SessionDispatcherService_WatchDispatches_FullMethodName)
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
	if stream.ResponseHeader().Get("Cache-Control") != "no-store" || stream.ResponseHeader().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("stream headers: %v", stream.ResponseHeader())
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

func TestDispatcherConnectUsesAppCredentialsAndDeadline(t *testing.T) {
	address, tls := appMTLSPeer(t, peertls.SessionDispatcherURI, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, &generatedMetadataDispatcherService{})
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{SessionDispatcherTls: tls}).DispatcherHTTP
	const procedure = dispatcherpb.SessionDispatcherService_ListSessionDispatches_FullMethodName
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
	if err := upstream[procedure].Forward(response, request, request.Context(), ""); err != nil {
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

func (s *generatedEnvironmentService) CreateVolume(_ context.Context, req *environmentpb.CreateVolumeRequest) (*environmentpb.CreateVolumeResponse, error) {
	return &environmentpb.CreateVolumeResponse{Volume: &environmentpb.Volume{
		Uid: req.Uid, Purpose: req.Purpose, Layout: req.Layout, CapacityBytes: req.CapacityBytes,
		PoolUid: req.PoolUid, Backing: &environmentpb.Volume_Kubernetes{Kubernetes: &environmentpb.KubernetesVolumeBacking{ClaimUid: "pinned"}},
	}}, nil
}

func TestVolumeConnectUsesAppCredentialsAndDeadline(t *testing.T) {
	service := &generatedEnvironmentService{}
	address, tls := appMTLSPeer(t, peertls.EnvironmentControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EnvironmentService: &appconfig.EnvironmentServicePeer{Target: proto.String(address), RequestTimeout: durationpb.New(10 * time.Second), Tls: tls}}).EnvironmentHTTP
	const prefix = "/upstream/environments"
	response := forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_ListVolumes_FullMethodName, &environmentpb.ListVolumesRequest{AfterUid: "cursor"})
	var page environmentpb.ListVolumesResponse
	if err := proto.Unmarshal(response.Body.Bytes(), &page); err != nil || page.GetNextAfterUid() != "next" {
		t.Fatalf("page: %v, %v", &page, err)
	}
	req := &environmentpb.CreateVolumeRequest{
		Uid: "volume-a", CapacityBytes: 1 << 40,
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		PoolUid: "pool-a",
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
	}
	response = forwardConnect(t, upstream, prefix, environmentpb.EnvironmentService_CreateVolume_FullMethodName, req)
	var created environmentpb.CreateVolumeResponse
	want := &environmentpb.Volume{
		Uid: "volume-a", CapacityBytes: 1 << 40,
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		PoolUid: "pool-a",
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		Backing: &environmentpb.Volume_Kubernetes{Kubernetes: &environmentpb.KubernetesVolumeBacking{ClaimUid: "pinned"}},
	}
	if err := proto.Unmarshal(response.Body.Bytes(), &created); err != nil || !proto.Equal(created.GetVolume(), want) {
		t.Fatalf("volume: %v, %v", &created, err)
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
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	upstream := appFacadesForTest(t, grpcserver.Serve(t, server), &appconfig.Settings{SessionDispatcherRequestTimeout: durationpb.New(unaryTimeout)}).DispatcherHTTP

	proxy := connectTestServer(t, upstream, "")
	get := connect.NewClient[dispatcherpb.GetDispatchRequest, dispatcherpb.GetDispatchResponse](proxy.Client(), proxy.URL+dispatcherpb.SessionDispatcherService_GetDispatch_FullMethodName)
	if _, err := get.CallUnary(t.Context(), connect.NewRequest(&dispatcherpb.GetDispatchRequest{CommandId: "command-a"})); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("unary deadline: %v", err)
	}
	channeltest.ClosedWithin(t, time.Second, service.unaryCanceled, "unary timeout cancellation")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watch := connect.NewClient[dispatcherpb.WatchDispatchesRequest, dispatcherpb.WatchDispatchesResponse](proxy.Client(), proxy.URL+dispatcherpb.SessionDispatcherService_WatchDispatches_FullMethodName)
	watchDone := make(chan struct{})
	caughtUp := make(chan struct{})
	go func() {
		if stream, err := watch.CallServerStream(ctx, connect.NewRequest(&dispatcherpb.WatchDispatchesRequest{})); err == nil {
			defer stream.Close()
			if stream.Receive() && stream.Msg().GetCaughtUp() != nil {
				close(caughtUp)
			}
			stream.Receive()
		}
		close(watchDone)
	}()
	channeltest.ClosedWithin(t, time.Second, service.watchStarted, "generated stream start")
	// The facade flushes each frame while the upstream waits for its next write.
	channeltest.ClosedWithin(t, time.Second, caughtUp, "caught_up before the next upstream write")
	select {
	case <-service.watchCanceled:
		t.Fatal("unary timeout incorrectly bounded the generated stream")
	case <-time.After(3 * unaryTimeout):
	}
	cancel()
	channeltest.ClosedWithin(t, time.Second, service.watchCanceled, "generated stream cancellation")
	channeltest.ClosedWithin(t, time.Second, watchDone, "stream handler completion after cancellation")
}

// An upstream refusal ends the browser's watch with the same code.
func TestGeneratedDispatcherWatchRefusalKeepsItsCode(t *testing.T) {
	for _, code := range []codes.Code{codes.Unauthenticated, codes.OutOfRange} {
		t.Run(code.String(), func(t *testing.T) {
			server := grpc.NewServer()
			dispatcherpb.RegisterSessionDispatcherServiceServer(server, &generatedDispatcherService{watchRefusal: code})
			proxy := connectTestServer(t, appFacadesForTest(t, grpcserver.Serve(t, server), &appconfig.Settings{}).DispatcherHTTP, "")
			watch := connect.NewClient[dispatcherpb.WatchDispatchesRequest, dispatcherpb.WatchDispatchesResponse](proxy.Client(), proxy.URL+dispatcherpb.SessionDispatcherService_WatchDispatches_FullMethodName)
			stream, err := watch.CallServerStream(t.Context(), connect.NewRequest(&dispatcherpb.WatchDispatchesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			if stream.Receive() || connect.CodeOf(stream.Err()) != connect.Code(code) {
				t.Fatalf("watch: %v, %v; want %v", stream.Msg(), stream.Err(), code)
			}
		})
	}
}
