package serving

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/runtimeproxy"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

// shadow exercises the gateway protocol while the proxy and Environments share
// a process. Watch expected assignments through the local mTLS API and report
// the existing observer's connections for comparison. The watch never chooses
// a route or opens a second connection to a Runtime.
func (p *runtimeProxy) shadow(ctx context.Context, address string) {
	if p.security.Mode != peertls.MutualTLS {
		return
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	local := net.JoinHostPort(host, port)
	hostname, _ := os.Hostname()
	replica := hostname + "-" + rand.Text()
	var generation atomic.Uint64
	var inventory runtimeproxy.ShadowInventory
	var wg sync.WaitGroup
	defer wg.Wait()
	run := func(ctx context.Context, target string, f func(context.Context, *grpc.ClientConn) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				err := p.shadowStream(ctx, target, f)
				if ctx.Err() != nil {
					return
				}
				slog.Warn("Runtime shadow stream interrupted", "target", target, "error", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(p.timing.Interval):
				}
			}
		}()
	}
	run(ctx, local, func(ctx context.Context, conn *grpc.ClientConn) error {
		watch, err := environmentpb.NewEnvironmentServiceClient(conn).WatchRuntimeAssignments(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		return inventory.Follow(watch.Recv)
	})
	publish := func(ctx context.Context, conn *grpc.ClientConn) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := environmentpb.NewRuntimeObservationServiceClient(conn).ReportRuntimeObservations(ctx)
		if err != nil {
			return err
		}
		epoch := generation.Add(1)
		for {
			frame := p.server.ShadowReport(&inventory)
			frame.ReplicaId = replica
			frame.Version = "shadow/v1"
			frame.StreamGeneration = epoch
			deadline := time.AfterFunc(p.timing.Timeout/2, cancel)
			if err := stream.Send(frame); err != nil {
				deadline.Stop()
				return err
			}
			_, err := stream.Recv()
			deadline.Stop()
			if err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(p.timing.Interval):
			}
		}
	}
	run(ctx, local, publish)
}

func (p *runtimeProxy) shadowStream(ctx context.Context, target string, f func(context.Context, *grpc.ClientConn) error) error {
	creds, err := p.security.ClientCredentials(peertls.SandboxControllerURI)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient("passthrough:///"+target, grpc.WithTransportCredentials(creds), grpc.WithNoProxy(), grpc.WithDisableRetry())
	if err != nil {
		return err
	}
	defer conn.Close()
	return f(ctx, conn)
}
