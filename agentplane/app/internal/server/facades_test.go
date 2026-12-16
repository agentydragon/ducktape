package server

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"google.golang.org/protobuf/proto"
)

// The test server hosts the RPCs a case exercises. Start the gateways through the same wiring as Run.
func appFacadesForTest(t *testing.T, address string, s *appconfig.Settings) streamhttp.Dependencies {
	t.Helper()
	origin := proto.String("http://" + address)
	s.ActionFederation = &appconfig.ActionFederation{ServiceUrl: origin}
	s.ConnectionServiceUrl = origin
	s.NotificationsUrl = origin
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
