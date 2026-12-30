// Package delegation starts a real Session Dispatcher handler and store for Action integration tests.
package delegation

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"k8s.io/apimachinery/pkg/util/sets"
)

// Start serves Session creation and lookup, without a delivery worker. The caller supplies the
// Environment inventory used for admission.
func Start(t *testing.T, databaseURL string, identities *identitycache.Cache, ca *peertlstesting.CA, environments dispatcher.EnvironmentSnapshotReader) string {
	t.Helper()
	if err := migrate.Run(t.Context(), databaseURL, migrations.Up); err != nil {
		t.Fatal(err)
	}
	handler := dispatcher.NewIsolatedServiceForTest(postgres.Open(t, databaseURL), 10, identities.LookupUID)
	handler.DispatcherServices = sets.New(peertls.AppURI)
	handler.Environments = environments
	handler.EnvironmentRules = access.NewIndex()
	handler.PolicyReady = func() error { return nil }
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{
		dispatcherpb.SessionDispatcherService_CreateSession_FullMethodName: rule,
		dispatcherpb.SessionDispatcherService_GetSession_FullMethodName:    rule,
	}
	delegatedOnly, err := auth.Services(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range auth.ActionMethods(&dispatcherpb.SessionDispatcherService_ServiceDesc) {
		if _, ok := methods[method]; !ok {
			methods[method] = delegatedOnly
		}
	}
	methods, err = methods.WithConfiguredDelegation(&delegationconfig.ServiceDelegation{
		DirectTools: new(true), Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: new(peertls.ActionsURI)}},
	}, identities, &dispatcherpb.SessionDispatcherService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	leaf := ca.Issue(t, peertls.SessionDispatcherURI)
	tlsConfig, err := leaf.WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	methods[discovery.Method], err = auth.Services([]string{peertls.ActionsURI, peertls.MCPEdgeURI})
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(5*time.Second), grpc.Creds(credentials.NewTLS(tlsConfig)), grpc.ChainUnaryInterceptor(actionstatus.Mark))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, handler)
	// The external Actions fixture also uses this endpoint for History discovery.
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc, &historypb.HistoryService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	return grpcserver.Serve(t, server)
}

// Inventory adapts one known Environment returned by the fixture's real inventory service.
type Inventory struct {
	Client   environmentpb.EnvironmentServiceClient
	Target   *identitypb.EnvironmentTarget
	Identity *identitypb.Identity
}

func (i Inventory) GetEnvironmentSnapshot(ctx context.Context, uid string) (dispatcher.EnvironmentSnapshot, bool, error) {
	if uid != i.Target.Uid {
		return dispatcher.EnvironmentSnapshot{}, false, nil
	}
	return i.GetEnvironmentByUID(ctx, i.Target.Uid)
}

func (i Inventory) GetEnvironmentByUID(ctx context.Context, uid string) (dispatcher.EnvironmentSnapshot, bool, error) {
	if uid != i.Target.Uid {
		return dispatcher.EnvironmentSnapshot{}, false, nil
	}
	response, err := i.Client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: uid})
	if err != nil {
		return dispatcher.EnvironmentSnapshot{}, false, err
	}
	record := response.GetEnvironment()
	return dispatcher.EnvironmentSnapshot{Name: record.GetName(), UID: record.GetUid()}, true, nil
}

func (i Inventory) GetEnvironment(ctx context.Context, environment dispatcher.EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	if environment.UID != i.Target.Uid || environment.Name != i.Target.Name {
		return nil, false, nil
	}
	response, err := i.Client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: i.Target.GetUid()})
	if err != nil {
		return nil, false, err
	}
	return response.GetEnvironment(), true, nil
}

func (i Inventory) GetExecutionIdentity(ctx context.Context, environment dispatcher.EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	record, found, err := i.GetEnvironment(ctx, environment)
	if err != nil || !found {
		return nil, false, err
	}
	return i.Identity, record.GetIdentityUid() == i.Identity.GetUid(), nil
}
