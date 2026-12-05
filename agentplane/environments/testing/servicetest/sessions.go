package servicetest

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Sessions serves production EnvironmentService handlers over TLS to the exact Sessions service SVID with the roles
// deployment grants the Session Dispatcher: service reader and wake executor. Identities resolve through policy, the
// PolicyService of namespace; wakeServiceCallers are the services whose automatic wake Environments accepts.
func Sessions(t *testing.T, namespace string, objects client.WithWatch, policy *policyservicetesting.Fixture, records Records, wakeServiceCallers []string) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Records: records.writes(objects), Identities: identities, WakeServiceCallers: wakeServiceCallers,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := environmentservice.New(namespace, objects, identities, runtimeconfig.Catalog{}, manager, environmentservice.Options{
		Claims:               sandboxclaims.Disabled(),
		Records:              records.store,
		AuthoritativeRecords: true,
		ServiceReaders:       sets.New(peertls.SessionsURI),
		WakeExecutors:        sets.New(peertls.SessionsURI),
	})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := environmentservice.WithServiceCallers(environmentservice.Methods(nil), []string{peertls.SessionsURI}, nil, nil, nil, []string{peertls.SessionsURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.SessionsURI)
	return environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.SessionsURI))
}
