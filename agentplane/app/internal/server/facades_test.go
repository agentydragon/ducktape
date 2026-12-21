package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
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
		forward, ok := upstream[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := forward(w, r, r.Context(), bearer); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}
