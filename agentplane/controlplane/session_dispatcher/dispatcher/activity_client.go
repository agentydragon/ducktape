package dispatcher

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/harness_host"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
)

// WatchActivity owns one connection and never decodes a Session before validating the wire version.
func (r *HarnessHostClient) WatchActivity(ctx context.Context, environment EnvironmentSnapshot, apply func(*harnesshostpb.WatchSessionsResponse) error) error {
	target, err := r.proxyTarget(environment)
	if err != nil {
		return err
	}
	return target.watchActivity(ctx, apply)
}

type CentralActivityClient struct {
	Target  *dispatcherconfig.CentralSampler
	Timeout time.Duration
}

func (c *CentralActivityClient) WatchActivity(ctx context.Context, apply func(*harnesshostpb.WatchSessionsResponse) error) error {
	return centralHostTarget(c.Target, c.Timeout).watchActivity(ctx, apply)
}

func (target harnessHostTarget) watchActivity(ctx context.Context, apply func(*harnesshostpb.WatchSessionsResponse) error) error {
	return target.withClient(ctx, func(ctx context.Context, client harnesshostpb.HarnessHostClient) error {
		return consumeActivity(ctx, client, target.timeout, apply)
	})
}

// Both hosts validate headers before Recv, so incompatible Session bytes are never decoded.
func consumeActivity(ctx context.Context, client harnesshostpb.HarnessHostClient, timeout time.Duration, apply func(*harnesshostpb.WatchSessionsResponse) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Only connection establishment and headers have a deadline; the event stream stays live.
	headerTimeout := time.AfterFunc(timeout, cancel)
	defer headerTimeout.Stop()
	stream, err := client.WatchSessions(ctx, &harnesshostpb.WatchSessionsRequest{IncludeContinuation: true})
	if err != nil {
		return err
	}
	header, err := stream.Header()
	if err != nil {
		return err
	}
	if !headerTimeout.Stop() {
		return context.DeadlineExceeded
	}
	if err := harnesshost.RequireSessionVersion(header); err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := apply(frame); err != nil {
			return err
		}
	}
}
