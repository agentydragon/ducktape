package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc"
)

const runtimeWatchHeartbeatTimeout = 30 * time.Second

// RuntimeWatcher observes an Environment Runtime's facts directly. It is passive: reconnect and
// incarnation-generation decisions belong to its caller.
type RuntimeWatcher struct {
	Security peertls.Security
}

// Watch follows one current Runtime incarnation until the stream ends, becomes unhealthy,
// or its context is cancelled. The Controller binds the Runtime incarnation without
// owning Gateway admission or executor lifetimes.
func (w RuntimeWatcher) Watch(
	ctx context.Context,
	pin sandboxcontroller.RuntimeTarget,
	receive func(*environmentruntimepb.WatchStateResponse) error,
) error {
	if receive == nil {
		return errors.New("state response receiver is required")
	}
	if pin.EnvironmentUID == "" || pin.IncarnationUID == "" || pin.Address == "" {
		return errors.New("Environment UID, incarnation UID, and address are required")
	}
	peerURI, err := (workloadid.ID{
		Namespace: pin.Namespace, Name: pin.Name, CredentialID: pin.CredentialID,
	}).URI()
	if err != nil {
		return fmt.Errorf("derive Environment Runtime peer identity: %w", err)
	}
	credentials, err := w.Security.ClientCredentials(peerURI)
	if err != nil {
		return fmt.Errorf("configure Environment Runtime transport: %w", err)
	}
	target := net.JoinHostPort(pin.Address, strconv.Itoa(sandboxapi.EnvironmentRuntimeServicePort))
	conn, err := grpc.NewClient(target, observability.GRPCClientOptions(credentials,
		grpc.WithNoProxy(),
		grpc.WithDisableRetry(),
	)...)
	if err != nil {
		return fmt.Errorf("create Environment Runtime connection: %w", err)
	}
	defer conn.Close()

	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		SandboxUid: pin.EnvironmentUID, IncarnationUid: pin.IncarnationUID, ObserveOnly: true,
	})
	if err != nil {
		return fmt.Errorf("start observe-only Runtime state watch: %w", err)
	}

	return streaming.ReceiveWithHeartbeat(watchCtx, runtimeWatchHeartbeatTimeout,
		errors.New("Environment Runtime state heartbeat timed out"), watch.Recv,
		func(err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		},
		func(response *environmentruntimepb.WatchStateResponse) error {
			if err := w.Security.AuthorizePeer(watch.Context(), peerURI); err != nil {
				return fmt.Errorf("authenticate Runtime peer: %w", err)
			}
			if response == nil || response.GetSandboxUid() != pin.EnvironmentUID ||
				response.GetIncarnationUid() != pin.IncarnationUID || response.GetFacts() == nil {
				return errors.New("Environment Runtime state has invalid identity or facts")
			}
			return receive(response)
		})
}
