package coordinator

import (
	"cmp"
	"context"

	"github.com/agentydragon/ducktape/agentplane/env/configuration"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (r *Runtime) watchSessions(ctx context.Context, includeContinuation bool, send func(*harnesshostpb.WatchSessionsResponse) error) error {
	timeout := cmp.Or(r.config.SessionWatchWriteTimeout, configuration.DefaultSessionWatchWriteTimeout)
	previous := map[string]*harnesshostpb.Session{}
	initial := true
	for {
		// Subscribe before reading so a concurrent update cannot be lost between snapshot and wait.
		changed := r.changesSince()
		summariesChanged := r.sessions.SummaryChangesSince()
		sessions, err := r.harnessHostSessions(ctx, includeContinuation)
		if err != nil {
			return err
		}
		updated := initial
		for _, session := range sessions {
			if proto.Equal(previous[session.SessionId], session) {
				continue
			}
			frame := &harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_Upsert{Upsert: session}}
			if err := streaming.SendWithin(ctx, timeout, send, frame); err != nil {
				return err
			}
			previous[session.SessionId] = session
			updated = true
		}
		if updated {
			frame := &harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}}
			if err := streaming.SendWithin(ctx, timeout, send, frame); err != nil {
				return err
			}
		}
		initial = false
		select {
		case <-changed:
		case <-summariesChanged:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-r.lifecycleContext.Done():
			return status.Error(codes.Unavailable, "Runtime is closing")
		}
	}
}
