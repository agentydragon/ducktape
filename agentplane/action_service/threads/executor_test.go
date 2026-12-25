package threads_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	test "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/threads"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type recorder struct {
	pb.ThreadServiceClient
	keys []string
}

func (r *recorder) PostThreadMessage(_ context.Context, req *pb.PostThreadMessageRequest, _ ...grpc.CallOption) (*pb.PostThreadMessageResponse, error) {
	r.keys = append(r.keys, req.IdempotencyKey)
	return &pb.PostThreadMessageResponse{Message: &pb.Message{Body: req.Body}}, nil
}

func TestRetryAsOriginalCaller(t *testing.T) {
	r := new(recorder)
	executor, err := threads.NewExecutor(test.Peers{Threads: r}, test.Peers{Threads: new(recorder)}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for action := range executor.Actions() {
		if executor.SupportsExecutionProfile(action, executionprofile.ActionService) || !executor.SupportsExecutionProfile(action, executionprofile.CallerIdentity) {
			t.Fatalf("invalid authority for %s", action)
		}
	}
	req := test.RequestForGroup("threads", "post_message", map[string]any{"thread_id": uuid.NewString(), "body": "hello"})
	for range 2 {
		req.ExecutionID = uuid.New()
		out, err := executor.Attempt(t.Context(), req)
		if err != nil || out.State != store.ExecutionSucceeded {
			t.Fatalf("post: %+v, %v", out, err)
		}
	}
	if len(r.keys) != 2 || r.keys[0] != req.RequestID.String() || r.keys[1] != r.keys[0] {
		t.Fatalf("retry keys: %v", r.keys)
	}
}
