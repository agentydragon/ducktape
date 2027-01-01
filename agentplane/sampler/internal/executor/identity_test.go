package executor

import (
	"context"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

type identityReceiver struct {
	pb.UnimplementedExecutorServer
	t       *testing.T
	session string
}

func (r *identityReceiver) check(ctx context.Context, uid string, scope *pb.ExecutionScope) {
	if uid != "test-env" || scope.GetExpectedIncarnationUid() != "test-incarnation" || scope.GetAttribution() != nil {
		r.t.Errorf("destination = %q, scope = %v", uid, scope)
	}
	values := metadata.ValueFromIncomingContext(ctx, auth.DelegationMetadataKey)
	var d delegationpb.Delegation
	if len(values) != 1 || proto.Unmarshal([]byte(values[0]), &d) != nil || d.GetIdentity().GetUid() != "test-identity" || d.GetSession().GetSessionId() != r.session {
		r.t.Errorf("expected one delegation for this Identity and Session, got %d values: %v", len(values), &d)
	}
}

func (r *identityReceiver) OpenSession(req *pb.OpenSessionRequest, stream grpc.ServerStreamingServer[pb.OpenSessionResponse]) error {
	r.check(stream.Context(), req.EnvironmentUid, req.Scope)
	return stream.Send(&pb.OpenSessionResponse{})
}

func (r *identityReceiver) StartProcess(ctx context.Context, req *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	r.check(ctx, req.EnvironmentUid, req.Scope)
	return &pb.StartProcessResponse{}, nil
}

func TestIdentityExecutorDelegatesSession(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	creds, err := ca.Issue(t, peertls.SessionDispatcherURI).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	const session = "67ae154b-460e-4a23-85ef-1163e1619203"
	pb.RegisterExecutorServer(server, &identityReceiver{t: t, session: session})
	conn, err := dialIdentityExecutor(grpcserver.Serve(t, server), time.Second, ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.SessionDispatcherURI), "test-identity", session)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := pb.NewExecutorClient(conn)
	scope := &pb.ExecutionScope{ExpectedIncarnationUid: "test-incarnation", Attribution: &pb.ExecutionScope_SessionId{SessionId: session}}
	stream, err := client.OpenSession(ctx, &pb.OpenSessionRequest{EnvironmentUid: "test-env", Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.StartProcess(ctx, &pb.StartProcessRequest{EnvironmentUid: "test-env", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	if scope.GetSessionId() != session {
		t.Fatal("dispatch changed journal attribution")
	}
}
