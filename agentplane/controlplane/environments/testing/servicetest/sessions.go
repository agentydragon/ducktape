package servicetest

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ControlPlane exposes the same Environment handlers over the embedded Sessions
// capability and the external listener, backed by the same records and policy.
type ControlPlane struct {
	Sessions environmentservice.Sessions
	App      environmentpb.EnvironmentServiceClient
	Remote   environmentpb.EnvironmentServiceClient
}

func NewControlPlane(t *testing.T, namespace string, objects client.WithWatch, policy *policyservicetesting.Fixture, records Records, wakeServiceCallers []string) ControlPlane {
	t.Helper()
	identities := policy.View()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Records: records.writes(), Identities: identities, WakeServiceCallers: wakeServiceCallers,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := environmentservice.New(namespace, objects, identities, runtimeconfig.Catalog{}, manager, environmentservice.Options{
		Claims:                  environmentclaims.Disabled(),
		Records:                 records.store,
		MinimumIdleSuspendAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := environmentservice.DirectServiceMethods{peertls.SessionsURI: {
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_WakeEnvironment_FullMethodName,
	}}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.SessionsURI, peertls.AppURI)
	return ControlPlane{
		Sessions: environmentservice.NewSessions(service, methods, 5*time.Second),
		App:      environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI)),
		Remote:   environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.SessionsURI)),
	}
}
