package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// The test server hosts the RPCs a case exercises. Start the Connect handlers through the same wiring as Run.
func appFacadesForTest(t *testing.T, address string, s *appconfig.Settings) streamhttp.Dependencies {
	t.Helper()
	origin := proto.String("http://" + address)
	s.ActionFederation = &appconfig.ActionFederation{ServiceUrl: origin}
	s.ConnectionServiceUrl = origin
	s.EgressAdminUrl = origin
	s.SessionDispatcherTarget = proto.String(address)
	s.PolicyServiceTarget = proto.String(address)
	s.HistoryServiceTarget = proto.String(address)
	if s.EnvironmentService == nil {
		s.EnvironmentService = &appconfig.EnvironmentServicePeer{Target: proto.String(address)}
	}
	// The required request timeouts a case leaves unset take staging's values.
	for timeout, value := range map[**durationpb.Duration]time.Duration{
		&s.SessionDispatcherRequestTimeout: 20 * time.Second, &s.HistoryServiceRequestTimeout: 20 * time.Second,
		&s.EgressAdminRequestTimeout: 5 * time.Second,
	} {
		if *timeout == nil {
			*timeout = durationpb.New(value)
		}
	}
	var streams streamhttp.Dependencies
	if err := configureFacades(t.Context(), settings.Config{Settings: s}, &streams); err != nil {
		t.Fatal(err)
	}
	return streams
}

func appMTLSPeer(t *testing.T, serverURI string, serve func(*grpc.Server)) (string, *peertlsconfig.ClientTLS) {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	serverCredentials, err := ca.Issue(t, serverURI).ServerCredentials(peertls.AppURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(serverCredentials))
	serve(server)
	address := grpcserver.Serve(t, server)
	return address, peertlstesting.ClientTLSConfig(ca.IssueClientTLS(t, peertls.AppURI, serverURI))
}

func connectTestServer(t *testing.T, upstream streamhttp.Upstream, bearer string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		procedure, ok := upstream[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := procedure.Forward(w, r, r.Context(), bearer); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestEnvironmentFacadeUsesExplicitBrowserAccessOptions(t *testing.T) {
	upstream, err := newFacade(t.Context(), "127.0.0.1:1", 0, nil, &environmentpb.EnvironmentService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		environmentpb.EnvironmentService_CreateEnvironment_FullMethodName:                 false,
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName:                  false,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName:                 false,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName:                    false,
		environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName:              false,
		environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName:             false,
		environmentpb.EnvironmentService_WatchRuntimeDiagnostics_FullMethodName:           false,
		environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName:         true,
		environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName: true,
		environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName:      false,
		environmentpb.EnvironmentService_WatchEnvironmentIdentityRecord_FullMethodName:    false,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName:                  false,
		environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName:           false,
		environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName:                 false,
		environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName:                false,
		environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName:                 false,
		environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName:          false,
		environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName:         false,
		environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName:            false,
		environmentpb.EnvironmentService_CreateVolume_FullMethodName:                      true,
		environmentpb.EnvironmentService_GetVolume_FullMethodName:                         true,
		environmentpb.EnvironmentService_ListVolumes_FullMethodName:                       true,
		environmentpb.EnvironmentService_ListStoragePools_FullMethodName:                  true,
		environmentpb.EnvironmentService_WatchVolumes_FullMethodName:                      true,
		environmentpb.EnvironmentService_DeleteVolume_FullMethodName:                      true,
	}
	if len(upstream) != len(want) {
		t.Fatalf("browser procedures = %d, want %d", len(upstream), len(want))
	}
	for procedure, operatorOnly := range want {
		got, ok := upstream[procedure]
		if !ok || got.OperatorOnly != operatorOnly || got.Forward == nil {
			t.Errorf("procedure %s = %+v, present=%t; want operatorOnly=%t", procedure, got, ok, operatorOnly)
		}
	}
	if _, ok := upstream[environmentpb.EnvironmentService_WakeEnvironment_FullMethodName]; ok {
		t.Fatal("native-only WakeEnvironment is exposed without a browser access option")
	}
}
