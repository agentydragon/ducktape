package service

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type diagnosticRuntime struct {
	t      *testing.T
	target *identitypb.EnvironmentTarget
	calls  int
	read   func() (*sessionpb.GetStatusResponse, error)
}

func (r *diagnosticRuntime) RuntimeStatus(_ context.Context, target *identitypb.EnvironmentTarget, incarnation string) (*sessionpb.GetStatusResponse, error) {
	r.t.Helper()
	r.calls++
	if !proto.Equal(target, r.target) || incarnation != "pod-uid" {
		r.t.Fatalf("diagnostic fence = %v, %q", target, incarnation)
	}
	return r.read()
}

func TestRuntimeDiagnosticsReadersAndIncarnation(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "pod", UID: "pod-uid"}
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	owner := configureDelegatedIdentity(t, policy, objects, environmentName, delegatedIdentityName)
	stranger := policy.CreateIdentityAndWait(t, "unrelated-agent")
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	snapshot := &sessionpb.GetStatusResponse{EnvironmentRuntimeBootId: "boot-id", Processes: []*sessionpb.HarnessProcessStatus{{ProcessId: "process-1", AssignedSessionIds: []string{"session-a"}}}}
	runtime := &diagnosticRuntime{t: t, target: target, read: func() (*sessionpb.GetStatusResponse, error) { return snapshot, nil }}
	rpc := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(), RuntimeDiagnostics: runtime,
	})
	// A manager that is not a reader gets no diagnostics.
	methods, err := DirectServiceMethods{
		peertls.AppURI: {
			environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
			environmentpb.EnvironmentService_WatchRuntimeDiagnostics_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName,
			environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName,
		},
		peertls.RuntimeProxyURI: {environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	connection := serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, rpc) })
	rpcClient := environmentpb.NewEnvironmentServiceClient(connection)
	request := &environmentpb.GetRuntimeDiagnosticsRequest{EnvironmentUid: target.GetUid()}
	start := time.Now()
	gotResponse, err := rpcClient.GetRuntimeDiagnostics(serviceContext(t, peertls.AppURI), request)
	got := gotResponse.GetDiagnostics()
	if err != nil || got.GetEnvironmentUid() != target.GetUid() || got.GetIncarnationUid() != "pod-uid" || !proto.Equal(got.GetStatus(), snapshot) || got.GetObservedAt().AsTime().Before(start) {
		t.Fatalf("diagnostics = %v, %v", got, err)
	}
	for _, peer := range []string{peertls.GitHubObserverURI, peertls.ActionsURI, peertls.RuntimeProxyURI, ""} {
		ctx := grpcmethods.Caller(t.Context(), peer)
		if _, err := rpcClient.GetRuntimeDiagnostics(ctx, request); status.Code(err) != codes.PermissionDenied && status.Code(err) != codes.Unauthenticated {
			t.Fatalf("peer %q diagnostics = %v", peer, err)
		}
	}
	bearer := metadata.AppendToOutgoingContext(serviceContext(t, peertls.AppURI), "authorization", "Bearer retired")
	if _, err := rpcClient.GetRuntimeDiagnostics(bearer, request); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("App plus bearer = %v", err)
	}
	delegated := delegatedServiceContext(t, peertls.AppURI, auth.Identity{Name: "owner", UID: "owner-uid"})
	if _, err := rpcClient.GetRuntimeDiagnostics(delegated, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated App diagnostics = %v", err)
	}
	if runtime.calls != 1 {
		t.Fatalf("unauthorized calls reached Runtime: %d", runtime.calls)
	}
	// An Identity reads the diagnostics of an Environment it can read, and only those.
	if got, err := rpcClient.GetRuntimeDiagnostics(delegatedServiceContext(t, peertls.ActionsURI, owner), request); err != nil || !proto.Equal(got.GetDiagnostics().GetStatus(), snapshot) {
		t.Fatalf("owner diagnostics = %v, %v", got, err)
	}
	if _, err := rpcClient.GetRuntimeDiagnostics(delegatedServiceContext(t, peertls.ActionsURI, stranger), request); status.Code(err) != codes.NotFound {
		t.Fatalf("unrelated Identity diagnostics = %v, want NotFound", err)
	}
	if runtime.calls != 2 {
		t.Fatalf("Runtime reads = %d, want only the owner's", runtime.calls)
	}
	ctxWatch, cancel := context.WithTimeout(serviceContext(t, peertls.AppURI), 15*time.Second)
	defer cancel()
	watch, err := rpcClient.WatchRuntimeDiagnostics(ctxWatch, &environmentpb.WatchRuntimeDiagnosticsRequest{EnvironmentUid: request.GetEnvironmentUid()})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil || first.GetDiagnostics().GetStatus().GetEnvironmentRuntimeBootId() != "boot-id" {
		t.Fatalf("initial diagnostics: %v %v", first, err)
	}
	second, err := watch.Recv()
	if err != nil || !second.GetDiagnostics().GetObservedAt().AsTime().After(first.GetDiagnostics().GetObservedAt().AsTime()) {
		t.Fatalf("second observation: %v %v", second, err)
	}
	cancel()
	for _, test := range []struct {
		target *identitypb.EnvironmentTarget
		code   codes.Code
	}{
		{nil, codes.InvalidArgument},
		{&identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName}, codes.InvalidArgument},
		{&identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: "00000000-0000-4000-8000-000000000099"}, codes.NotFound},
	} {
		if _, err := rpcClient.GetRuntimeDiagnostics(serviceContext(t, peertls.AppURI), &environmentpb.GetRuntimeDiagnosticsRequest{EnvironmentUid: test.target.GetUid()}); status.Code(err) != test.code {
			t.Fatalf("target %v = %v", test.target, err)
		}
	}
	runtime.read = func() (*sessionpb.GetStatusResponse, error) {
		return nil, status.Error(codes.Unavailable, "offline")
	}
	if _, err := rpcClient.GetRuntimeDiagnostics(serviceContext(t, peertls.AppURI), request); status.Code(err) != codes.Unavailable {
		t.Fatalf("offline Runtime = %v", err)
	}
	runtime.read = func() (*sessionpb.GetStatusResponse, error) {
		current := objects.environment(t, environment.Name)
		current.Status.Incarnation.UID = "replaced-pod"
		objects.record(t, current)
		return snapshot, nil
	}
	if _, err := rpcClient.GetRuntimeDiagnostics(serviceContext(t, peertls.AppURI), request); status.Code(err) != codes.Aborted {
		t.Fatalf("replacement during read = %v", err)
	}
}

func TestRuntimeDiagnosticsUnavailableDoesNotResume(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Running = false
	environment.Status.OperatingMode = environmentapi.OperatingModeSuspended
	objects := readerWithEnvironments(t, environment)
	rpc := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{Claims: environmentclaims.Disabled()})
	methods, err := DirectServiceMethods{
		peertls.AppURI: {
			environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
			environmentpb.EnvironmentService_WatchRuntimeDiagnostics_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName,
			environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName,
		},
		peertls.RuntimeProxyURI: {environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	rpcClient := environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, rpc) }))
	if _, err := rpcClient.GetRuntimeDiagnostics(serviceContext(t, peertls.AppURI), &environmentpb.GetRuntimeDiagnosticsRequest{EnvironmentUid: environmentUID}); status.Code(err) != codes.Unavailable {
		t.Fatalf("no Runtime = %v", err)
	}
	if objects.environment(t, environment.Name).Spec.Running {
		t.Fatal("diagnostics resumed the environment")
	}
}
