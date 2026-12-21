package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	sessionhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/sessions"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestSystemStatusUsesConnectionServiceAppSVID(t *testing.T) {
	plainServer := grpc.NewServer()
	plainHealth := health.NewServer()
	plainHealth.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(plainServer, plainHealth)
	plainTarget := grpcserver.Serve(t, plainServer)

	ca := peertlstesting.NewCA(t)
	connectionServerCertificate := ca.Issue(t, peertls.MCPEdgeURI)
	serverCredentials, err := connectionServerCertificate.ServerCredentials(peertls.AppURI)
	if err != nil {
		t.Fatal(err)
	}
	connectionServer := grpc.NewServer(grpc.Creds(serverCredentials))
	connectionHealth := health.NewServer()
	connectionHealth.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(connectionServer, connectionHealth)
	connectionTarget := grpcserver.Serve(t, connectionServer)

	plain := proto.String("http://" + plainTarget)
	config := settings.Config{Settings: &appconfig.Settings{
		SystemStatusTimeout:  durationpb.New(5 * time.Second),
		EnvironmentService:   &appconfig.EnvironmentServicePeer{Target: proto.String(plainTarget)},
		HistoryServiceTarget: proto.String(plainTarget),
		ActionFederation:     &appconfig.ActionFederation{ServiceUrl: plain},
		ConnectionServiceUrl: proto.String("http://" + connectionTarget),
		ConnectionServiceTls: peertlstesting.ClientTLSConfig(ca.IssueClientTLS(t, peertls.AppURI, peertls.MCPEdgeURI)),
		EgressAdminUrl:       plain,
	}}
	checker, connections, err := newSystemStatus(config, &http.Client{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeConnections(connections) })

	want := map[string]bool{"Connection Service": true, "Environments": true}
	for _, result := range checker.CheckAll(t.Context()) {
		if !want[result.Name] {
			continue
		}
		if result.State != "ok" {
			t.Errorf("%s health = %+v", result.Name, result)
		}
		delete(want, result.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing health probes: %v", want)
	}
}

func TestHTTPServerHealthAndReadiness(t *testing.T) {
	server := newHTTPServer(nil)
	handler := server.Handler(nil)

	for _, path := range []string{"/healthz", "/readyz"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusNoContent {
			t.Fatalf("GET %s status = %d, want 204", path, recorder.Code)
		}
	}

	server.BeginDrain()
	select {
	case <-server.DrainDone():
	default:
		t.Fatal("server drain signal did not close when drain began")
	}
	server.BeginDrain() // Repeated signal handling must remain safe.
	if server.Ready() {
		t.Fatal("server reports ready after drain began")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz while draining status = %d, want 503", recorder.Code)
	}
}

func TestUnmatchedAndAuthenticatedRoutes(t *testing.T) {
	server := newHTTPServer(nil)
	(&sessionhttp.Handler{}).RegisterRoutes(server)
	streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{})
	server.RegisterRawRoute("/threads/{thread_id}/sync/{rest...}", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("non-UUID sync route reached its handler")
	}), false)
	handler := server.Handler(nil)
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/threads/form/sync/v1/shape"},
		{http.MethodGet, "/upstream/dispatcher/v1/sessions/example/subscriptions:watch"},
		{http.MethodPost, "/environment-uids/uid/sessions"},
		{http.MethodGet, "/upstream/notifications/v1/sessions/example/subscriptions:watch"},
		{http.MethodGet, "/upstream/notifications/v1/providerSubscriptions:watch"},
		// uuid.Parse accepts this compact spelling; route converters do not.
		{http.MethodGet, "/threads/9b6d568a225343d7a7d4190e98359594/sync/v1/shape"},
		{http.MethodGet, "/threads/urn:uuid:9b6d568a-2253-43d7-a7d4-190e98359594/sync/v1/shape"},
	} {
		t.Run(request.method+" "+request.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(request.method, request.path, nil))
			if response.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want 404; body: %s", request.method, request.path, response.Code, response.Body.String())
			}
		})
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/upstream/app"+apppb.AppService_CreateSession_FullMethodName, nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("CreateSession status = %d, want authentication boundary", response.Code)
	}
}
