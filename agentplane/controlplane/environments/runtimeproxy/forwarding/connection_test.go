package forwarding

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type changingRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	change func(*environmentruntimepb.WatchStateResponse)
}

func (r changingRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	first := &environmentruntimepb.WatchStateResponse{EnvironmentUid: request.EnvironmentUid, IncarnationUid: request.IncarnationUid, EnvironmentRuntimeBootId: "boot"}
	if err := stream.Send(first); err != nil {
		return err
	}
	next := proto.CloneOf(first)
	r.change(next)
	return stream.Send(next)
}

func TestWatchRejectsIdentityChangesBeforePublication(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*environmentruntimepb.WatchStateResponse)
		want   codes.Code
	}{
		{"boot", func(r *environmentruntimepb.WatchStateResponse) { r.EnvironmentRuntimeBootId = "other" }, codes.Aborted},
		{"missing boot", func(r *environmentruntimepb.WatchStateResponse) { r.EnvironmentRuntimeBootId = "" }, codes.InvalidArgument},
		{"incarnation", func(r *environmentruntimepb.WatchStateResponse) { r.IncarnationUid = "other" }, codes.InvalidArgument},
		{"environment", func(r *environmentruntimepb.WatchStateResponse) { r.EnvironmentUid = "other" }, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := grpc.NewServer()
			environmentruntimepb.RegisterEnvironmentRuntimeServer(server, changingRuntime{change: tc.change})
			conn := grpcserver.ConnectInMemory(t, server)
			d := testConnection().Destination
			accepted := 0
			err := d.Watch(t.Context(), conn, peertls.Security{Mode: peertls.Insecure}, time.Second, false, func(_ context.Context, c *Connection) error {
				accepted++
				return nil
			})
			if status.Code(err) != tc.want || accepted != 1 {
				t.Fatalf("accepted %d frames, error %v, want one and %v", accepted, err, tc.want)
			}
		})
	}
}
