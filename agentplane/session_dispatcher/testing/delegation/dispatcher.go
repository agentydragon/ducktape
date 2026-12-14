// Package delegation starts a real Session Dispatcher handler and store for Action integration tests.
package delegation

import (
	"context"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"k8s.io/apimachinery/pkg/util/sets"
)

// Start serves Session creation and lookup, without a delivery worker. The caller supplies the
// Environment inventory used for admission.
func Start(t *testing.T, databaseURL string, identities auth.IdentityUIDReader, ca *peertlstesting.CA, sandboxes dispatcher.SandboxReader) string {
	t.Helper()
	if err := migrate.Run(t.Context(), databaseURL, migrations.Up); err != nil {
		t.Fatal(err)
	}
	handler := dispatcher.NewService(postgres.Open(t, databaseURL), 10)
	handler.DispatcherServices = sets.New(peertls.AppURI)
	handler.Sandboxes = sandboxes
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{
		dispatcherpb.SessionDispatcher_CreateSession_FullMethodName: rule,
		dispatcherpb.SessionDispatcher_GetSession_FullMethodName:    rule,
	}
	methods, err = methods.WithServiceDelegation(
		[]string{dispatcherpb.SessionDispatcher_CreateSession_FullMethodName},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities,
	)
	if err != nil {
		t.Fatal(err)
	}
	leaf := ca.Issue(t, peertls.SessionDispatcherURI)
	tlsConfig, err := leaf.WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(5*time.Second), grpc.Creds(credentials.NewTLS(tlsConfig)))...)
	dispatcherpb.RegisterSessionDispatcherServer(server, handler)
	return grpcserver.Serve(t, server)
}

// Inventory adapts one known Environment returned by the fixture's real inventory service.
type Inventory struct {
	Client   environmentpb.EnvironmentServiceClient
	Target   *identitypb.EnvironmentTarget
	Identity *identitypb.Identity
}

func (i Inventory) GetSandbox(ctx context.Context, name string) (dispatcher.SandboxSnapshot, bool, error) {
	if name != i.Target.Name {
		return dispatcher.SandboxSnapshot{}, false, nil
	}
	record, err := i.Client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: i.Target.GetUid()}})
	if err != nil {
		return dispatcher.SandboxSnapshot{}, false, err
	}
	target := record.GetTarget()
	return dispatcher.SandboxSnapshot{Name: target.GetName(), Namespace: target.GetNamespace(), UID: target.GetUid()}, true, nil
}

func (i Inventory) GetExecutionIdentity(ctx context.Context, sandbox dispatcher.SandboxSnapshot) (*identitypb.Identity, bool, error) {
	if sandbox.UID != i.Target.Uid || sandbox.Name != i.Target.Name || sandbox.Namespace != i.Target.Namespace {
		return nil, false, nil
	}
	record, err := i.Client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: i.Target.GetUid()}})
	if err != nil {
		return nil, false, err
	}
	return i.Identity, record.GetIdentityName() == i.Identity.GetName() && record.GetIdentityUid() == i.Identity.GetUid(), nil
}
