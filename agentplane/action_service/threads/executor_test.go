package threads_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	test "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recorder struct {
	pb.UnimplementedThreadServiceServer
	keys []string
}

func (r *recorder) PostThreadMessage(_ context.Context, req *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	r.keys = append(r.keys, req.IdempotencyKey)
	return &pb.PostThreadMessageResponse{Message: &pb.Message{Body: req.Body}}, nil
}

func connect(t *testing.T, b pb.ThreadServiceServer) *grpc.ClientConn {
	s := grpc.NewServer()
	pb.RegisterThreadServiceServer(s, b)
	return grpcserver.ConnectInMemory(t, s)
}

func TestRetryAsOriginalCaller(t *testing.T) {
	r := new(recorder)
	executor, err := test.Compile(&pb.ThreadService_ServiceDesc, connect(t, r), nil)
	if err != nil {
		t.Fatal(err)
	}
	for action := range executor.Actions() {
		if executor.SupportsExecutionProfile(action, action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE) || !executor.SupportsExecutionProfile(action, action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY) {
			t.Fatalf("invalid authority for %s", action)
		}
	}
	req := test.RequestForGroup("threads", "PostThreadMessage", map[string]any{"thread_id": uuid.NewString(), "body": "hello", "idempotency_key": "post-key"})
	for range 2 {
		req.ExecutionID = uuid.New()
		out, err := executor.Attempt(t.Context(), req)
		if err != nil || out.State != store.ExecutionSucceeded {
			t.Fatalf("post: %+v, %v", out, err)
		}
	}
	if len(r.keys) != 2 || r.keys[0] != "post-key" || r.keys[1] != r.keys[0] {
		t.Fatalf("retry keys: %v", r.keys)
	}
}

type lostReply struct {
	pb.UnimplementedThreadServiceServer
}

func (lostReply) PostThreadMessage(context.Context, *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	return nil, status.Error(codes.Unavailable, "connection lost")
}

func TestUnconfirmedWrite(t *testing.T) {
	ex, err := test.Compile(&pb.ThreadService_ServiceDesc, connect(t, lostReply{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	req := test.RequestForGroup("threads", "PostThreadMessage", map[string]any{"thread_id": uuid.NewString(), "body": "hello", "idempotency_key": "k"})
	if _, err := ex.Attempt(t.Context(), req); !errors.Is(err, worker.ErrOutcomeUnknown) {
		t.Fatalf("unexpected outcome: %v", err)
	}
}
