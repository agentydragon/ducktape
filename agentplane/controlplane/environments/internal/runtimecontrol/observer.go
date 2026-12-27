package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"google.golang.org/grpc"
)

const runtimeWatchHeartbeatTimeout = 30 * time.Second

// RuntimeWatcher binds the boot over workload mTLS before consuming gateway facts.
type RuntimeWatcher struct {
	Gateway  *LifecycleGateway
	Security peertls.Security
}

func (w RuntimeWatcher) Watch(ctx context.Context, pin sandboxcontroller.RuntimeTarget, receive func(*environmentruntimepb.WatchStateResponse) error) error {
	if w.Gateway == nil || receive == nil {
		return errors.New("lifecycle gateway and state receiver are required")
	}
	if pin.EnvironmentUID == "" || pin.IncarnationUID == "" || pin.Address == "" {
		return errors.New("Environment UID, incarnation UID, and address are required")
	}
	peer, err := (workloadid.ID{Namespace: pin.Namespace, Name: pin.Name, CredentialID: pin.CredentialID}).URI()
	if err != nil {
		return fmt.Errorf("derive Environment Runtime peer identity: %w", err)
	}
	boot, err := w.bindBoot(ctx, pin, peer)
	if err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, err := w.Gateway.client.Observe(streamCtx, &environmentruntimepb.GatewayLifecycleServiceObserveRequest{
		EnvironmentUid: pin.EnvironmentUID, IncarnationUid: pin.IncarnationUID, Host: pin.Address,
		ExpectedPeerUri: peer, BootId: boot,
	})
	if err != nil {
		return err
	}
	return streaming.ReceiveWithHeartbeat(streamCtx, runtimeWatchHeartbeatTimeout,
		errors.New("gateway Runtime observation timed out"), watch.Recv, nil,
		func(observed *environmentruntimepb.GatewayLifecycleServiceObserveResponse) error {
			frame := observed.GetState()
			if frame.GetEnvironmentRuntimeBootId() != boot || frame.GetEnvironmentUid() != pin.EnvironmentUID ||
				frame.GetIncarnationUid() != pin.IncarnationUID || frame.GetFacts() == nil {
				return errors.New("gateway observation does not match controller binding")
			}
			return receive(frame)
		})
}

// bindBoot authenticates exactly one direct frame. Never publish its facts:
// only a fresh gateway observation can establish readiness.
func (w RuntimeWatcher) bindBoot(ctx context.Context, pin sandboxcontroller.RuntimeTarget, peerURI string) (string, error) {
	credentials, err := w.Security.ClientCredentials(peerURI)
	if err != nil {
		return "", fmt.Errorf("configure Environment Runtime transport: %w", err)
	}
	target := net.JoinHostPort(pin.Address, strconv.Itoa(environmentapi.EnvironmentRuntimeServicePort))
	conn, err := grpc.NewClient(target, observability.GRPCClientOptions(credentials,
		grpc.WithNoProxy(),
		grpc.WithDisableRetry(),
	)...)
	if err != nil {
		return "", fmt.Errorf("create Environment Runtime connection: %w", err)
	}
	defer conn.Close()

	watchCtx, cancel := context.WithTimeout(ctx, runtimeWatchHeartbeatTimeout)
	defer cancel()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: pin.EnvironmentUID, IncarnationUid: pin.IncarnationUID, ObserveOnly: true,
	})
	if err != nil {
		return "", fmt.Errorf("start observe-only Runtime state watch: %w", err)
	}

	response, err := watch.Recv()
	if err != nil {
		return "", fmt.Errorf("receive Runtime binding: %w", err)
	}
	if err := w.Security.AuthorizePeer(watch.Context(), peerURI); err != nil {
		return "", fmt.Errorf("authenticate Runtime peer: %w", err)
	}
	if response.GetEnvironmentUid() != pin.EnvironmentUID || response.GetIncarnationUid() != pin.IncarnationUID ||
		response.GetFacts() == nil || response.GetEnvironmentRuntimeBootId() == "" {
		return "", errors.New("Environment Runtime binding has invalid identity or facts")
	}
	return response.GetEnvironmentRuntimeBootId(), nil
}
