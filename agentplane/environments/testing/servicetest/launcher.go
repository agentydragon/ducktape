// Package servicetest composes production EnvironmentService handlers for consumer tests.
package servicetest

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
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

// Launcher serves production launch and inventory read handlers over TLS to the exact Actions service SVID, as
// orchestration_v1's deployment grants them, resolving Identities through policy, the PolicyService of namespace.
// policy's Sandbox checks read these Environments, as the Policy Controller's do.
func Launcher(t *testing.T, namespace string, objects client.WithWatch, policy *policyservicetesting.Fixture, records Records) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Records: records.writes(objects), Identities: identities,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := environmentservice.New(namespace, objects, identities, runtimeconfig.Catalog{}, manager, environmentservice.Options{
		Claims:               sandboxclaims.Disabled(),
		Records:              records.store,
		AuthoritativeRecords: true,
		ServiceReaders:       sets.New(peertls.ActionsURI, peertls.PolicyControllerURI),
		ServiceLaunchers:     sets.New(peertls.ActionsURI),
	})
	if err != nil {
		t.Fatal(err)
	}
	actions := []string{peertls.ActionsURI}
	readers := []string{peertls.ActionsURI, peertls.PolicyControllerURI}
	methods, err := environmentservice.WithServiceCallers(environmentservice.Methods(nil), readers, nil, actions, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, readers...)
	policy.ReadEnvironmentsFrom(environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.PolicyControllerURI)))
	return environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.ActionsURI))
}
