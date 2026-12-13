package workloadgrpc_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

const delegatedToken = "projected-action-audience-token"

var connectionDelegation = &delegationpb.Delegation{
	EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "agent", Uid: "identity-uid"}},
	Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{
		ConnectionId: "018f4e32-6632-7e7f-83dd-7f90ccf84f68",
		GrantId:      "018f4e32-6632-7e7f-83dd-7f90ccf84f69",
	}},
}

func TestDialDelegatedInterceptorsUseActorProofForUnaryAndStream(t *testing.T) {
	for _, svid := range []bool{false, true} {
		name := "bearer"
		if svid {
			name = "svid"
		}
		t.Run(name, func(t *testing.T) { testDelegatedActor(t, svid) })
	}
}

func testDelegatedActor(t *testing.T, svid bool) {
	var wantAuthorization []string
	var tokenPath string
	var transport *peertls.ClientTLS
	var serverOptions []grpc.ServerOption
	if svid {
		ca := peertlstesting.NewCA(t)
		creds, err := ca.Issue(t, peertls.ActionsURI).ServerCredentials(peertls.MCPEdgeURI)
		if err != nil {
			t.Fatal(err)
		}
		serverOptions = append(serverOptions, grpc.Creds(creds))
		transport = ca.IssueClientTLS(t, peertls.MCPEdgeURI, peertls.ActionsURI)
	} else {
		wantAuthorization = []string{auth.DelegatedScheme + " " + delegatedToken}
		tokenPath = filepath.Join(t.TempDir(), "action-token")
		if err := os.WriteFile(tokenPath, []byte(delegatedToken), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server := grpc.NewServer(serverOptions...)
	grpcserver.RegisterHealthProbe(server, func(ctx context.Context) error {
		method, _ := grpc.Method(ctx)
		md, _ := metadata.FromIncomingContext(ctx)
		if !slices.Equal(md.Get("authorization"), wantAuthorization) {
			t.Errorf("%s received unexpected authorization metadata", method)
		}
		values := md.Get(auth.DelegationMetadataKey)
		if len(values) != 1 {
			t.Errorf("%s delegation envelope values = %d, want one", method, len(values))
			return nil
		}
		got := new(delegationpb.Delegation)
		if err := proto.Unmarshal([]byte(values[0]), got); err != nil || !proto.Equal(got, connectionDelegation) {
			t.Errorf("%s delegation = %v, want %v (decode error %v)", method, got, connectionDelegation, err)
		}
		return nil
	})
	address := grpcserver.Serve(t, server)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	callerDeadline, _ := ctx.Deadline()
	attach := func(ctx context.Context) (context.Context, error) {
		return workloadgrpc.WithDelegation(ctx, connectionDelegation)
	}
	connection, err := workloadgrpc.DialDelegated(address, tokenPath, time.Second, transport,
		workloadgrpc.ClientInterceptors{
			Unary: func(ctx context.Context, method string, request, reply any, connection *grpc.ClientConn, invoke grpc.UnaryInvoker, options ...grpc.CallOption) error {
				if deadline, ok := ctx.Deadline(); !ok || !deadline.Before(callerDeadline) {
					t.Error("delegation interceptor did not receive the unary deadline")
				}
				delegated, err := attach(ctx)
				if err != nil {
					return err
				}
				return invoke(delegated, method, request, reply, connection, options...)
			},
			Stream: func(ctx context.Context, description *grpc.StreamDesc, connection *grpc.ClientConn, method string, start grpc.Streamer, options ...grpc.CallOption) (grpc.ClientStream, error) {
				if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(callerDeadline) {
					t.Error("delegation interceptor lost the stream caller's deadline")
				}
				delegated, err := attach(ctx)
				if err != nil {
					return nil, err
				}
				return start(delegated, description, connection, method, options...)
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	bare, err := workloadgrpc.DialDelegated(address, tokenPath, time.Second, transport, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	defer bare.Close()
	explicit, err := attach(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, rpc := range grpcserver.HealthCalls(healthpb.NewHealthClient(bare)) {
		if err := rpc.Call(explicit); err != nil {
			t.Fatalf("%s with explicit delegation: %v", rpc.Method, err)
		}
		if err := rpc.Call(ctx); err == nil {
			t.Errorf("%s without an envelope succeeded", rpc.Method)
		}
	}
	for _, rpc := range grpcserver.HealthCalls(healthpb.NewHealthClient(connection)) {
		if err := rpc.Call(ctx); err != nil {
			t.Fatalf("%s with delegation: %v", rpc.Method, err)
		}
	}
}
