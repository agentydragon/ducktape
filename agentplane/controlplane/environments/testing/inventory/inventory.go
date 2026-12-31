// Package inventory serves real Environment inventory backed by PostgreSQL, with no workload controller.
package inventory

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Start serves inventory for stopped Environment rows. An empty object client preserves the
// service's optional Pod and ServiceAccount lookups without running a Kubernetes API server.
func Start(t *testing.T, databaseURL, namespace string, identities auth.IdentityUIDReader, ca *peertlstesting.CA) (string, func(name, owner string) *identitypb.EnvironmentTarget) {
	t.Helper()
	records, err := recordstore.Open(t.Context(), databaseURL, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := records.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := records.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := fake.NewClientBuilder().WithScheme(scheme).Build()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Identities: identities,
		Records: recordstore.Records{Store: records},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := service.New(namespace, objects, identities, runtimeconfig.Catalog{}, manager, service.Options{
		Records: records, Claims: environmentclaims.Disabled(), MinimumIdleSuspendAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.DirectServiceMethods{peertls.ActionsURI: {environmentpb.EnvironmentService_ListEnvironments_FullMethodName, environmentpb.EnvironmentService_GetEnvironment_FullMethodName, environmentpb.EnvironmentService_WatchEnvironment_FullMethodName}}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithConfiguredDelegation(&delegationconfig.ServiceDelegation{
		ToolHosts: new(true), Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: new(peertls.ActionsURI)}},
	}, identities, &environmentpb.EnvironmentService_ServiceDesc)
	if err != nil {
		t.Fatal(err)
	}
	leaf := ca.Issue(t, peertls.EnvironmentControllerURI)
	tlsConfig, err := leaf.WorkloadServerTLSConfigWithServices(peertls.EnvironmentControllerURI, true)
	if err != nil {
		t.Fatal(err)
	}
	methods[discovery.Method], err = auth.Services([]string{peertls.ActionsURI, peertls.MCPEdgeURI})
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(5*time.Second), grpc.ChainUnaryInterceptor(actionstatus.Mark), grpc.Creds(credentials.NewTLS(tlsConfig)))...)
	environmentpb.RegisterEnvironmentServiceServer(server, handler)
	if err := discovery.Register(server, &environmentpb.EnvironmentService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	address := grpcserver.Serve(t, server)
	return address, func(name, owner string) *identitypb.EnvironmentTarget {
		t.Helper()
		identityUID, _, err := identities.GetIdentityUID(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		spec := recordstoretesting.NewPodSpec(t, records, namespace, identityUID)
		backend, err := environmentapi.ParseBackend(spec)
		if err != nil {
			t.Fatal(err)
		}
		box := &environmentapi.Environment{
			Namespace: namespace, Name: name,
			Spec: environmentapi.EnvironmentSpec{
				Identity: &environmentapi.IdentityRef{UID: identityUID}, Backend: backend,
				HarnessStoreUID: spec.GetHarnessStoreUid(), WorkspaceVolumeUID: spec.GetWorkspace().GetVolumeUid(),
			},
		}
		if err := records.Create(t.Context(), box); err != nil {
			t.Fatal(err)
		}
		box.Status.OperatingMode, box.Status.StopStage = environmentapi.OperatingModeSuspended, observedstate.StopStageStopped
		if err := records.WriteStatus(t.Context(), box); err != nil {
			t.Fatal(err)
		}
		return &identitypb.EnvironmentTarget{Namespace: namespace, Name: name, Uid: string(box.UID)}
	}
}
