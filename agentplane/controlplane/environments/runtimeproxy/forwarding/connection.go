package forwarding

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type Destination struct {
	Identity *identitypb.EnvironmentTarget
	PodUID   string
	PeerURI  string
	Target   string
}

// Equal compares identity by value: each Kubernetes read produces a new protobuf message.
func (d Destination) Equal(other Destination) bool {
	return proto.Equal(d.Identity, other.Identity) && d.PodUID == other.PodUID &&
		d.PeerURI == other.PeerURI && d.Target == other.Target
}

var ErrSuperseded = status.Error(codes.Aborted, "superseded by a newer connection")

type Connection struct {
	Destination
	Resources   atomic.Pointer[environmentruntimepb.RuntimeResources]
	BootID      string
	Runtime     environmentruntimepb.EnvironmentRuntimeClient
	harnessHost harnesshostpb.HarnessHostClient
	direct      *fencedRuntimeConn
	closeDirect func()
	Ended       chan struct{}
	endMu       sync.Mutex
	endErr      error
}

func (c *Connection) Matches(target *identitypb.EnvironmentTarget, incarnationUID string) bool {
	return c.PodUID == incarnationUID && proto.Equal(c.Identity, target)
}

func (c *Connection) End(err error) {
	c.endMu.Lock()
	select {
	case <-c.Ended:
		c.endMu.Unlock()
		return
	default:
		c.endErr = err
		close(c.Ended)
	}
	c.endMu.Unlock()
	if c.closeDirect != nil {
		c.closeDirect()
	}
}

func (c *Connection) Err() error {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.endErr != nil {
		return c.endErr
	}
	return status.Error(codes.Unavailable, "Environment Runtime observation ended")
}

type fencedRuntimeConn struct {
	conn       *grpc.ClientConn
	headers    metadata.MD
	connection *Connection
}

// Invoke reports a call its connection's end cancelled (conn closing under a call that held it, or
// the executor's end-of-connection cancel) as that end, which callers retry, rather than Canceled.
func (c *fencedRuntimeConn) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	err := c.conn.Invoke(metadata.NewOutgoingContext(ctx, c.headers.Copy()), method, args, reply, opts...)
	if status.Code(err) == codes.Canceled {
		select {
		case <-c.connection.Ended:
			return c.connection.Err()
		default:
		}
	}
	return err
}

func (c *fencedRuntimeConn) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	streamContext, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-c.connection.Ended:
			cancel()
		case <-streamContext.Done():
		}
	}()
	stream, err := c.conn.NewStream(metadata.NewOutgoingContext(streamContext, c.headers.Copy()), desc, method, opts...)
	if err != nil {
		cancel()
		return nil, err
	}
	return stream, nil
}

// Watch authenticates each heartbeat and pins the first boot on this stream. The caller
// checks its own routing authority on each frame before publishing the connection. It
// must retire a published connection when Watch returns, before closing the transport.
func (d Destination) Watch(ctx context.Context, conn *grpc.ClientConn, security peertls.Security, timeout time.Duration, includeResources bool, accept func(context.Context, *Connection) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: d.Identity.Uid, IncarnationUid: d.PodUID, IncludeResources: includeResources,
	})
	if err != nil {
		return err
	}
	var live *Connection
	return streaming.ReceiveWithHeartbeat(ctx, timeout, status.Error(codes.Unavailable, "Environment Runtime state timed out"), watch.Recv, nil,
		func(response *environmentruntimepb.WatchStateResponse) error {
			if err := security.AuthorizePeer(watch.Context(), d.PeerURI); err != nil {
				return status.Error(codes.Unauthenticated, "Environment Runtime certificate is no longer valid")
			}
			boot := response.GetEnvironmentRuntimeBootId()
			if boot == "" || response.GetEnvironmentUid() != d.Identity.Uid || response.GetIncarnationUid() != d.PodUID {
				return status.Error(codes.InvalidArgument, "Environment Runtime state has invalid identity")
			}
			if live == nil {
				live = authenticatedConnection(conn, d, boot, cancel)
			} else if live.BootID != boot {
				return status.Error(codes.Aborted, "Environment Runtime boot changed")
			}
			if err := accept(watch.Context(), live); err != nil {
				return err
			}
			if includeResources {
				live.Resources.Store(response.Resources)
			}
			return nil
		})
}

func authenticatedConnection(conn *grpc.ClientConn, destination Destination, boot string, cancel func()) *Connection {
	connection := &Connection{
		Destination: destination,
		BootID:      boot, Ended: make(chan struct{}), closeDirect: cancel,
	}
	connection.direct = &fencedRuntimeConn{conn: conn, connection: connection, headers: metadata.Pairs(
		"agentplane-environment-uid", destination.Identity.Uid,
		"agentplane-sandbox-uid", destination.Identity.Uid, // Until older Runtimes drain.
		"agentplane-incarnation-uid", destination.PodUID,
		"agentplane-environment-runtime-boot-id", boot,
	)}
	connection.Runtime = environmentruntimepb.NewEnvironmentRuntimeClient(connection.direct)
	connection.harnessHost = harnesshostpb.NewHarnessHostClient(connection.direct)
	return connection
}
