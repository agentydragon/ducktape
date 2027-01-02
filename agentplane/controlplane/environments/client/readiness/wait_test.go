package readiness

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const fixtureUID = "6f63de72-0ce0-4acd-9ba8-bd780ab6ac06"

type watchFunc func(context.Context, *environmentpb.WatchEnvironmentRequest) grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse]

func (f watchFunc) WatchEnvironment(ctx context.Context, request *environmentpb.WatchEnvironmentRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse], error) {
	return f(ctx, request), nil
}

type fixtureStream struct {
	grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse]
	recv func() (*environmentpb.WatchEnvironmentResponse, error)
}

func (s fixtureStream) Recv() (*environmentpb.WatchEnvironmentResponse, error) { return s.recv() }

func snapshot(state environmentpb.ReadinessState) *environmentpb.WatchEnvironmentResponse {
	return &environmentpb.WatchEnvironmentResponse{Environment: &environmentpb.EnvironmentDescriptor{
		Uid: fixtureUID, ObservedState: &environmentpb.EnvironmentObservedState{Readiness: &environmentpb.Readiness{State: state}},
	}}
}

func TestWaitUsesExactTargetAndStopsAtReadiness(t *testing.T) {
	pending := snapshot(environmentpb.ReadinessState_READINESS_STATE_NOT_READY)
	ready := snapshot(environmentpb.ReadinessState_READINESS_STATE_READY)
	for _, tc := range []struct {
		name    string
		frames  []*environmentpb.WatchEnvironmentResponse
		end     error
		outcome Outcome
		last    *environmentpb.WatchEnvironmentResponse
		code    codes.Code
	}{
		{"ready before deletion", []*environmentpb.WatchEnvironmentResponse{pending, ready}, status.Error(codes.NotFound, "deleted"), Ready, ready, codes.OK},
		{"gone after snapshot", []*environmentpb.WatchEnvironmentResponse{pending}, status.Error(codes.NotFound, "deleted"), TargetGone, pending, codes.NotFound},
		{"source deadline", []*environmentpb.WatchEnvironmentResponse{pending}, status.Error(codes.DeadlineExceeded, "source deadline"), SourceError, pending, codes.DeadlineExceeded},
		{"source refusal", nil, status.Error(codes.PermissionDenied, "source refusal"), SourceError, nil, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A future deadline enables following beyond the snapshot; no real timer is needed to move the stream.
			ctx, stop := context.WithTimeout(t.Context(), time.Minute)
			defer stop()
			reads := 0
			result := Wait(ctx, watchFunc(func(_ context.Context, req *environmentpb.WatchEnvironmentRequest) grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse] {
				if req.GetEnvironmentUid() != fixtureUID {
					t.Fatalf("watch UID = %q", req.GetEnvironmentUid())
				}
				return fixtureStream{recv: func() (*environmentpb.WatchEnvironmentResponse, error) {
					defer func() { reads++ }()
					if reads == len(tc.frames) {
						return nil, tc.end
					}
					return tc.frames[reads], nil
				}}
			}), fixtureUID)
			if result.Outcome != tc.outcome || result.Last != tc.last || status.Code(result.Err) != tc.code {
				t.Fatalf("result = %+v, want outcome %s, last %v, code %v", result, tc.outcome, tc.last, tc.code)
			}
			if tc.outcome == Ready && reads != len(tc.frames) {
				t.Fatalf("read %d frames, should stop at ready", reads)
			}
			if tc.outcome == SourceError && status.Convert(result.Err).Message() != status.Convert(tc.end).Message() {
				t.Fatalf("lost source error: %v", result.Err)
			}
		})
	}
}

func TestWaitDeadlineRetainsLastSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		pending := snapshot(environmentpb.ReadinessState_READINESS_STATE_NOT_READY)
		result := Wait(ctx, watchFunc(func(ctx context.Context, _ *environmentpb.WatchEnvironmentRequest) grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse] {
			return fixtureStream{recv: func() (*environmentpb.WatchEnvironmentResponse, error) {
				if ctx.Err() == nil && pending != nil {
					first := pending
					pending = nil
					return first, nil
				}
				<-ctx.Done()
				return nil, status.FromContextError(ctx.Err()).Err()
			}}
		}), fixtureUID)
		if result.Outcome != NotReady || result.Last.GetEnvironment().GetUid() != fixtureUID || result.Err != nil {
			t.Fatalf("deadline result = %+v", result)
		}
	})
}
