package serving

import (
	"context"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// watchDrain ends EnvironmentService's streams, all of them watches, once shutdown starts. A watch never ends on
// its own, so one open watch would otherwise hold shutdown for the whole drain budget. Its client sees Unavailable
// and reconnects to a replica that is not going away. Runtime proxy streams are left to finish their calls.
type watchDrain struct {
	draining context.Context
	drain    context.CancelFunc
}

func newWatchDrain() watchDrain {
	draining, drain := context.WithCancel(context.Background())
	return watchDrain{draining: draining, drain: drain}
}

var environmentServicePrefix = "/" + environmentpb.EnvironmentService_ServiceDesc.ServiceName + "/"

// StreamInterceptor runs inside admission: the stream context it cancels still carries the admitted caller.
func (d watchDrain) StreamInterceptor(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if !strings.HasPrefix(info.FullMethod, environmentServicePrefix) {
		return handler(server, stream)
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	defer context.AfterFunc(d.draining, cancel)()
	err := handler(server, auth.AdmittedStream(stream, ctx))
	if ctx.Err() != nil && stream.Context().Err() == nil {
		return status.Error(codes.Unavailable, "EnvironmentService is shutting down; reconnect to another replica")
	}
	return err
}
