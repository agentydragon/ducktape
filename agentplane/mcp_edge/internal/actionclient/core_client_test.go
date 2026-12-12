package actionclient_test

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/actionclient"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	testConnectionID = "018f4e32-6632-7e7f-83dd-7f90ccf84f68"
	testGrantID      = "018f4e32-6632-7e7f-83dd-7f90ccf84f69"
	projectedToken   = "projected-action-audience-token"
)

var (
	testIdentity = auth.Identity{Name: "mcp-subject", UID: "uid-mcp-subject"}
	testGrant    = connections.ResolvedGrant{
		ConnectionID: uuid.MustParse(testConnectionID), GrantID: uuid.MustParse(testGrantID), Identity: testIdentity,
	}
)

type watchActionServer struct {
	pb.UnimplementedActionServiceServer
	started chan metadata.MD
}

func (s *watchActionServer) WatchActionRequest(_ *pb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[pb.WatchActionRequestResponse]) error {
	md, _ := metadata.FromIncomingContext(stream.Context())
	s.started <- md
	if err := stream.Send(&pb.WatchActionRequestResponse{}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func dialActions(t *testing.T, resolve actionclient.GrantResolver, useSVID bool) (pb.ActionServiceClient, <-chan metadata.MD) {
	t.Helper()
	var options []grpc.ServerOption
	var transport *peertls.ClientTLS
	var tokenPath string
	if useSVID {
		ca := peertlstesting.NewCA(t)
		clientCertificate := ca.IssueWithUsage(t, peertls.MCPEdgeURI, x509.ExtKeyUsageClientAuth)
		serverCertificate := ca.IssueWithUsage(t, peertls.ActionsURI, x509.ExtKeyUsageServerAuth)
		serverCredentials, err := serverCertificate.ServerCredentials(peertls.MCPEdgeURI)
		if err != nil {
			t.Fatal(err)
		}
		options = append(options, grpc.Creds(serverCredentials))
		transport = &peertls.ClientTLS{
			CAFile: ca.RootFile, ServerURI: peertls.ActionsURI,
			CertFile: clientCertificate.CertFile, KeyFile: clientCertificate.KeyFile, ClientURI: peertls.MCPEdgeURI,
		}
	} else {
		tokenPath = filepath.Join(t.TempDir(), "action-token")
		if err := os.WriteFile(tokenPath, []byte(projectedToken), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server := grpc.NewServer(options...)
	started := make(chan metadata.MD, 1)
	pb.RegisterActionServiceServer(server, &watchActionServer{started: started})
	client, err := actionclient.New(actionclient.Config{ResolveGrant: resolve, RecheckPeriod: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(grpcserver.Serve(t, server), tokenPath, time.Second, transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewActionServiceClient(conn), started
}

func wantDelegation(t *testing.T, md metadata.MD) {
	t.Helper()
	delegations := md.Get(auth.DelegationMetadataKey)
	if len(delegations) != 1 {
		t.Fatalf("delegation metadata values %d, want one", len(delegations))
	}
	envelope := new(delegationpb.Delegation)
	if err := proto.Unmarshal([]byte(delegations[0]), envelope); err != nil {
		t.Fatal(err)
	}
	if got := envelope.GetIdentity(); got == nil || got.GetName() != testIdentity.Name || got.GetUid() != testIdentity.UID {
		t.Fatalf("effective Identity %v", got)
	}
	provenance := envelope.GetConnection()
	if provenance == nil || provenance.GetConnectionId() != testConnectionID || provenance.GetGrantId() != testGrantID {
		t.Fatalf("Connection provenance %v", provenance)
	}
}

func TestConnectionDelegationRechecksLiveGrant(t *testing.T) {
	for _, tc := range []struct {
		name    string
		useSVID bool
		change  func(*connections.ResolvedGrant)
	}{
		{name: "revoked grant"},
		{name: "replacement identity", useSVID: true, change: func(g *connections.ResolvedGrant) { g.Identity.UID = "replacement" }},
		{name: "different connection", change: func(g *connections.ResolvedGrant) { g.ConnectionID = uuid.New() }},
		{name: "different grant", change: func(g *connections.ResolvedGrant) { g.GrantID = uuid.New() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var live atomic.Pointer[connections.ResolvedGrant]
			live.Store(&testGrant)
			client, started := dialActions(t, func(_ context.Context, bearer string) (*connections.ResolvedGrant, error) {
				grant := live.Load()
				if bearer != "external-connection-token" || grant == nil {
					return nil, mcpauth.ErrInvalidToken
				}
				return grant, nil
			}, tc.useSVID)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ctx = actionclient.WithBearer(ctx, "external-connection-token")
			watch, err := client.WatchActionRequest(ctx, &pb.WatchActionRequestRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := watch.Recv(); err != nil {
				t.Fatalf("first Action frame: %v", err)
			}
			md := <-started
			var want []string
			if !tc.useSVID {
				want = []string{auth.DelegatedScheme + " " + projectedToken}
			}
			if got := md.Get("authorization"); !slices.Equal(got, want) {
				t.Fatalf("Action actor credentials %q, want %q", got, want)
			}
			wantDelegation(t, md)

			if tc.change == nil {
				live.Store(nil)
			} else {
				next := testGrant
				tc.change(&next)
				live.Store(&next)
			}
			if _, err := watch.Recv(); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("watch after authority changed: %v, want Unauthenticated", err)
			}
		})
	}
}

func TestConnectionDelegationRefusesInvalidBearerWithoutActorFallback(t *testing.T) {
	client, started := dialActions(t, func(context.Context, string) (*connections.ResolvedGrant, error) {
		return nil, errors.Join(mcpauth.ErrInvalidToken, errors.New("revoked grant"))
	}, false)
	ctx := actionclient.WithBearer(t.Context(), "revoked-token")
	_, err := client.WatchActionRequest(ctx, &pb.WatchActionRequestRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("invalid Connection bearer: %v", err)
	}
	select {
	case <-started:
		t.Fatal("Action received a call after the Connection bearer was refused")
	default:
	}
}
