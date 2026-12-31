package dispatcher

import (
	"testing"
	"time"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type activityWireHost struct {
	harnesshostpb.UnimplementedHarnessHostServer
	environment *EnvironmentSnapshot
	t           *testing.T
}

func (h *activityWireHost) WatchSessions(request *harnesshostpb.WatchSessionsRequest, stream grpc.ServerStreamingServer[harnesshostpb.WatchSessionsResponse]) error {
	checkHostMetadata(h.t, stream.Context(), h.environment)
	// The Central Sampler serves no Environment and refuses a routed request.
	var want string
	if h.environment != nil {
		want = h.environment.UID
	}
	if request.GetEnvironmentUid() != want {
		h.t.Errorf("WatchSessions environment_uid = %q, want %q", request.GetEnvironmentUid(), want)
	}
	if _, ok := stream.Context().Deadline(); ok {
		h.t.Error("header timeout must not bound the lifetime of the activity stream")
	}
	return stream.Send(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}})
}

func TestActivityClientRoutes(t *testing.T) {
	for _, central := range []bool{false, true} {
		name := "Runtime"
		if central {
			name = "sampler"
		}
		t.Run(name, func(t *testing.T) {
			environment := EnvironmentSnapshot{Name: "wire-guard", UID: "environment-uid"}
			host := &activityWireHost{t: t}
			serverURI := peertls.CentralSamplerURI
			if !central {
				host.environment = &environment
				serverURI = peertls.RuntimeProxyURI
			}
			addr, tls := serveSessionsTLS(t, serverURI, host)
			applied := 0
			sentinel := status.Error(codes.Canceled, "test received frame")
			apply := func(frame *harnesshostpb.WatchSessionsResponse) error {
				if frame.GetCaughtUp() == nil {
					t.Errorf("expected caught-up frame, got %T", frame.GetUpdate())
				}
				applied++
				return sentinel
			}
			ctx := callerContext(t)
			var err error
			if central {
				sampler := &CentralActivityClient{Target: centralSampler(addr, tls), Timeout: 5 * time.Second}
				err = sampler.WatchActivity(ctx, apply)
			} else {
				client := &HarnessHostClient{Timeout: 5 * time.Second, GatewayTarget: addr, GatewayTLS: tls}
				err = client.WatchActivity(ctx, environment, apply)
			}
			if applied != 1 || err != sentinel {
				t.Fatalf("stream applied=%d err=%v", applied, err)
			}
		})
	}
}
