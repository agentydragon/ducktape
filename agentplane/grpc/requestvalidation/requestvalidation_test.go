package requestvalidation

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type environments struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	calls int
}

func (e *environments) ListEnvironments(context.Context, *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	e.calls++
	return &environmentpb.ListEnvironmentsResponse{}, nil
}

func TestUnaryRequestsBreakingRulesNeverReachTheHandler(t *testing.T) {
	fake := &environments{}
	server := grpc.NewServer(ServerOptions()...)
	environmentpb.RegisterEnvironmentServiceServer(server, fake)
	client := environmentpb.NewEnvironmentServiceClient(grpcserver.ConnectInMemory(t, server))

	_, err := client.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 101})
	if status.Code(err) != codes.InvalidArgument || fake.calls != 0 {
		t.Fatalf("limit 101: %v after %d calls", err, fake.calls)
	}
	if _, err := client.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 100}); err != nil || fake.calls != 1 {
		t.Fatalf("limit 100: %v after %d calls", err, fake.calls)
	}
}

// receiving delivers one request to a stream handler, as a client stream would.
type receiving struct {
	grpc.ServerStream
	request proto.Message
}

func (r receiving) RecvMsg(m any) error {
	proto.Merge(m.(proto.Message), r.request)
	return nil
}

func TestStreamMessagesBreakingRulesFailTheReceive(t *testing.T) {
	for _, tc := range []struct {
		limit uint32
		want  codes.Code
	}{{limit: 0, want: codes.InvalidArgument}, {limit: 1, want: codes.OK}} {
		err := stream(nil, receiving{request: &environmentpb.ListEnvironmentsRequest{Limit: tc.limit}}, nil, func(_ any, s grpc.ServerStream) error {
			return s.RecvMsg(&environmentpb.ListEnvironmentsRequest{})
		})
		if status.Code(err) != tc.want {
			t.Errorf("limit %d: %v, want %s", tc.limit, err, tc.want)
		}
	}
}
