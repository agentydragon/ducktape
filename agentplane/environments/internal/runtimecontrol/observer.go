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
	Gateway  *LifecycleGateway
	Security peertls.Security
}

// Watch binds over controller mTLS. Only a fresh frame on the selected transport
// reaches reconciliation. A failed handoff never falls back to the binding frame.
func (w RuntimeWatcher) Watch(ctx context.Context, pin sandboxcontroller.RuntimeTarget, receive func(*environmentruntimepb.WatchStateResponse) error) error {
	if w.Gateway == nil {
		return w.directWatch(ctx, pin, receive)
	}
	if receive == nil {
		return errors.New("state response receiver is required")
	}
	bound := errors.New("Runtime boot bound")
	var boot string
	err := w.directWatch(ctx, pin, func(frame *environmentruntimepb.WatchStateResponse) error {
		boot = frame.GetEnvironmentRuntimeBootId()
		if boot == "" {
			return errors.New("Runtime binding lacks boot ID")
		}
		return bound
	})
	if !errors.Is(err, bound) {
		return err
	}
	peer, err := (workloadid.ID{Namespace: pin.Namespace, Name: pin.Name, CredentialID: pin.CredentialID}).URI()
	if err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, err := w.Gateway.client.Observe(streamCtx, &environmentruntimepb.ObserveBoundRuntimeRequest{
		EnvironmentUid: pin.EnvironmentUID, IncarnationUid: pin.IncarnationUID, Host: pin.Address,
		ExpectedPeerUri: peer, BootId: boot,
	})
	if err != nil {
		return err
	}
	return streaming.ReceiveWithHeartbeat(streamCtx, runtimeWatchHeartbeatTimeout,
		errors.New("gateway Runtime observation timed out"), watch.Recv, nil,
		func(frame *environmentruntimepb.WatchStateResponse) error {
			if frame.GetEnvironmentRuntimeBootId() != boot || frame.GetSandboxUid() != pin.EnvironmentUID ||
				frame.GetIncarnationUid() != pin.IncarnationUID || frame.GetFacts() == nil {
				return errors.New("gateway observation does not match controller binding")
			}
			return receive(frame)
		})
}

// directWatch follows one current Runtime incarnation until the stream ends, becomes unhealthy,
// or its context is cancelled. The Controller binds the Runtime incarnation without
// owning Gateway admission or executor lifetimes.
func (w RuntimeWatcher) directWatch(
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
