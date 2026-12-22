package serving

import (
	"testing"

	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// openAssignments holds each WatchRuntimeAssignments stream open, after one frame, until its context ends.
type openAssignments struct {
	environmentpb.UnimplementedEnvironmentServiceServer
}

func (openAssignments) WatchRuntimeAssignments(_ *environmentpb.WatchRuntimeAssignmentsRequest, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeAssignmentsResponse]) error {
	if err := stream.Send(&environmentpb.WatchRuntimeAssignmentsResponse{
		Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return status.FromContextError(stream.Context().Err()).Err()
}

func TestWatchDrainEndsOnlyEnvironmentServiceStreams(t *testing.T) {
	drain := newWatchDrain()
	server := grpc.NewServer(grpc.ChainStreamInterceptor(drain.StreamInterceptor))
	environmentpb.RegisterEnvironmentServiceServer(server, openAssignments{})
	otherService := health.NewServer()
	grpc_health_v1.RegisterHealthServer(server, otherService)
	conn := grpcserver.ConnectInMemory(t, server)

	assignments, err := environmentpb.NewEnvironmentServiceClient(conn).WatchRuntimeAssignments(t.Context(), &environmentpb.WatchRuntimeAssignmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Recv(t, assignments)
	other, err := grpc_health_v1.NewHealthClient(conn).Watch(t.Context(), &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Recv(t, other)

	drain.drain()
	grpcstream.WantEnd(t, "drained EnvironmentService watch", assignments, codes.Unavailable)
	otherService.SetServingStatus("", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	if got := grpcstream.Recv(t, other).GetStatus(); got != grpc_health_v1.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("other service's stream after the drain sent %v, want NOT_SERVING", got)
	}
}
