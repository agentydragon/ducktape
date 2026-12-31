package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const testMethodCaller = peertls.SystemTestRuntimeProxyReaderURI

func TestDirectServiceMethodsRejectsInvalidEntries(t *testing.T) {
	const list = environmentpb.EnvironmentService_ListEnvironments_FullMethodName
	for name, tc := range map[string]struct {
		grants DirectServiceMethods
		want   string
	}{
		"unknown RPC":   {DirectServiceMethods{testMethodCaller: {"/agentplane.environments.v1.EnvironmentService/ListEnvironment"}}, "unknown EnvironmentService RPC"},
		"other service": {DirectServiceMethods{testMethodCaller: {"/grpc.health.v1.Health/Check"}}, "unknown EnvironmentService RPC"},
		"repeated RPC":  {DirectServiceMethods{testMethodCaller: {list, list}}, "repeated EnvironmentService RPC"},
		"empty list":    {DirectServiceMethods{testMethodCaller: nil}, "must list at least one RPC"},
		"unknown SVID":  {DirectServiceMethods{"spiffe://agentplane/test-unregistered": {list}}, "unsupported service SPIFFE ID"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.grants.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDirectServiceMethodsGrantsOnlyNamedRPCs(t *testing.T) {
	const watch = environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName
	methods, err := (DirectServiceMethods{testMethodCaller: {watch}}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !methods.AllowsService(watch, testMethodCaller) {
		t.Fatal("configured caller denied its streaming RPC")
	}
	if methods.AllowsService(environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName, testMethodCaller) {
		t.Fatal("configured caller gained the related streaming RPC")
	}
	if methods.AllowsService(watch, peertls.AppURI) {
		t.Fatal("caller absent from the map retained a legacy grant")
	}
}

func TestDirectServiceMethodsKeepsDelegationSeparate(t *testing.T) {
	const get = environmentpb.EnvironmentService_GetEnvironment_FullMethodName
	grants := DirectServiceMethods{
		testMethodCaller: {environmentpb.EnvironmentService_ListEnvironments_FullMethodName},
	}
	methods, err := grants.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	identity := auth.Identity{Name: "test-map-agent", UID: "test-map-agent-uid"}
	methods, err = methods.WithServiceDelegation([]string{get},
		[]auth.ServiceDelegator{{SPIFFEID: testMethodCaller}}, methodAccessIdentity{identity})
	if err != nil {
		t.Fatal(err)
	}
	server := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, methodAccessProbe{identity: identity})
	}, testMethodCaller)
	client := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(server, testMethodCaller))
	ctx := t.Context()
	if _, err := client.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{}); err != nil {
		t.Fatalf("direct listed RPC: %v", err)
	}
	if _, err := client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("direct delegated-only RPC: got %v, want permission denied", err)
	}
	delegated := grpcmethods.WithActionDelegation(t, ctx, identity)
	if _, err := client.GetEnvironment(delegated, &environmentpb.GetEnvironmentRequest{}); err != nil {
		t.Fatalf("delegated RPC: %v", err)
	}
	if _, err := client.ListEnvironments(delegated, &environmentpb.ListEnvironmentsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("direct-only RPC with delegation: got %v, want permission denied", err)
	}
}

type methodAccessIdentity struct{ auth.Identity }

func (i methodAccessIdentity) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	return i.Name, i.UID == uid, nil
}

func (i methodAccessIdentity) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return i.UID, i.Name == name, nil
}

type methodAccessProbe struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	identity auth.Identity
}

func (methodAccessProbe) ListEnvironments(ctx context.Context, _ *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	if caller, ok := admission.(auth.ServiceAdmission); !ok || caller.Caller.SPIFFEID != testMethodCaller {
		return nil, status.Error(codes.Internal, "direct admission did not carry the configured service")
	}
	return &environmentpb.ListEnvironmentsResponse{}, nil
}

func (p methodAccessProbe) GetEnvironment(ctx context.Context, _ *environmentpb.GetEnvironmentRequest) (*environmentpb.GetEnvironmentResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	if caller, ok := admission.(auth.DelegatedServiceIdentityAdmission); !ok || caller.EffectiveCaller != p.identity {
		return nil, status.Error(codes.Internal, "delegated admission did not carry the effective Identity")
	}
	return &environmentpb.GetEnvironmentResponse{}, nil
}
