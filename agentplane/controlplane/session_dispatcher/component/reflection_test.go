package component

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestExecutorReflectionFollowsRegistration(t *testing.T) {
	for enabled, want := range map[bool]codes.Code{false: codes.NotFound, true: codes.OK} {
		server := grpc.NewServer()
		if enabled {
			executorpb.RegisterExecutorServer(server, executorpb.UnimplementedExecutorServer{})
		}
		if err := registerReflection(server); err != nil {
			t.Fatal(err)
		}
		if _, err := discovery.Service(t.Context(), grpcserver.ConnectInMemory(t, server), "agentplane.executor.Executor"); status.Code(err) != want {
			t.Errorf("Executor enabled=%t: reflection returned %v, want %s", enabled, err, want)
		}
	}
}
