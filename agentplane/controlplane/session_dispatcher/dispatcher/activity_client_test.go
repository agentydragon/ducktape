package dispatcher

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/harness_host"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type activityWireHost struct {
	harnesshostpb.UnimplementedHarnessHostServer
	version     []string
	environment *EnvironmentSnapshot
	t           *testing.T
}

func (h *activityWireHost) WatchSessions(_ *harnesshostpb.WatchSessionsRequest, stream grpc.ServerStreamingServer[harnesshostpb.WatchSessionsResponse]) error {
	checkHostMetadata(h.t, stream.Context(), h.environment)
	if _, ok := stream.Context().Deadline(); ok {
		h.t.Error("header timeout must not bound the lifetime of the activity stream")
	}
	header := metadata.MD{}
	if h.version != nil {
		header[harnesshost.SessionVersionMetadataKey] = h.version
	}
	if err := stream.SendHeader(header); err != nil {
		return err
	}
	// Old WatchSessions used the same field-1 envelope as this one-item legacy list.
	if len(h.version) != 1 || h.version[0] != harnesshost.SessionVersion {
		return stream.SendMsg(&sessionpb.ListSessionsResponse{Sessions: []*sessionpb.SessionSummary{{SessionId: "old-session", Spec: &sessionpb.SessionSpec{}}}})
	}
	return stream.Send(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}})
}

func TestActivityClientGuardsWireVersionAndRoutes(t *testing.T) {
	for _, central := range []bool{false, true} {
		for _, test := range []struct {
			name    string
			version []string
			allowed bool
		}{
			{"old Runtime", nil, false},
			{"unsupported", []string{"unsupported"}, false},
			{"duplicate", []string{harnesshost.SessionVersion, harnesshost.SessionVersion}, false},
			{"current", []string{harnesshost.SessionVersion}, true},
		} {
			name := "Runtime/" + test.name
			if central {
				name = "sampler/" + test.name
			}
			t.Run(name, func(t *testing.T) {
				environment := EnvironmentSnapshot{Name: "wire-guard", Namespace: "test", UID: "sandbox-uid"}
				host := &activityWireHost{version: test.version, t: t}
				serverURI := peertls.CentralSamplerURI
				if !central {
					host.environment = &environment
					serverURI = peertls.RuntimeProxyURI
				}
				addr, tls := serveSessionsTLS(t, serverURI, host)
				applied := 0
				sentinel := status.Error(codes.Canceled, "test received guarded frame")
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
					client := &HarnessHostClient{Namespace: environment.Namespace, Timeout: 5 * time.Second, TargetTemplate: addr, GatewayTLS: tls}
					err = client.WatchActivity(ctx, environment, apply)
				}
				if test.allowed {
					if applied != 1 || err != sentinel {
						t.Fatalf("current stream applied=%d err=%v", applied, err)
					}
				} else if applied != 0 || status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("unguarded old wire applied=%d err=%v", applied, err)
				}
			})
		}
	}
}
